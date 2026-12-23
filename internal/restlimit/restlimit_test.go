// The tests drive a real disgo client and disgo's own limiter, wrapped in a Limiter, inside a
// synctest bubble, so every wait (ours, disgo's bucket and global waits, the contexts' deadlines)
// runs on the bubble's clock: no test depends on how fast a request completes. The fake API is
// an in-memory http.RoundTripper (rest.WithHTTPClient), not an httptest server as ADR 0014's
// slice 5a Done list says: a socket isn't durably blocking, so time in a bubble would never
// advance past one. disgo's limiter is built outside the bubble because its cleanup goroutine
// never stops, which would keep the bubble from ending; its interval is longer than any test.
package restlimit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/rest"
)

// token is the bot token the client sends; it must never reach the log.
const token = "secret-bot-token"

// Response header shapes as Discord and Cloudflare send them (Discord's rate limit docs; a
// Cloudflare block page). Retry-After is set per test.

// globalBucket is a global 429 that also carries the route's bucket headers.
func globalBucket() http.Header {
	return http.Header{
		"Content-Type": {"application/json"}, "Via": {"1.1 google"},
		"X-Ratelimit-Global": {"true"}, "X-Ratelimit-Scope": {"global"},
		"X-Ratelimit-Bucket": {"abcd1234"}, "X-Ratelimit-Limit": {"5"}, "X-Ratelimit-Remaining": {"0"},
		"X-Ratelimit-Reset": {"1470173023.123"}, "X-Ratelimit-Reset-After": {"0"},
	}
}

// globalNoBucket is a global 429 without a bucket header, as Discord's docs show one.
func globalNoBucket() http.Header {
	return http.Header{
		"Content-Type": {"application/json"}, "Via": {"1.1 google"},
		"X-Ratelimit-Global": {"true"}, "X-Ratelimit-Scope": {"global"},
	}
}

// cloudflare is Cloudflare's block page: no Via, no rate limit headers.
func cloudflare() http.Header {
	return http.Header{
		"Content-Type": {"text/html; charset=UTF-8"}, "Server": {"cloudflare"}, "Cf-Ray": {"8f0c2a1b3c4d5e6f-FRA"},
	}
}

// route is a route 429 disgo handles itself.
func route() http.Header {
	return http.Header{
		"Content-Type": {"application/json"}, "Via": {"1.1 google"}, "X-Ratelimit-Scope": {"user"},
		"X-Ratelimit-Bucket": {"abcd1234"}, "X-Ratelimit-Limit": {"5"}, "X-Ratelimit-Remaining": {"0"},
		"X-Ratelimit-Reset": {"1470173023.123"}, "X-Ratelimit-Reset-After": {"0"},
	}
}

// routeNoBucket is a route 429 without a bucket header.
func routeNoBucket() http.Header {
	return http.Header{"Content-Type": {"application/json"}, "Via": {"1.1 google"}}
}

// with is shape plus extra headers.
func with(shape http.Header, kv ...string) http.Header {
	h := shape.Clone()
	for i := 0; i+1 < len(kv); i += 2 {
		h.Set(kv[i], kv[i+1])
	}
	return h
}

// logs collects the limiter's JSON log lines.
type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// records are the lines with message msg.
func (l *logs) records(tb testing.TB, msg string) []map[string]any {
	tb.Helper()
	var out []map[string]any
	for line := range strings.Lines(l.String()) {
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			tb.Fatalf("log line %q: %v", line, err)
		}
		if r["msg"] == msg {
			out = append(out, r)
		}
	}
	return out
}

// server is the fake Discord API, an http.RoundTripper: each path answers its scripted
// responses in order, then its refusal if it has one, else 204.
type server struct {
	mu     sync.Mutex
	script map[string][]http.Header // a nil header answers 204
	always map[string]http.Header
	hits   map[string][]time.Time
}

func (s *server) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_ = r.Body.Close() // unread
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	rec := httptest.NewRecorder()
	s.serve(rec, r)
	return rec.Result(), nil
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.hits[r.URL.Path] = append(s.hits[r.URL.Path], time.Now())
	h := s.always[r.URL.Path]
	if q := s.script[r.URL.Path]; len(q) > 0 {
		h, s.script[r.URL.Path] = q[0], q[1:]
	}
	s.mu.Unlock()
	if h == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	maps.Copy(w.Header(), h)
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte(`{"message":"You are being rate limited.","retry_after":1,"global":true}`)) // recorder
}

// answer scripts path's next responses; a nil header is a 204.
func (s *server) answer(path string, hs ...http.Header) {
	s.mu.Lock()
	s.script[path] = append(s.script[path], hs...)
	s.mu.Unlock()
}

// refuse answers every unscripted request on path with a 429 of shape h.
func (s *server) refuse(path string, h http.Header) {
	s.mu.Lock()
	s.always[path] = h
	s.mu.Unlock()
}

func (s *server) hitTimes(path string) []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.hits[path]...)
}

// env is a real disgo client over the limiter under test and the fake API.
type env struct {
	l      *Limiter
	client rest.Client
	srv    *server
	logs   *logs
}

// newInner is disgo's limiter, or wrap(disgo's), built outside the bubble.
func newInner(wrap func(rest.RateLimiter) rest.RateLimiter) rest.RateLimiter {
	inner := rest.NewRateLimiter(rest.WithRateLimiterLogger(slog.New(slog.DiscardHandler)),
		rest.WithCleanupInterval(24*time.Hour))
	if wrap != nil {
		inner = wrap(inner)
	}
	return inner
}

// newEnv builds, inside the bubble, the limiter over inner, the fake API and the client.
func newEnv(tb testing.TB, inner rest.RateLimiter) *env {
	tb.Helper()
	discard := slog.New(slog.DiscardHandler)
	lg := &logs{}
	l := New(inner, time.Now, slog.New(slog.NewJSONHandler(lg, nil)))
	srv := &server{script: map[string][]http.Header{}, always: map[string]http.Header{}, hits: map[string][]time.Time{}}
	client := rest.NewClient(token, rest.WithURL("http://discord.test"), rest.WithHTTPClient(&http.Client{Transport: srv}),
		rest.WithRateLimiter(l), rest.WithLogger(discard))
	return &env{l: l, client: client, srv: srv, logs: lg}
}

// do sends one call on path within d.
func (e *env) do(tb testing.TB, path string, d time.Duration) error {
	tb.Helper()
	ctx, cancel := context.WithTimeout(tb.Context(), d)
	defer cancel()
	return e.doCtx(ctx, path)
}

func (e *env) doCtx(ctx context.Context, path string) error {
	return e.client.Do(endpoint(path), nil, nil, rest.WithCtx(ctx))
}

// held checks a call on path within d fails with DeadlineExceeded at once: no time passed and
// its context still live.
func (e *env) held(tb testing.TB, path string, d time.Duration) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(tb.Context(), d)
	defer cancel()
	start := time.Now()
	err := e.doCtx(ctx, path)
	if !errors.Is(err, context.DeadlineExceeded) {
		tb.Errorf("err %v, want DeadlineExceeded", err)
	}
	if waited := time.Since(start); waited != 0 || ctx.Err() != nil {
		tb.Errorf("returned after %v with ctx %v, want at once", waited, ctx.Err())
	}
}

func endpoint(path string) *rest.CompiledEndpoint {
	return rest.NewEndpoint(http.MethodPost, path).Compile(nil)
}

// unlock429 hands l a 429 of shape h on path, as another caller's response would reach it.
func unlock429(l *Limiter, path string, h http.Header) {
	rs := &http.Response{StatusCode: http.StatusTooManyRequests, Header: h, Body: http.NoBody}
	_ = l.inner.Wait(context.Background(), endpoint(path)) // the attempt held its bucket, which is free
	_ = l.Unlock(endpoint(path), rs)                       // only the recording is under test
	_ = rs.Body.Close()                                    // http.NoBody
}

// TestGlobal429 checks every global shape holds the refused call's retry until the reset, with
// or without a bucket header, and that a retry whose reset lies past its deadline isn't sent.
func TestGlobal429(t *testing.T) {
	t.Parallel()
	shapes := []struct {
		name       string
		h          func() http.Header
		global, cf bool
	}{
		{"global with bucket", globalBucket, true, false},
		{"global without bucket", globalNoBucket, true, false},
		{"cloudflare without via or bucket", cloudflare, false, true},
	}
	for _, sh := range shapes {
		t.Run(sh.name+"/retry waits", func(t *testing.T) {
			t.Parallel()
			inner := newInner(nil)
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, inner)
				e.srv.answer("/a", with(sh.h(), "Retry-After", "1"))
				if err := e.do(t, "/a", 10*time.Second); err != nil {
					t.Fatal(err)
				}
				hits := e.srv.hitTimes("/a")
				if len(hits) != 2 {
					t.Fatalf("%d requests, want 2", len(hits))
				}
				if gap := hits[1].Sub(hits[0]); gap != time.Second {
					t.Errorf("retry after %v, want 1s", gap)
				}
				recs := e.logs.records(t, "global rate limit")
				if len(recs) != 1 {
					t.Fatalf("%d warnings, want 1:\n%s", len(recs), e.logs)
				}
				r := recs[0]
				if r["level"] != "WARN" || r["global"] != sh.global || r["cloudflare"] != sh.cf || r["route"] != "/a" {
					t.Errorf("warning %v", r)
				}
				headers, _ := r["headers"].(map[string]any)
				if headers["retry_after"] != "1" || headers["content_type"] != sh.h().Get("Content-Type") {
					t.Errorf("headers %v", headers)
				}
				if sh.global && headers["x_ratelimit_global"] != "true" {
					t.Errorf("headers %v without x_ratelimit_global", headers)
				}
				if sh.cf && (headers["server"] != "cloudflare" || headers["cf_ray"] == nil) {
					t.Errorf("headers %v without server and cf_ray", headers)
				}
				if out := e.logs.String(); strings.Contains(out, token) || strings.Contains(strings.ToLower(out), "authorization") {
					t.Errorf("request header in log:\n%s", out)
				}
			})
		})
		t.Run(sh.name+"/retry past deadline", func(t *testing.T) {
			t.Parallel()
			inner := newInner(nil)
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, inner)
				e.srv.answer("/a", with(sh.h(), "Retry-After", "2"))
				e.held(t, "/a", time.Second)
				if n := len(e.srv.hitTimes("/a")); n != 1 {
					t.Errorf("%d requests, want 1", n)
				}
				if e.l.Until().IsZero() {
					t.Error("no reset recorded")
				}
			})
		})
	}
}

// TestRoute429 checks a route 429 with its bucket header is left to disgo: no global reset, no
// warning, and disgo's retry goes out.
func TestRoute429(t *testing.T) {
	t.Parallel()
	inner := newInner(nil)
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, inner)
		e.srv.answer("/a", with(route(), "Retry-After", "0"))
		if err := e.do(t, "/a", 10*time.Second); err != nil {
			t.Fatal(err)
		}
		if n := len(e.srv.hitTimes("/a")); n != 2 {
			t.Errorf("%d requests, want 2", n)
		}
		if u := e.l.Until(); !u.IsZero() {
			t.Errorf("reset %v recorded", u)
		}
		if out := e.logs.String(); out != "" {
			t.Errorf("logged:\n%s", out)
		}
	})
}

// TestWait checks the reset's length from the headers, with the floor and the cap.
func TestWait(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		h    http.Header
		want time.Duration
	}{
		{"retry-after", with(cloudflare(), "Retry-After", "3"), 3 * time.Second},
		{"fractional", with(cloudflare(), "Retry-After", "1.5"), 1500 * time.Millisecond},
		{"zero: floor", with(cloudflare(), "Retry-After", "0"), time.Second},
		{"below floor", with(cloudflare(), "Retry-After", "0.2"), time.Second},
		{"negative: floor", with(cloudflare(), "Retry-After", "-5"), time.Second},
		{"huge: cap", with(cloudflare(), "Retry-After", "86400"), 10 * time.Minute},
		{"overflow: cap", with(cloudflare(), "Retry-After", "1e300"), 10 * time.Minute},
		{"out of range: cap", with(cloudflare(), "Retry-After", "1e999"), 10 * time.Minute},
		{"out of range negative: floor", with(cloudflare(), "Retry-After", "-1e999"), time.Second},
		{"retry-after over reset-after", with(globalNoBucket(), "Retry-After", "2", "X-RateLimit-Reset-After", "7"), 2 * time.Second},
		{"missing: reset-after", with(globalNoBucket(), "X-RateLimit-Reset-After", "2.5"), 2500 * time.Millisecond},
		{"missing: default", cloudflare(), 5 * time.Second},
		{"date: default", with(cloudflare(), "Retry-After", "Wed, 21 Oct 2026 07:28:00 GMT"), 5 * time.Second},
		{"unreadable: default, not reset-after", with(globalNoBucket(), "Retry-After", "soon", "X-RateLimit-Reset-After", "7"), 5 * time.Second},
		{"NaN: default", with(cloudflare(), "Retry-After", "NaN"), 5 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inner := newInner(nil)
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, inner)
				start := time.Now()
				e.srv.answer("/a", tt.h)
				e.held(t, "/a", 500*time.Millisecond)
				if n := len(e.srv.hitTimes("/a")); n != 1 {
					t.Errorf("%d requests, want 1", n)
				}
				if got := e.l.Until(); !got.Equal(start.Add(tt.want)) {
					t.Errorf("reset in %v, want %v", got.Sub(start), tt.want)
				}
			})
		})
	}
}

// TestResetPasses checks a call goes straight out once the reset has passed, and that a later
// reset only extends a pending one.
func TestResetPasses(t *testing.T) {
	t.Parallel()
	inner := newInner(nil)
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, inner)
		start := time.Now()
		e.srv.answer("/a", with(cloudflare(), "Retry-After", "5"))
		e.held(t, "/a", time.Second)
		unlock429(e.l, "/b", with(cloudflare(), "Retry-After", "1"))
		if got := e.l.Until(); !got.Equal(start.Add(5 * time.Second)) {
			t.Fatalf("reset in %v, want the pending 5s", got.Sub(start))
		}
		time.Sleep(5 * time.Second)
		if u := e.l.Until(); !u.IsZero() {
			t.Fatalf("reset %v still pending", u)
		}
		if err := e.do(t, "/a", time.Second); err != nil {
			t.Fatal(err)
		}
		hits := e.srv.hitTimes("/a")
		if len(hits) != 2 || !hits[1].Equal(start.Add(5*time.Second)) {
			t.Errorf("requests %v, want the second at once", hits)
		}
	})
}

// TestSecondCaller checks a call on another endpoint waits out the first one's reset, or
// returns DeadlineExceeded unsent when the reset lies past its deadline.
func TestSecondCaller(t *testing.T) {
	t.Parallel()
	t.Run("past deadline", func(t *testing.T) {
		t.Parallel()
		inner := newInner(nil)
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t, inner)
			e.srv.refuse("/a", with(cloudflare(), "Retry-After", "2"))
			e.held(t, "/a", time.Second)
			e.held(t, "/b", time.Second)
			if n := len(e.srv.hitTimes("/b")); n != 0 {
				t.Errorf("%d requests, want none", n)
			}
		})
	})
	t.Run("waits", func(t *testing.T) {
		t.Parallel()
		inner := newInner(nil)
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t, inner)
			start := time.Now()
			e.srv.refuse("/a", with(globalNoBucket(), "Retry-After", "2"))
			e.held(t, "/a", time.Second)
			if err := e.do(t, "/b", 10*time.Second); err != nil {
				t.Fatal(err)
			}
			hits := e.srv.hitTimes("/b")
			if len(hits) != 1 || !hits[0].Equal(start.Add(2*time.Second)) {
				t.Errorf("requests %v, want one at the reset, 2s on", hits)
			}
		})
	})
}

// hooked is disgo's limiter with afterWait run once, right after its first Wait took a
// bucket: where another caller's 429 can land while this one holds it.
type hooked struct {
	rest.RateLimiter
	ran       atomic.Bool
	afterWait func()
}

func (h *hooked) Wait(ctx context.Context, endpoint *rest.CompiledEndpoint) error {
	err := h.RateLimiter.Wait(ctx, endpoint)
	if err == nil && h.ran.CompareAndSwap(false, true) {
		h.afterWait() // may Wait itself
	}
	return err
}

// TestResetWhileHoldingBucket checks a reset recorded after the inner Wait took the bucket:
// the bucket is released and the call waits again; when the wait fails (ctx ends during it, or
// the reset lies past the deadline) the bucket is released too, so a later call on the same
// endpoint goes out once the reset passes.
func TestResetWhileHoldingBucket(t *testing.T) {
	t.Parallel()
	t.Run("waits again", func(t *testing.T) {
		t.Parallel()
		var e *env
		h := &hooked{afterWait: func() { unlock429(e.l, "/other", with(cloudflare(), "Retry-After", "1")) }}
		inner := newInner(func(in rest.RateLimiter) rest.RateLimiter { h.RateLimiter = in; return h })
		synctest.Test(t, func(t *testing.T) {
			e = newEnv(t, inner)
			start := time.Now()
			if err := e.do(t, "/a", 10*time.Second); err != nil {
				t.Fatal(err) // a bucket kept across the re-wait would hold the call on itself
			}
			hits := e.srv.hitTimes("/a")
			if len(hits) != 1 || !hits[0].Equal(start.Add(time.Second)) {
				t.Fatalf("requests %v, want one at the reset, 1s on", hits)
			}
			if err := e.do(t, "/a", time.Second); err != nil {
				t.Errorf("later call: %v", err)
			}
		})
	})
	tests := []struct {
		name    string
		timeout time.Duration // 0: no deadline
		cancel  time.Duration // after the reset is recorded; 0: never
		want    error
		waited  time.Duration
	}{
		{"ctx ends during the re-wait", 0, 20 * time.Millisecond, context.Canceled, 20 * time.Millisecond},
		{"reset past the deadline on the re-check", 500 * time.Millisecond, 0, context.DeadlineExceeded, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var e *env
			var cancel context.CancelFunc
			h := &hooked{afterWait: func() {
				unlock429(e.l, "/other", with(cloudflare(), "Retry-After", "1"))
				if tt.cancel > 0 {
					time.AfterFunc(tt.cancel, cancel)
				}
			}}
			inner := newInner(func(in rest.RateLimiter) rest.RateLimiter { h.RateLimiter = in; return h })
			synctest.Test(t, func(t *testing.T) {
				e = newEnv(t, inner)
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				cancel = stop
				if tt.timeout > 0 {
					var stopT context.CancelFunc
					ctx, stopT = context.WithTimeout(ctx, tt.timeout)
					defer stopT()
				}
				start := time.Now()
				err := e.doCtx(ctx, "/a")
				if !errors.Is(err, tt.want) {
					t.Errorf("err %v, want %v", err, tt.want)
				}
				if waited := time.Since(start); waited != tt.waited {
					t.Errorf("returned after %v, want %v", waited, tt.waited)
				}
				if n := len(e.srv.hitTimes("/a")); n != 0 {
					t.Errorf("%d requests, want none", n)
				}
				time.Sleep(time.Second)
				// A bucket left locked would hold this call until its context ends.
				if err := e.do(t, "/a", time.Second); err != nil {
					t.Errorf("later call: %v", err)
				}
				hits := e.srv.hitTimes("/a")
				if len(hits) != 1 || hits[0].Sub(start) > time.Second+tt.waited {
					t.Errorf("requests %v, want one at once", hits)
				}
			})
		})
	}
}

// TestRouteWithoutBucket checks route 429s without a bucket header set no global reset (disgo
// holds the route) and warn at most once a minute with the count since the last
// warning.
func TestRouteWithoutBucket(t *testing.T) {
	t.Parallel()
	inner := newInner(nil)
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, inner)
		e.srv.refuse("/a", with(routeNoBucket(), "Retry-After", "0"))
		for _, d := range []time.Duration{0, 30 * time.Second, 31 * time.Second} { // slept before each call
			time.Sleep(d)
			err := e.do(t, "/a", 10*time.Second)
			var re *rest.Error
			if !errors.As(err, &re) || re.Response.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("err %v, want disgo's last 429", err)
			}
		}
		if n := len(e.srv.hitTimes("/a")); n != 3*rest.MaxRetries {
			t.Errorf("%d requests, want %d", n, 3*rest.MaxRetries)
		}
		if u := e.l.Until(); !u.IsZero() {
			t.Errorf("reset %v recorded", u)
		}
		recs := e.logs.records(t, "route rate limit without bucket")
		// The first 429 warns; the other 9 of that call and 10 of the next are counted; the third
		// call's first 429, 61 s on, warns with them.
		wantCounts := []float64{1, 20}
		if len(recs) != len(wantCounts) {
			t.Fatalf("%d warnings, want %d:\n%s", len(recs), len(wantCounts), e.logs)
		}
		for i, r := range recs {
			if r["level"] != "WARN" || r["count"] != wantCounts[i] || r["route"] != "/a" || r["method"] != http.MethodPost {
				t.Errorf("warning %d: %v, want count %v", i, r, wantCounts[i])
			}
		}
		if n := len(e.logs.records(t, "global rate limit")); n != 0 {
			t.Errorf("%d global warnings", n)
		}
	})
}

// TestWarnOncePerReset checks one warning per pending reset: none while it is pending, a new one
// after it passed.
func TestWarnOncePerReset(t *testing.T) {
	t.Parallel()
	inner := newInner(nil)
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, inner)
		e.srv.refuse("/a", with(globalNoBucket(), "Retry-After", "1"))
		e.srv.refuse("/b", with(cloudflare(), "Retry-After", "3"))
		e.held(t, "/a", 500*time.Millisecond)
		unlock429(e.l, "/b", with(cloudflare(), "Retry-After", "3"))
		if n := len(e.logs.records(t, "global rate limit")); n != 1 {
			t.Errorf("%d warnings while pending, want 1", n)
		}
		time.Sleep(3 * time.Second)
		e.held(t, "/b", 500*time.Millisecond)
		recs := e.logs.records(t, "global rate limit")
		if len(recs) != 2 {
			t.Fatalf("%d warnings, want 2:\n%s", len(recs), e.logs)
		}
		if recs[1]["route"] != "/b" || recs[1]["cloudflare"] != true {
			t.Errorf("second warning %v", recs[1])
		}
	})
}

// closeKey marks the context TestDelegates hands Close.
type closeKey struct{}

// fakeInner records the calls Limiter delegates.
type fakeInner struct {
	mu     sync.Mutex
	closed any // the value under closeKey of the context Close was given
}

func (*fakeInner) MaxRetries() int { return 7 }

func (f *fakeInner) Close(ctx context.Context) {
	f.mu.Lock()
	f.closed = ctx.Value(closeKey{})
	f.mu.Unlock()
}

func (*fakeInner) Wait(context.Context, *rest.CompiledEndpoint) error { return nil }

func (*fakeInner) Unlock(*rest.CompiledEndpoint, *http.Response) error { return nil }

// TestDelegates checks MaxRetries and Close reach the inner limiter.
func TestDelegates(t *testing.T) {
	t.Parallel()
	in := &fakeInner{}
	l := New(in, time.Now, slog.New(slog.DiscardHandler))
	if got := l.MaxRetries(); got != 7 {
		t.Errorf("max retries %d, want 7", got)
	}
	l.Close(context.WithValue(t.Context(), closeKey{}, "close"))
	if in.closed != "close" {
		t.Error("Close not delegated with its context")
	}
}

// TestRetriesAfterOddWait checks a 429 whose Retry-After disgo can't read or trust is still retried
// after this package's wait, the answer coming back as a success.
func TestRetriesAfterOddWait(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		h    http.Header
		want time.Duration
	}{
		{"cloudflare, none", cloudflare(), 5 * time.Second},
		{"cloudflare, fractional", with(cloudflare(), "Retry-After", "1.5"), 1500 * time.Millisecond},
		{"cloudflare, past the cap", with(cloudflare(), "Retry-After", "86400"), 10 * time.Minute},
		{"global with bucket, past the cap", with(globalBucket(), "Retry-After", "86400"), 10 * time.Minute},
		{"route without bucket", with(routeNoBucket(), "Retry-After", "3"), 3 * time.Second},
		{"route without bucket, fractional", with(routeNoBucket(), "Retry-After", "1.2"), 2 * time.Second},
		{"route without bucket or wait", routeNoBucket(), 5 * time.Second},
		{"route with bucket, fractional", with(route(), "Retry-After", "0.3"), time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inner := newInner(nil)
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, inner)
				e.srv.answer("/a", tt.h)
				if err := e.do(t, "/a", time.Hour); err != nil {
					t.Fatal(err)
				}
				hits := e.srv.hitTimes("/a")
				if len(hits) != 2 {
					t.Fatalf("%d requests, want 2", len(hits))
				}
				if gap := hits[1].Sub(hits[0]); gap != tt.want {
					t.Errorf("retry after %v, want %v", gap, tt.want)
				}
			})
		})
	}
}

// TestInteractionBucketsDropped checks the bucket of an interaction whose answer had no rate limit
// headers doesn't stay for good: each has its own.
func TestInteractionBucketsDropped(t *testing.T) {
	t.Parallel()
	lg := &logs{}
	inner := rest.NewRateLimiter(rest.WithCleanupInterval(time.Millisecond),
		rest.WithRateLimiterLogger(slog.New(slog.NewJSONHandler(lg, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	l := New(inner, time.Now, slog.New(slog.DiscardHandler))
	ep := rest.CreateInteractionResponse.Compile(nil, "1", "a-token")
	if err := l.Wait(t.Context(), ep); err != nil {
		t.Fatal(err)
	}
	if err := l.Unlock(ep, &http.Response{StatusCode: http.StatusNoContent, Header: http.Header{}}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); len(lg.records(t, "cleaned up rate limit buckets")) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("bucket kept")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestNoRetry: a client on NoRetry gets a route 429 back at once, sent once; a global reset the
// shared limiter recorded holds a NoRetry call past its deadline unsent and marked ErrNotSent;
// NoRetry's Close leaves the shared limiter open.
func TestNoRetry(t *testing.T) {
	t.Parallel()
	inner := newInner(nil)
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, inner)
		nr := rest.NewClient(token, rest.WithURL("http://discord.test"), rest.WithHTTPClient(&http.Client{Transport: e.srv}),
			rest.WithRateLimiter(NoRetry(e.l)), rest.WithLogger(slog.New(slog.DiscardHandler)))
		if got := NoRetry(e.l).MaxRetries(); got != 1 {
			t.Errorf("MaxRetries = %d, want 1", got)
		}

		e.srv.answer("/emojis", with(route(), "Retry-After", "3", "X-Ratelimit-Reset-After", "3"))
		start := time.Now()
		err := nr.Do(endpoint("/emojis"), nil, nil, rest.WithCtx(t.Context()))
		var re *rest.Error
		if !errors.As(err, &re) || re.Response == nil || re.Response.StatusCode != http.StatusTooManyRequests {
			t.Errorf("err %v, want the 429", err)
		}
		if n := len(e.srv.hitTimes("/emojis")); n != 1 || time.Since(start) != 0 {
			t.Errorf("%d requests after %v, want one at once", n, time.Since(start))
		}

		e.srv.answer("/a", with(globalBucket(), "Retry-After", "30"))
		_ = e.do(t, "/a", time.Second)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		err = nr.Do(endpoint("/emojis"), nil, nil, rest.WithCtx(ctx))
		if !errors.Is(err, ErrNotSent) || !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			t.Errorf("err %v (ctx %v), want ErrNotSent and DeadlineExceeded at once", err, ctx.Err())
		}
		if n := len(e.srv.hitTimes("/emojis")); n != 1 {
			t.Errorf("%d requests, want the first only", n)
		}
		nr.Close(t.Context())
		time.Sleep(31 * time.Second)
		if err := e.do(t, "/b", time.Second); err != nil {
			t.Errorf("shared limiter after NoRetry's Close: %v", err)
		}
	})
}
