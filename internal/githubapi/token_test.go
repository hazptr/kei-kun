package githubapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// lockedBuffer is a log's text, written from several goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// count is how many lines say msg.
func (b *lockedBuffer) count(msg string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Count(b.buf.String(), `msg="`+msg+`"`)
}

// tokenFake is a GitHub that answers 401 while refusing, and what the client logs. probe, when set,
// answers GET /rate_limit instead.
type tokenFake struct {
	*fake
	refusing atomic.Bool
	log      *lockedBuffer
}

func newTokenFake(tb testing.TB, probe http.HandlerFunc) *tokenFake {
	tb.Helper()
	tf := &tokenFake{log: &lockedBuffer{}}
	tf.refusing.Store(true)
	tf.fake = newFake(tb, func(_ *fake, w http.ResponseWriter, r *http.Request, _ string) {
		switch {
		case r.URL.Path == "/rate_limit" && probe != nil:
			probe(w, r)
		case tf.refusing.Load():
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/graphql":
			_, _ = io.WriteString(w, missingIssue)
		default:
			_, _ = io.WriteString(w, `{"number": 1}`)
		}
	})
	tf.c.log = slog.New(slog.NewTextHandler(tf.log, nil))
	return tf
}

func (tf *tokenFake) issue(tb testing.TB) error {
	tb.Helper()
	_, err := tf.c.Issue(tb.Context(), Live, 42, 1)
	return err
}

// TestTokenState: a 401 to one user of the client stops the others without a request, and the probe
// 15 minutes later lets them all go on; no feature is needed for either.
func TestTokenState(t *testing.T) {
	t.Parallel()
	f := newTokenFake(t, nil)
	if !f.c.TokenOK(t.Context()) || f.c.TokenRejected() || f.hits.Load() != 0 {
		t.Fatalf("a new client: rejected %v, %d requests", f.c.TokenRejected(), f.hits.Load())
	}
	if err := ask(t.Context(), f.c); !errors.Is(err, ErrTokenRejected) {
		t.Fatalf("err = %v", err)
	}
	if err := f.issue(t); !errors.Is(err, ErrTokenRejected) || !errors.Is(f.c.Allowed(Live), ErrTokenRejected) || f.hits.Load() != 1 {
		t.Errorf("another request: %v, %d sent", err, f.hits.Load())
	}
	f.clk.Advance(ProbeEvery - time.Second)
	if f.c.TokenOK(t.Context()) || f.hits.Load() != 1 {
		t.Errorf("before the probe is due: %d requests", f.hits.Load())
	}
	f.clk.Advance(time.Second)
	if f.c.TokenOK(t.Context()) || f.sent("/rate_limit") != 1 {
		t.Errorf("a refused probe: %d sent", f.sent("/rate_limit"))
	}
	f.refusing.Store(false)
	f.clk.Advance(ProbeEvery - time.Second)
	if f.c.TokenOK(t.Context()) || !f.c.TokenRejected() || f.sent("/rate_limit") != 1 {
		t.Errorf("before the second probe is due: %d sent", f.sent("/rate_limit"))
	}
	f.clk.Advance(time.Second)
	if !f.c.TokenOK(t.Context()) || f.c.TokenRejected() || f.sent("/rate_limit") != 2 {
		t.Errorf("the second probe: rejected %v, %d sent", f.c.TokenRejected(), f.sent("/rate_limit"))
	}
	if err := errors.Join(f.issue(t), ask(t.Context(), f.c)); err != nil {
		t.Errorf("after it: %v", err)
	}
	if r, a := f.log.count("token rejected"), f.log.count("token accepted"); r != 1 || a != 1 {
		t.Errorf("logged rejected %d times, accepted %d times", r, a)
	}
}

// TestTokenRejectedInQueue: what waits behind the refused request isn't sent.
func TestTokenRejectedInQueue(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}, 2), make(chan struct{})
	f := newFake(t, func(_ *fake, w http.ResponseWriter, _ *http.Request, _ string) {
		entered <- struct{}{}
		<-release
		w.WriteHeader(http.StatusUnauthorized)
	})
	queued := make(chan struct{}, 1)
	f.c.gate.queued = func() { queued <- struct{}{} }
	errs := make(chan error, 2)
	send := func() { _, err := f.c.Issue(t.Context(), Sync, 42, 1); errs <- err }
	go send()
	<-entered
	go send()
	<-queued
	close(release)
	for range 2 {
		if err := <-errs; !errors.Is(err, ErrTokenRejected) {
			t.Errorf("err = %v", err)
		}
	}
	if f.hits.Load() != 1 {
		t.Errorf("%d requests, want 1", f.hits.Load())
	}
}

// TestOneProbe: of 20 that ask when the probe is due, one sends it; the others are told no meanwhile.
func TestOneProbe(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	f := newTokenFake(t, func(w http.ResponseWriter, _ *http.Request) {
		<-release
		_, _ = io.WriteString(w, "{}")
	})
	if err := f.issue(t); !errors.Is(err, ErrTokenRejected) {
		t.Fatalf("err = %v", err)
	}
	f.clk.Advance(ProbeEvery)
	const callers = 20
	answers := make(chan bool, callers)
	for range callers {
		go func() { answers <- f.c.TokenOK(t.Context()) }()
	}
	for range callers - 1 {
		if <-answers {
			t.Error("told yes before the probe's answer")
		}
	}
	close(release)
	if !<-answers {
		t.Error("the probe's sender told no")
	}
	if n := f.sent("/rate_limit"); n != 1 {
		t.Errorf("%d probes", n)
	}
}

// TestProbeOutcomes: when the next probe is due after one that didn't answer 200 or 401.
func TestProbeOutcomes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		header   string // the first probe's Retry-After
		status   int
		cancel   bool // its caller leaves
		next     time.Duration
		warnings int
	}{
		{name: "GitHub asks to wait", header: "120", status: http.StatusTooManyRequests, next: 2 * time.Minute},
		{name: "a server error", status: http.StatusBadGateway, next: ProbeEvery, warnings: 1},
		{name: "the caller left", cancel: true, next: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var first atomic.Bool
			f := newTokenFake(t, func(w http.ResponseWriter, r *http.Request) {
				if first.Swap(true) {
					_, _ = io.WriteString(w, "{}")
					return
				}
				if tt.cancel {
					cancel()
					<-r.Context().Done()
					return
				}
				w.Header().Set("Retry-After", tt.header)
				w.WriteHeader(tt.status)
			})
			if err := f.issue(t); !errors.Is(err, ErrTokenRejected) {
				t.Fatalf("err = %v", err)
			}
			f.clk.Advance(ProbeEvery)
			if f.c.TokenOK(ctx) {
				t.Error("the first probe accepted")
			}
			if tt.next > 0 {
				f.clk.Advance(tt.next - time.Second)
				if f.c.TokenOK(t.Context()) || f.sent("/rate_limit") != 1 {
					t.Errorf("probed again too early: %d sent", f.sent("/rate_limit"))
				}
				f.clk.Advance(time.Second)
			}
			if !f.c.TokenOK(t.Context()) || f.sent("/rate_limit") != 2 {
				t.Errorf("the next probe: %d sent", f.sent("/rate_limit"))
			}
			if got := f.log.count("token probe failed"); got != tt.warnings {
				t.Errorf("%d warnings, want %d", got, tt.warnings)
			}
		})
	}
}
