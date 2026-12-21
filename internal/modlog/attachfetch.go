package modlog

import (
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

const (
	// attachFetchTimeout covers one download attempt: connection, headers and body (ADR 0013 §16).
	attachFetchTimeout = 30 * time.Second
	// attachRetryWait is the pause before the one retry of a transient failure.
	attachRetryWait = 5 * time.Second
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
	ErrAttachRedirect = outbound.ErrRedirect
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

// NewAttachmentClient returns the HTTP client attachment downloads use (outbound, ADR 0013
// §16): the two CDN hosts on port 443, no redirects, TLS verified, the host resolved first and
// every address dialled checked to be public unicast (IPv4-mapped, NAT64, 6to4 and Teredo forms
// refused).
func NewAttachmentClient() *http.Client { return newAttachmentClient(outbound.Hooks{}) }

// newAttachmentClient is NewAttachmentClient over h; tests pass their resolver, dial and TLS.
func newAttachmentClient(h outbound.Hooks) *http.Client {
	return outbound.NewClient(attachOptions(h))
}

// attachOptions are the attachment client's rules over h.
func attachOptions(h outbound.Hooks) outbound.Options {
	return outbound.Options{
		Hosts: []string{"cdn.discordapp.com", "media.discordapp.net"}, Port443: true,
		Filter: addrfilter.New(addrfilter.Options{RefuseMapped: true}), ResolveFirst: true, Hooks: h,
	}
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
