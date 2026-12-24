// Package cdnfetch downloads message attachments from Discord's two CDN hosts and nowhere else (ADR
// 0013 §16, ADR 0028 §1): no redirects, public addresses only, a size cap while streaming. It also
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

// sinkError is the destination's own write failure: the disk, not the download.
type sinkError struct{ err error }

func (e *sinkError) Error() string { return e.err.Error() }
func (e *sinkError) Unwrap() error { return e.err }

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

// Buffer receives a download in memory.
type Buffer struct{ bytes.Buffer }

// Reset implements Sink.
func (b *Buffer) Reset() error {
	b.Buffer.Reset()
	return nil
}

// Sink receives a download (Buffer). Reset empties it for the retry.
type Sink interface {
	io.Writer
	Reset() error
}

// Fetcher downloads attachment files into a sink, streaming with a size cap.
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

// Fetch downloads rawURL into dst, at most maxSize bytes. A transient failure (a timeout, a
// connection reset or cut, 429, 5xx) is retried once after Options.RetryWait, dst reset first.
// ErrGone is a 404, ErrTooLarge a file over maxSize; other failures match an
// Err… value or are an *StatusError. When ctx ends, the error wraps ctx's.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string, maxSize int64, dst Sink) error {
	u, err := checkURL(rawURL)
	if err != nil {
		return err
	}
	err = f.attempt(ctx, u, maxSize, dst)
	if f.opts.RetryWait <= 0 || !transient(err) || ctx.Err() != nil {
		return err
	}
	if err := f.wait(ctx, f.opts.RetryWait); err != nil {
		return err
	}
	if err := dst.Reset(); err != nil {
		return fmt.Errorf("reset download: %w", err)
	}
	return f.attempt(ctx, u, maxSize, dst)
}

// FetchOnce is Fetch without the retry.
func (f *Fetcher) FetchOnce(ctx context.Context, rawURL string, maxSize int64, dst Sink) error {
	u, err := checkURL(rawURL)
	if err != nil {
		return err
	}
	return f.attempt(ctx, u, maxSize, dst)
}

// transient reports whether a failed attempt is worth the one retry.
func transient(err error) bool {
	if se, ok := errors.AsType[*StatusError](err); ok {
		return se.Code == http.StatusTooManyRequests || se.Code >= 500
	}
	ae, ok := errors.AsType[*fetchError](err)
	return ok && ae.transient
}

func (f *Fetcher) attempt(ctx context.Context, u *url.URL, maxSize int64, dst Sink) error {
	actx, cancel := context.WithTimeoutCause(ctx, f.opts.Timeout, ErrTimeout)
	defer cancel()
	err := f.get(actx, u, maxSize, dst)
	// The contexts come first: a deadline closing the connection can look like any other failure.
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("download: %w", context.Cause(ctx))
	case errors.Is(context.Cause(actx), ErrTimeout):
		return &fetchError{kind: ErrTimeout, cause: err, transient: true}
	}
	return err
}

func (f *Fetcher) get(ctx context.Context, u *url.URL, maxSize int64, dst Sink) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return ErrURL
	}
	req.Header.Set("User-Agent", f.userAgent)
	resp, err := f.client.Do(req)
	if err != nil {
		return classify(err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrGone
	case resp.StatusCode != http.StatusOK:
		return &StatusError{Code: resp.StatusCode}
	case resp.ContentLength > maxSize:
		return ErrTooLarge
	}
	for _, enc := range resp.Header.Values("Content-Encoding") {
		if enc != "" && enc != "identity" {
			return ErrEncoding
		}
	}
	// At most one byte past the cap is read: enough to know the body is too long.
	n, err := io.Copy(sinkWriter{dst}, io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		if se, ok := errors.AsType[*sinkError](err); ok {
			return fmt.Errorf("download: %w", se.err)
		}
		// Past a 200 any read failure is the connection's: a reset, a cut, an HTTP/2 stream error.
		return &fetchError{kind: ErrConnect, cause: err, transient: true}
	}
	if n > maxSize {
		return ErrTooLarge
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
