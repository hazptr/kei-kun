// Package restlimit holds every Discord call of the process while Discord or Cloudflare has said
// to stop ([ADR 0014] §3a). It wraps disgo's rate limiter, which records a global or Cloudflare
// 429 only when Retry-After is a whole number, fails the call otherwise, and trusts any wait.
//
// [ADR 0014]: https://github.com/hazptr/kei-kun/blob/main/docs/adr/0014-action-queue.md
package restlimit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/rest"
)

const (
	// minWait is the shortest global reset: a Retry-After of 0 must not let callers hammer.
	minWait = time.Second
	// maxWait is the longest: an absurd Retry-After must not silence the bot for good. Past it,
	// each waiting caller sends once, and a new 429 records again.
	maxWait = 10 * time.Minute
	// defaultWait is the reset when the 429 names no wait at all.
	defaultWait = 5 * time.Second
	// routeWarnEvery spaces the warnings about route 429s without a bucket header.
	routeWarnEvery = time.Minute
)

// Limiter is a rest.RateLimiter that adds a process-wide reset to the one it wraps. Create it
// with New.
type Limiter struct {
	inner rest.RateLimiter
	now   func() time.Time
	log   *slog.Logger

	mu    sync.Mutex
	until time.Time // the pending global reset; passed when not after now
	// routeCount counts route 429s without a bucket header since routeWarned, the last warning.
	routeCount  int
	routeWarned time.Time
}

var _ rest.RateLimiter = (*Limiter)(nil)

// New wraps inner, built in main with rest.NewRateLimiter(rest.WithRateLimiterLogger(log)).
func New(inner rest.RateLimiter, now func() time.Time, log *slog.Logger) *Limiter {
	return &Limiter{inner: inner, now: now, log: log.With(slog.String("module", "restlimit"))}
}

// MaxRetries is the inner limiter's.
func (l *Limiter) MaxRetries() int {
	return l.inner.MaxRetries()
}

// Close closes the inner limiter.
func (l *Limiter) Close(ctx context.Context) {
	l.inner.Close(ctx)
}

// Until is the pending global reset, or the zero time once it has passed.
func (l *Limiter) Until() time.Time {
	l.mu.Lock()
	until := l.until
	l.mu.Unlock()
	if !until.After(l.now()) {
		return time.Time{}
	}
	return until
}

// Wait waits out the pending global reset, then takes endpoint's bucket from the inner limiter.
// A reset recorded while it waited for the bucket releases the bucket and waits again, so no
// attempt is sent while one is pending. Every error return after the inner Wait succeeded has
// released the bucket.
func (l *Limiter) Wait(ctx context.Context, endpoint *rest.CompiledEndpoint) error {
	for {
		if err := l.pause(ctx); err != nil {
			return err
		}
		if err := l.inner.Wait(ctx, endpoint); err != nil {
			return fmt.Errorf("rest bucket: %w", err)
		}
		if l.Until().IsZero() {
			return nil
		}
		_ = l.inner.Unlock(endpoint, nil) // without a response it only unlocks, and returns nil
	}
}

// pause waits until no global reset is pending. A reset past ctx's deadline returns
// context.DeadlineExceeded at once, as disgo does for its own: the call was not sent.
func (l *Limiter) pause(ctx context.Context) error {
	for {
		until := l.Until()
		if until.IsZero() {
			return nil
		}
		if deadline, ok := ctx.Deadline(); ok && until.After(deadline) {
			return fmt.Errorf("global rate limit until %s: %w", until.Format(time.RFC3339), context.DeadlineExceeded)
		}
		t := time.NewTimer(until.Sub(l.now()))
		select {
		case <-ctx.Done():
			t.Stop()
			return fmt.Errorf("global rate limit: %w", ctx.Err())
		case <-t.C:
		}
	}
}

// Unlock records a global or Cloudflare 429 in rs, then releases endpoint's bucket through the
// inner limiter, with what of rs concerns that bucket (forInner).
func (l *Limiter) Unlock(endpoint *rest.CompiledEndpoint, rs *http.Response) (err error) {
	// Deferred so that a panic while recording or logging still releases the bucket.
	defer func() {
		if uerr := l.inner.Unlock(endpoint, forInner(endpoint, rs)); uerr != nil { //nolint:bodyclose // the REST client closes rs, whose body this shares
			err = fmt.Errorf("rest bucket: %w", uerr)
		}
	}()
	// Recorded before the release: the caller waiting on this bucket takes it the moment the
	// inner Unlock returns, and Wait's re-check must see the reset then, or that caller sends.
	if rs != nil && rs.StatusCode == http.StatusTooManyRequests {
		l.record(endpoint, rs.Header)
	}
	return nil
}

// forInner is the response the inner limiter reads for endpoint's bucket:
//   - none for a global or Cloudflare 429: the reset is this limiter's, within [minWait, maxWait];
//   - a route 429 whose Retry-After isn't a whole number with one rounded up, as disgo would fail
//     the call over it;
//   - an interaction's response without a bucket header with one that ends at once: each
//     interaction token has a bucket of its own, which disgo else never drops.
func forInner(endpoint *rest.CompiledEndpoint, rs *http.Response) *http.Response {
	if rs == nil {
		return nil
	}
	if rs.StatusCode == http.StatusTooManyRequests {
		if global, cloudflare := globalKind(rs.Header); global || cloudflare {
			return nil
		}
		if _, err := strconv.Atoi(rs.Header.Get("Retry-After")); err == nil {
			return rs
		}
		return withHeaders(rs, map[string]string{"Retry-After": strconv.Itoa(int(math.Ceil(waitOf(rs.Header).Seconds())))})
	}
	if rs.Header.Get("X-RateLimit-Bucket") == "" && strings.Contains(endpoint.Endpoint.Route, "{interaction.token}") {
		return withHeaders(rs, map[string]string{
			"X-RateLimit-Bucket": "none", "X-RateLimit-Remaining": "1", "X-RateLimit-Reset-After": "0",
		})
	}
	return rs
}

// withHeaders is rs with the headers of set, rs itself unchanged.
func withHeaders(rs *http.Response, set map[string]string) *http.Response {
	out := *rs
	out.Header = rs.Header.Clone()
	if out.Header == nil {
		out.Header = http.Header{}
	}
	for name, v := range set {
		out.Header.Set(name, v)
	}
	return &out
}

// globalKind reports whether a 429 is Discord's global one (X-RateLimit-Global), and whether it is
// Cloudflare's (no Via: disgo's own test).
func globalKind(h http.Header) (global, cloudflare bool) {
	return h.Get("X-RateLimit-Global") != "", h.Get("Via") == ""
}

// record reads a 429's headers. A global or Cloudflare one sets the global reset with or without
// a bucket header; a route 429 is the inner limiter's, counted if it lacks the bucket header.
func (l *Limiter) record(endpoint *rest.CompiledEndpoint, h http.Header) {
	global, cloudflare := globalKind(h)
	switch {
	case global || cloudflare:
		l.extend(endpoint, h, global, cloudflare)
	case h.Get("X-RateLimit-Bucket") == "":
		l.countRoute(endpoint)
	}
}

// extend sets the global reset to now plus the 429's wait, unless one pending already lasts
// longer, and logs the first record of each pending reset.
func (l *Limiter) extend(endpoint *rest.CompiledEndpoint, h http.Header, global, cloudflare bool) {
	wait := waitOf(h)
	now := l.now()
	until := now.Add(wait)
	l.mu.Lock()
	first := !l.until.After(now)
	if until.After(l.until) {
		l.until = until
	}
	l.mu.Unlock()
	if !first {
		return
	}
	l.log.Warn("global rate limit",
		slog.Bool("global", global), slog.Bool("cloudflare", cloudflare),
		slog.Duration("wait", wait), slog.Time("until", until),
		slog.String("method", endpoint.Endpoint.Method), slog.String("route", endpoint.Endpoint.Route),
		slog.GroupAttrs("headers", limitHeaders(h)...))
}

// countRoute counts a route 429 without a bucket header and warns at most once per
// routeWarnEvery, with the count since the last warning (this one included).
func (l *Limiter) countRoute(endpoint *rest.CompiledEndpoint) {
	now := l.now()
	l.mu.Lock()
	l.routeCount++
	if !l.routeWarned.IsZero() && now.Sub(l.routeWarned) < routeWarnEvery {
		l.mu.Unlock()
		return
	}
	count := l.routeCount
	l.routeCount = 0
	l.routeWarned = now
	l.mu.Unlock()
	l.log.Warn("route rate limit without bucket",
		slog.Int("count", count),
		slog.String("method", endpoint.Endpoint.Method), slog.String("route", endpoint.Endpoint.Route))
}

// waitOf is a global 429's wait: Retry-After in seconds (fractions allowed), else
// X-RateLimit-Reset-After, else defaultWait, within [minWait, maxWait]. A Retry-After that
// isn't a number is defaultWait, not the Reset-After: that header is the route bucket's, not the
// global limit's. A number out of float range clamps like any other.
func waitOf(h http.Header) time.Duration {
	v := h.Get("Retry-After")
	if v == "" {
		v = h.Get("X-RateLimit-Reset-After")
	}
	if v == "" {
		return defaultWait
	}
	s, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if (err != nil && !errors.Is(err, strconv.ErrRange)) || math.IsNaN(s) {
		return defaultWait
	}
	switch {
	case s <= minWait.Seconds():
		return minWait
	case s >= maxWait.Seconds():
		return maxWait
	default:
		return time.Duration(s * float64(time.Second))
	}
}

// limitHeaders are the response headers that tell what kind of 429 it was, as snake_case keys:
// Retry-After, Via, Content-Type (a Cloudflare block page is HTML), Server, CF-Ray (Cloudflare's
// request ID, for a report) and every X-RateLimit-*.
// Never a request header.
func limitHeaders(h http.Header) []slog.Attr {
	var names []string
	for name := range h {
		switch c := http.CanonicalHeaderKey(name); {
		case c == "Retry-After", c == "Via", c == "Content-Type", c == "Server", c == "Cf-Ray",
			strings.HasPrefix(c, "X-Ratelimit-"):
			names = append(names, name)
		}
	}
	slices.Sort(names)
	attrs := make([]slog.Attr, 0, len(names))
	for _, name := range names {
		key := strings.ReplaceAll(strings.ToLower(name), "-", "_")
		attrs = append(attrs, slog.String(key, strings.Join(h.Values(name), ", ")))
	}
	return attrs
}

// ErrNotSent marks a call NoRetry's limiter stopped before it was sent: the bucket's or the
// global wait ran past the call's deadline, or its context ended while waiting.
var ErrNotSent = errors.New("not sent")

// NoRetry wraps l for a client that must never wait on or retry a 429 (ADR 0022 §3): it shares
// l's buckets and global reset, reports MaxRetries 1, so disgo returns the first 429 as a
// *rest.Error, and marks a wait that didn't end in a send with ErrNotSent. Close does
// nothing: l belongs to the client it was built for.
func NoRetry(l rest.RateLimiter) rest.RateLimiter { return noRetry{l} }

type noRetry struct{ l rest.RateLimiter }

func (noRetry) MaxRetries() int       { return 1 }
func (noRetry) Close(context.Context) {}

func (n noRetry) Wait(ctx context.Context, endpoint *rest.CompiledEndpoint) error {
	if err := n.l.Wait(ctx, endpoint); err != nil {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	return nil
}

func (n noRetry) Unlock(endpoint *rest.CompiledEndpoint, rs *http.Response) error {
	return n.l.Unlock(endpoint, rs) //nolint:wrapcheck // the wrapped limiter's own error, passed through as disgo expects
}
