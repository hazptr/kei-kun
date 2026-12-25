package githubapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ask sends the closing query, the client's one query.
func ask(ctx context.Context, c *Client) error {
	_, err := c.Closings(ctx, "example-org/app", 5, []int{3})
	return err
}

// TestQueriesHaveTheirOwnQueue: an issue is read while a query hangs, and a second query waits for it.
func TestQueriesHaveTheirOwnQueue(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}, 2), make(chan struct{})
	var inFlight, peak atomic.Int32
	f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, _ string) {
		if r.URL.Path != "/graphql" {
			_, _ = io.WriteString(w, `{"number": 1}`)
			return
		}
		if n := inFlight.Add(1); n > peak.Load() {
			peak.Store(n)
		}
		defer inFlight.Add(-1)
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, missingIssue)
	})
	queued := make(chan struct{}, 1)
	f.c.queryGate.queued = func() { queued <- struct{}{} }
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Go(func() { errs <- ask(t.Context(), f.c) })
	<-entered
	wg.Go(func() { errs <- ask(t.Context(), f.c) })
	<-queued
	for _, kind := range []Kind{Live, Sync} {
		if _, err := f.c.Issue(t.Context(), kind, 42, 1); err != nil {
			t.Errorf("kind %d while a query hangs: %v", kind, err)
		}
	}
	if n := f.sent("/graphql"); n != 1 {
		t.Errorf("%d queries sent while one hangs", n)
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if f.sent("/graphql") != 2 || peak.Load() != 1 {
		t.Errorf("%d queries, %d at once", f.sent("/graphql"), peak.Load())
	}
}

// TestAnswerReserve: an Answer stops below 1000 remaining, where the other kinds go on.
func TestAnswerReserve(t *testing.T) {
	t.Parallel()
	var remaining atomic.Int32
	f := newFake(t, func(f *fake, w http.ResponseWriter, _ *http.Request, _ string) {
		rateHeaders(w, int(remaining.Load()), f.clk.now().Add(20*time.Minute))
		_, _ = io.WriteString(w, `{"number": 1}`)
	})
	issue := func(kind Kind) error { _, err := f.c.Issue(t.Context(), kind, 42, 1); return err }
	remaining.Store(1000)
	for range 2 { // the first learns what remains
		if err := issue(Answer); err != nil {
			t.Errorf("at 1000 remaining: %v", err)
		}
	}
	remaining.Store(999)
	if err := issue(Answer); err != nil {
		t.Error(err)
	}
	hits := f.hits.Load()
	var rl *RateLimitError
	if err := issue(Answer); !errors.As(err, &rl) || f.hits.Load() != hits {
		t.Errorf("below 1000 = %v, sent %d", err, f.hits.Load()-hits)
	}
	for _, kind := range []Kind{Sync, Live} {
		if err := issue(kind); err != nil {
			t.Errorf("kind %d at 999: %v", kind, err)
		}
	}
}

// TestAnswerQueue: an Answer goes ahead of a waiting Sync request, and its time includes the wait.
func TestAnswerQueue(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var mu sync.Mutex
	var order []string
	f := newFake(t, func(_ *fake, w http.ResponseWriter, r *http.Request, _ string) {
		n := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
		mu.Lock()
		order = append(order, n)
		mu.Unlock()
		if n == "1" {
			entered <- struct{}{}
			<-release
		}
		_, _ = io.WriteString(w, `{"number": `+n+`}`)
	})
	queued := make(chan struct{}, 1)
	f.c.gate.queued = func() { queued <- struct{}{} }
	var wg sync.WaitGroup
	send := func(kind Kind, n int) {
		wg.Go(func() {
			if _, err := f.c.Issue(t.Context(), kind, 42, n); err != nil {
				t.Errorf("issue %d: %v", n, err)
			}
		})
	}
	send(Sync, 1)
	<-entered
	send(Sync, 2)
	<-queued
	send(Answer, 3)
	<-queued
	close(release)
	wg.Wait()
	if got := strings.Join(order, " "); got != "1 3 2" {
		t.Errorf("order = %s, want the Answer ahead of the waiting Sync request", got)
	}

	if err := f.c.gate.acquire(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	defer f.c.gate.release()
	f.c.answerTimeout = 20 * time.Millisecond
	f.c.gate.queued = nil
	if _, err := f.c.Issue(t.Context(), Answer, 42, 4); !errors.Is(err, ErrQueued) {
		t.Errorf("err = %v, want ErrQueued", err)
	}
}

// TestUsedUpLimit: a request refused because its limit is used up. Queries alone wait for theirs, however
// GitHub says it; a wait it asks for, and the REST limit, hold everything.
func TestUsedUpLimit(t *testing.T) {
	t.Parallel()
	const limited = `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`
	for _, tt := range []struct {
		name       string
		rest       bool // the REST request is refused, not the query
		status     int
		resource   string
		reset      time.Duration // from now
		retryAfter string
		wait       time.Duration
		all        bool // everything waits
	}{
		{name: "query, 200", status: 200, resource: "graphql", reset: 30 * time.Minute, wait: 30 * time.Minute},
		{name: "query, 403", status: 403, resource: "graphql", reset: 30 * time.Minute, wait: 30 * time.Minute},
		{name: "query, 429", status: 429, resource: "graphql", reset: 30 * time.Minute, wait: 30 * time.Minute},
		{name: "query, 200, reset past", status: 200, resource: "graphql", reset: -time.Minute, wait: time.Minute},
		{name: "query, 403, reset past", status: 403, resource: "graphql", reset: -time.Minute, wait: time.Minute},
		{name: "query, 200, retry-after", status: 200, resource: "graphql", reset: -time.Minute, retryAfter: "120", wait: 2 * time.Minute, all: true},
		{name: "query, 403, retry-after", status: 403, resource: "graphql", reset: -time.Minute, retryAfter: "120", wait: 2 * time.Minute, all: true},
		{name: "query, 403 about another limit", status: 403, resource: "core", reset: 30 * time.Minute, wait: 30 * time.Minute, all: true},
		{name: "REST, 403", rest: true, status: 403, resource: "core", reset: 30 * time.Minute, wait: 30 * time.Minute, all: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var refused atomic.Bool
			f := newFake(t, func(f *fake, w http.ResponseWriter, r *http.Request, _ string) {
				query := r.URL.Path == "/graphql"
				if query == tt.rest || refused.Swap(true) {
					if query {
						_, _ = io.WriteString(w, missingIssue)
					} else {
						_, _ = io.WriteString(w, `{"number": 1}`)
					}
					return
				}
				rateHeaders(w, 0, f.clk.now().Add(tt.reset))
				w.Header().Set("X-RateLimit-Resource", tt.resource)
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, limited)
			})
			issue := func() error { _, err := f.c.Issue(t.Context(), Sync, 42, 1); return err }
			query := func() error { return ask(t.Context(), f.c) }
			first, other := query, issue
			if tt.rest {
				first, other = issue, query
			}
			var rl *RateLimitError
			if err := first(); !errors.As(err, &rl) || !rl.Until.Equal(f.clk.now().Add(tt.wait)) {
				t.Fatalf("err = %v (%+v), want a wait of %v", err, rl, tt.wait)
			}
			hits := f.hits.Load()
			if err := first(); !errors.As(err, &rl) || f.hits.Load() != hits {
				t.Errorf("again: %v, sent %d", err, f.hits.Load()-hits)
			}
			if err := other(); errors.As(err, &rl) != tt.all || (err == nil) == tt.all {
				t.Errorf("the other kind of request: %v, want all held %v", err, tt.all)
			}
			f.clk.add(tt.wait)
			if err := first(); err != nil {
				t.Errorf("after the wait: %v", err)
			}
		})
	}
}

// TestQueryReserves: what remains of the REST limit doesn't hold queries, nor the other way round.
func TestQueryReserves(t *testing.T) {
	t.Parallel()
	for _, spent := range []string{"core", "graphql"} {
		f := newFake(t, func(f *fake, w http.ResponseWriter, r *http.Request, _ string) {
			resource, body, remaining := "core", `{"number": 1}`, 5000
			if r.URL.Path == "/graphql" {
				resource, body = "graphql", missingIssue
			}
			if resource == spent {
				remaining = 499
			}
			rateHeaders(w, remaining, f.clk.now().Add(time.Hour))
			w.Header().Set("X-RateLimit-Resource", resource)
			_, _ = io.WriteString(w, body)
		})
		send := func() (rest, query error) {
			_, rest = f.c.Issue(t.Context(), Sync, 42, 1)
			return rest, ask(t.Context(), f.c)
		}
		if rest, query := send(); rest != nil || query != nil {
			t.Fatalf("%s: %v, %v", spent, rest, query)
		}
		rest, query := send()
		var rl *RateLimitError
		if errors.As(rest, &rl) != (spent == "core") || errors.As(query, &rl) != (spent == "graphql") {
			t.Errorf("%s spent: REST %v, query %v", spent, rest, query)
		}
	}
}
