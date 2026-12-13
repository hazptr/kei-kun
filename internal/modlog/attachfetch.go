package modlog

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"syscall"
	"time"

	"github.com/hazptr/kei-kun/internal/addrfilter"
)

const (
	// attachFetchTimeout covers one download attempt: connection, headers and body (ADR 0013 §16).
	attachFetchTimeout = 30 * time.Second
	// attachRetryWait is the pause before the one retry of a transient failure.
	attachRetryWait = 5 * time.Second
	// attachPort is the only port dialled: https's default.
	attachPort = 443
)

// The errors a download returns besides *AttachStatusError and the caller's context error. Their
// texts are fixed: a raw net error names local addresses.
var (
	// ErrAttachURL is a URL that isn't https on a Discord CDN host, on the default port, without
	// user info.
	ErrAttachURL = errors.New("not a Discord CDN URL")
	// ErrAttachGone is a 404: Discord no longer has the file.
	ErrAttachGone = errors.New("attachment gone")
	// ErrAttachTooLarge is a file over the size cap, by its Content-Length or by its body.
	ErrAttachTooLarge = errors.New("attachment too large")
	// ErrAttachRedirect is a redirect: never followed.
	ErrAttachRedirect = errors.New("redirect refused")
	// ErrAttachAddress is a dial to an address that isn't public unicast.
	ErrAttachAddress = errors.New("address not allowed")
	// ErrAttachTimeout is an attempt that ran past its own time limit.
	ErrAttachTimeout = errors.New("download timed out")
	// ErrAttachEncoding is a body with a Content-Encoding: the bytes wouldn't be the file.
	ErrAttachEncoding = errors.New("content encoding not allowed")
	// ErrAttachConnect is a failed connection, lookup or TLS handshake, or a body cut short.
	ErrAttachConnect = errors.New("connection failed")
)

// AttachStatusError is a response other than 200 or 404.
type AttachStatusError struct{ Code int }

func (e *AttachStatusError) Error() string { return "HTTP " + strconv.Itoa(e.Code) }

// attachError has the fixed text of kind and keeps the cause for errors.Is and the log.
type attachError struct {
	kind, cause error
	transient   bool
}

func (e *attachError) Error() string   { return e.kind.Error() }
func (e *attachError) Unwrap() []error { return []error{e.kind, e.cause} }

// sinkError is the destination's own write failure: the disk, not the download.
type sinkError struct{ err error }

func (e *sinkError) Error() string { return e.err.Error() }
func (e *sinkError) Unwrap() error { return e.err }

// attachmentURL checks a URL from Discord's payload anyway (ADR 0013 §16): https, host exactly
// cdn.discordapp.com or media.discordapp.net, no port, no user info.
func attachmentURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return nil, ErrAttachURL
	}
	switch u.Host {
	case "cdn.discordapp.com", "media.discordapp.net":
		return u, nil
	}
	return nil, ErrAttachURL
}

// NewAttachmentClient returns the HTTP client attachment downloads use: no proxy from the
// environment, no redirects, TLS verified, and every address dialled checked to be public unicast
// (IPv4-mapped, NAT64, 6to4 and Teredo forms refused) on port 443.
func NewAttachmentClient() *http.Client { return newAttachmentClient(productionAttachDialer(), nil) }

// productionAttachDialer resolves through the system resolver and dials through a net.Dialer
// whose Control is attachControl.
func productionAttachDialer() attachDialer {
	r := &net.Resolver{}
	f := attachFilter()
	return attachDialer{
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			ips, err := r.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, fmt.Errorf("look up %s: %w", host, err)
			}
			return ips, nil
		},
		filter: f,
		// A per-address limit, so one unreachable address doesn't use up the attempt.
		dial: (&net.Dialer{Timeout: 5 * time.Second, Control: attachControl(f)}).DialContext,
	}
}

// attachFilter is the address check of ADR 0013 §16.
func attachFilter() addrfilter.Filter { return addrfilter.New(addrfilter.Options{RefuseMapped: true}) }

// attachControl is the dialer's Control hook: f checks the socket's address once more, just
// before the connect (the address the kernel dials, whatever resolved it), and the port is 443.
func attachControl(f addrfilter.Filter) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || ap.Port() != attachPort {
			return fmt.Errorf("%w: %s", addrfilter.ErrRefused, address)
		}
		if err := f.Control(network, address, c); err != nil {
			return fmt.Errorf("dial: %w", err)
		}
		return nil
	}
}

// newAttachmentClient builds the client over d with tlsConf, nil for the system roots; tests pass
// their own of both.
func newAttachmentClient(d attachDialer, tlsConf *tls.Config) *http.Client {
	if tlsConf == nil {
		tlsConf = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         d.DialContext,
			TLSClientConfig:     tlsConf,
			ForceAttemptHTTP2:   true,
			DisableCompression:  true,
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConns:        10,
			IdleConnTimeout:     90 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return ErrAttachRedirect },
	}
}

// attachDialer resolves the host itself and dials only addresses the filter passes, each through
// a dialer that checks again at the socket (Control), so neither a resolver answer nor a changed
// one gets a private address dialled.
type attachDialer struct {
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	filter addrfilter.Filter
	dial   func(ctx context.Context, network, address string) (net.Conn, error)
}

// DialContext dials address ("host:443") on the first resolved address the filter passes.
func (d attachDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != strconv.Itoa(attachPort) {
		return nil, fmt.Errorf("%w: %s", addrfilter.ErrRefused, address)
	}
	ips, err := d.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	refused := []error{fmt.Errorf("%w: %s has no address", addrfilter.ErrRefused, host)}
	var dialErrs []error
	for _, ip := range ipv4First(ips) {
		if err := d.filter.Check(ip); err != nil {
			refused = append(refused, err)
			continue
		}
		c, err := d.dial(ctx, network, netip.AddrPortFrom(ip.WithZone(""), attachPort).String())
		if err == nil {
			return c, nil
		}
		dialErrs = append(dialErrs, err)
	}
	// A refusal is the answer only when no address passed: a real connect failure (a reset,
	// retried) mustn't read as one.
	if len(dialErrs) > 0 {
		return nil, errors.Join(dialErrs...)
	}
	if len(refused) > 1 {
		refused = refused[1:]
	}
	return nil, errors.Join(refused...)
}

// ipv4First is ips unmapped, IPv4 before IPv6, so a host whose IPv6 route is unreachable still
// connects within the attempt. The resolver answers a hosts-file entry IPv4-mapped; dialled, it
// is the IPv4 address, which is what the filter judges here and Control again at the socket.
func ipv4First(ips []netip.Addr) []netip.Addr {
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		if ip.Unmap().Is4() {
			out = append(out, ip.Unmap())
		}
	}
	for _, ip := range ips {
		if !ip.Unmap().Is4() {
			out = append(out, ip)
		}
	}
	return out
}

// attachDoer is the HTTP client a download sends through: NewAttachmentClient's in production.
type attachDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// attachSink receives a download: an AttachmentStore's TempFile in production. Reset empties it
// for the retry.
type attachSink interface {
	io.Writer
	Reset() error
}

// attachmentFetcher downloads attachment files into a sink, streaming with a size cap.
type attachmentFetcher struct {
	client    attachDoer
	userAgent string
	timeout   time.Duration
	retryWait time.Duration
	// wait pauses before the retry; tests replace it so they don't wait.
	wait func(ctx context.Context, d time.Duration) error
}

func newAttachmentFetcher(client attachDoer, version string) *attachmentFetcher {
	return &attachmentFetcher{
		client: client, userAgent: "kei-kun/" + version, timeout: attachFetchTimeout,
		retryWait: attachRetryWait, wait: sleepCtx,
	}
}

// sleepCtx waits d or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", context.Cause(ctx))
	case <-t.C:
		return nil
	}
}

// Fetch downloads rawURL into dst, at most maxSize bytes. A transient failure (a timeout, a
// connection reset or cut, 429, 5xx) is retried once after the retry wait, dst reset first.
// ErrAttachGone is a 404, ErrAttachTooLarge a file over maxSize; other failures match an
// ErrAttach… value or are an *AttachStatusError. When ctx ends, the error wraps ctx's.
func (f *attachmentFetcher) Fetch(ctx context.Context, rawURL string, maxSize int64, dst attachSink) error {
	u, err := attachmentURL(rawURL)
	if err != nil {
		return err
	}
	err = f.attempt(ctx, u, maxSize, dst)
	if !transient(err) || ctx.Err() != nil {
		return err
	}
	if err := f.wait(ctx, f.retryWait); err != nil {
		return err
	}
	if err := dst.Reset(); err != nil {
		return fmt.Errorf("reset download: %w", err)
	}
	return f.attempt(ctx, u, maxSize, dst)
}

// transient reports whether a failed attempt is worth the one retry.
func transient(err error) bool {
	if se, ok := errors.AsType[*AttachStatusError](err); ok {
		return se.Code == http.StatusTooManyRequests || se.Code >= 500
	}
	ae, ok := errors.AsType[*attachError](err)
	return ok && ae.transient
}

func (f *attachmentFetcher) attempt(ctx context.Context, u *url.URL, maxSize int64, dst attachSink) error {
	actx, cancel := context.WithTimeoutCause(ctx, f.timeout, ErrAttachTimeout)
	defer cancel()
	err := f.get(actx, u, maxSize, dst)
	// The contexts come first: a deadline closing the connection can look like any other failure.
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("download: %w", context.Cause(ctx))
	case errors.Is(context.Cause(actx), ErrAttachTimeout):
		return &attachError{kind: ErrAttachTimeout, cause: err, transient: true}
	}
	return err
}

func (f *attachmentFetcher) get(ctx context.Context, u *url.URL, maxSize int64, dst attachSink) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return ErrAttachURL
	}
	req.Header.Set("User-Agent", f.userAgent)
	resp, err := f.client.Do(req)
	if err != nil {
		return classifyAttach(err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrAttachGone
	case resp.StatusCode != http.StatusOK:
		return &AttachStatusError{Code: resp.StatusCode}
	case resp.ContentLength > maxSize:
		return ErrAttachTooLarge
	}
	for _, enc := range resp.Header.Values("Content-Encoding") {
		if enc != "" && enc != "identity" {
			return ErrAttachEncoding
		}
	}
	// At most one byte past the cap is read: enough to know the body is too long.
	n, err := io.Copy(sinkWriter{dst}, io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		if se, ok := errors.AsType[*sinkError](err); ok {
			return fmt.Errorf("download: %w", se.err)
		}
		// Past a 200 any read failure is the connection's: a reset, a cut, an HTTP/2 stream error.
		return &attachError{kind: ErrAttachConnect, cause: err, transient: true}
	}
	if n > maxSize {
		return ErrAttachTooLarge
	}
	return nil
}

// sinkWriter tags the sink's errors, so a full disk isn't taken for the connection.
type sinkWriter struct{ w io.Writer }

func (s sinkWriter) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	if err != nil {
		return n, &sinkError{err}
	}
	return n, nil
}

// classifyAttach turns a client or body read error into one with a fixed text.
func classifyAttach(err error) error {
	switch {
	case errors.Is(err, ErrAttachRedirect):
		return ErrAttachRedirect
	case errors.Is(err, addrfilter.ErrRefused):
		return &attachError{kind: ErrAttachAddress, cause: err}
	}
	t := errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EPIPE)
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		t = true
	}
	return &attachError{kind: ErrAttachConnect, cause: err, transient: t}
}
