// Package cdnfetch downloads message attachments and custom emoji from Discord's two CDN hosts and nowhere else (ADR
// 0013 §16, ADR 0028 §1, ADR 0042 §3): no redirects, public addresses only, a size cap while streaming. It also
// reads when their links run out.
package cdnfetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"syscall"
	"time"

	"github.com/hazptr/kei-kun/internal/addrfilter"
	"github.com/hazptr/kei-kun/internal/outbound"
)

// Options are how long a Fetcher tries.
type Options struct {
	// Timeout covers one download attempt: connection, headers and body.
	Timeout time.Duration
	// RetryWait is the pause before the one retry of a transient failure; 0 is no retry.
	RetryWait time.Duration
}

// The errors a download returns besides *StatusError and the caller's context error. Their
// texts are fixed: a raw net error names local addresses.
var (
	// ErrURL is a URL that isn't https on a Discord CDN host, on the default port, without
	// user info.
	ErrURL = errors.New("not a Discord CDN URL")
	// ErrGone is a 404: Discord no longer has the file.
	ErrGone = errors.New("attachment gone")
	// ErrTooLarge is a file over the size cap, by its Content-Length or by its body.
	ErrTooLarge = errors.New("attachment too large")
	// ErrRedirect is a redirect: never followed.
	ErrRedirect = outbound.ErrRedirect
	// ErrAddress is a dial to an address that isn't public unicast.
	ErrAddress = errors.New("address not allowed")
	// ErrTimeout is an attempt that ran past its own time limit.
	ErrTimeout = errors.New("download timed out")
	// ErrEncoding is a body with a Content-Encoding: the bytes wouldn't be the file.
	ErrEncoding = errors.New("content encoding not allowed")
	// ErrConnect is a failed connection, lookup or TLS handshake, or a body cut short.
	ErrConnect = errors.New("connection failed")
)

// StatusError is a response other than 200 or 404.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return "HTTP " + strconv.Itoa(e.Code) }

// fetchError has the fixed text of kind and keeps the cause for errors.Is and the log.
type fetchError struct {
	kind, cause error
	transient   bool
}

func (e *fetchError) Error() string   { return e.kind.Error() }
func (e *fetchError) Unwrap() []error { return []error{e.kind, e.cause} }

// checkURL checks a URL from Discord's payload anyway (ADR 0013 §16): https, host exactly
// cdn.discordapp.com or media.discordapp.net, no port, no user info.
func checkURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return nil, ErrURL
	}
	switch u.Host {
	case "cdn.discordapp.com", "media.discordapp.net":
		return u, nil
	}
	return nil, ErrURL
}

// NewClient returns the HTTP client attachment downloads use (outbound, ADR 0013
// §16): the two CDN hosts on port 443, no redirects, TLS verified, the host resolved first and
// every address dialled checked to be public unicast (IPv4-mapped, NAT64, 6to4 and Teredo forms
// refused).
func NewClient() *http.Client { return newClient(outbound.Hooks{}) }

// newClient is NewClient over h; tests pass their resolver, dial and TLS.
func newClient(h outbound.Hooks) *http.Client {
	return outbound.NewClient(clientOptions(h))
}

// clientOptions are the attachment client's rules over h.
func clientOptions(h outbound.Hooks) outbound.Options {
	return outbound.Options{
		Hosts: []string{"cdn.discordapp.com", "media.discordapp.net"}, Port443: true,
		Filter: addrfilter.New(addrfilter.Options{RefuseMapped: true}), ResolveFirst: true, Hooks: h,
	}
}

// doer is the HTTP client a download sends through: NewClient's in production.
type doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Fetcher downloads attachment files into memory with a size cap.
type Fetcher struct {
	client    doer
	userAgent string
	opts      Options
	// wait pauses before the retry; tests replace it so they don't wait.
	wait func(ctx context.Context, d time.Duration) error
}

// New returns a Fetcher sending through client (NewClient); version is the bot's, for the User-Agent.
func New(client doer, version string, opts Options) *Fetcher {
	return &Fetcher{client: client, userAgent: "kei-kun/" + version, opts: opts, wait: sleepCtx}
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

// Fetch downloads rawURL, at most maxSize bytes. A transient failure (a timeout, a
// connection reset or cut, 429, 5xx) is retried once after Options.RetryWait.
// ErrGone is a 404, ErrTooLarge a file over maxSize; other failures match an
// Err… value or are an *StatusError. When ctx ends, the error wraps ctx's.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string, maxSize int64) ([]byte, error) {
	u, err := checkURL(rawURL)
	if err != nil {
		return nil, err
	}
	b, err := f.attempt(ctx, u, maxSize, false)
	if f.opts.RetryWait <= 0 || !transient(err) || ctx.Err() != nil {
		return b, err
	}
	if err := f.wait(ctx, f.opts.RetryWait); err != nil {
		return nil, err
	}
	return f.attempt(ctx, u, maxSize, false)
}

// FetchOnce is Fetch without the retry.
func (f *Fetcher) FetchOnce(ctx context.Context, rawURL string, maxSize int64) ([]byte, error) {
	u, err := checkURL(rawURL)
	if err != nil {
		return nil, err
	}
	return f.attempt(ctx, u, maxSize, false)
}

// FetchPrefix downloads the first n bytes of rawURL, or all of a shorter file, in one attempt. The rest
// is never read. Errors are Fetch's, without ErrTooLarge.
func (f *Fetcher) FetchPrefix(ctx context.Context, rawURL string, n int64) ([]byte, error) {
	u, err := checkURL(rawURL)
	if err != nil {
		return nil, err
	}
	return f.attempt(ctx, u, n, true)
}

// transient reports whether a failed attempt is worth the one retry.
func transient(err error) bool {
	if se, ok := errors.AsType[*StatusError](err); ok {
		return se.Code == http.StatusTooManyRequests || se.Code >= 500
	}
	ae, ok := errors.AsType[*fetchError](err)
	return ok && ae.transient
}

// attempt downloads u once: a file of at most maxSize bytes, or with prefix the first maxSize of any.
func (f *Fetcher) attempt(ctx context.Context, u *url.URL, maxSize int64, prefix bool) ([]byte, error) {
	actx, cancel := context.WithTimeoutCause(ctx, f.opts.Timeout, ErrTimeout)
	defer cancel()
	b, err := f.get(actx, u, maxSize, prefix)
	// The contexts come first: a deadline closing the connection can look like any other failure.
	switch {
	case err == nil:
		return b, nil
	case ctx.Err() != nil:
		return nil, fmt.Errorf("download: %w", context.Cause(ctx))
	case errors.Is(context.Cause(actx), ErrTimeout):
		return nil, &fetchError{kind: ErrTimeout, cause: err, transient: true}
	}
	return nil, err
}

func (f *Fetcher) get(ctx context.Context, u *url.URL, maxSize int64, prefix bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return nil, ErrURL
	}
	req.Header.Set("User-Agent", f.userAgent)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrGone
	case resp.StatusCode != http.StatusOK:
		return nil, &StatusError{Code: resp.StatusCode}
	case !prefix && resp.ContentLength > maxSize:
		return nil, ErrTooLarge
	}
	for _, enc := range resp.Header.Values("Content-Encoding") {
		if enc != "" && enc != "identity" {
			return nil, ErrEncoding
		}
	}
	limit := maxSize
	if !prefix {
		limit++ // one byte past the cap: enough to know the body is too long
	}
	var b bytes.Buffer
	b.Grow(int(min(max(0, resp.ContentLength), limit)) + bytes.MinRead) // at once: growing by doubling holds it twice
	n, err := b.ReadFrom(io.LimitReader(resp.Body, limit))
	if err != nil {
		// Past a 200 any read failure is the connection's: a reset, a cut, an HTTP/2 stream error.
		return nil, &fetchError{kind: ErrConnect, cause: err, transient: true}
	}
	if n > maxSize {
		return nil, ErrTooLarge
	}
	return b.Bytes(), nil
}

// classify turns a client or body read error into one with a fixed text.
func classify(err error) error {
	switch {
	case errors.Is(err, ErrRedirect):
		return ErrRedirect
	case errors.Is(err, addrfilter.ErrRefused):
		return &fetchError{kind: ErrAddress, cause: err}
	}
	t := errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.Is(err, syscall.ECONNABORTED) || errors.Is(err, syscall.EPIPE)
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		t = true
	}
	return &fetchError{kind: ErrConnect, cause: err, transient: t}
}
