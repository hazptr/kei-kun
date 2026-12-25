package actionq

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// Per-route pauses (ADR 0014 G3b). Each test runs in a synctest bubble with a fake Run that
// observes the results it is given, so the workers' timers and the queue's clock are one.

const (
	routeA Route = "a"
	routeB Route = "b"
)

//nolint:gochecknoglobals // test fixtures, never written
var (
	onA  = []Route{routeA}
	onB  = []Route{routeB}
	onAB = []Route{routeA, routeB}

	errServer      = &rest.Error{Response: &http.Response{StatusCode: http.StatusServiceUnavailable}}
	errRefused     = &rest.Error{Response: &http.Response{StatusCode: http.StatusForbidden}}
	errRateLimited = &rest.Error{Response: &http.Response{StatusCode: http.StatusTooManyRequests}}
	errNetwork     = &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	errTimeout     = context.DeadlineExceeded
	errOther       = errors.New("unreadable body")

	testPause = PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute}
)

func TestDefaultPause(t *testing.T) {
	t.Parallel()
	if got := DefaultPause(); got != testPause {
		t.Errorf("pause = %+v, want %+v", got, testPause)
	}
}

// pauseFor is testPause with every pause d long.
func pauseFor(d time.Duration) PauseConfig {
	return PauseConfig{After: testPause.After, Window: testPause.Window, First: d, Max: d}
}

// routeConfig is a queue of workers workers pausing routes as testPause, on the bubble's clock.
func routeConfig(workers int) Config {
	return Config{
		Workers: workers, MaxItems: actionQueueSize, Timeout: time.Minute, Bookkeeping: 5 * time.Second,
		BacklogDepth: 500, BacklogAge: time.Hour, MaxBytes: actionQueueBytes, Pause: testPause,
	}
}

// callItem is an item on key named name listing routes, whose Run observes each of errs on
// route in turn.
func callItem(key snowflake.ID, name string, routes []Route, route Route, errs ...error) Item {
	return Item{Key: key, Name: name, Routes: routes, Size: 100, Run: func(ctx context.Context) error {
		for _, err := range errs {
			Observe(ctx, route, err)
		}
		return nil
	}}
}

// failures is n copies of err.
func failures(n int, err error) []error {
	out := make([]error, n)
	for i := range out {
		out[i] = err
	}
	return out
}

// openRoute runs an item, on key 999 and listing nothing, that fails route After times, and
// checks it opened.
func openRoute(t *testing.T, q *Queue, route Route) {
	t.Helper()
	q.Enqueue(t.Context(), callItem(999, "opener", nil, route, failures(testPause.After, errServer)...))
	synctest.Wait()
	if got := stateOf(q, route); got != "open" {
		t.Fatalf("route %s %s after %d failures, want open", route, got, testPause.After)
	}
}

// stateOf is route's state in Stats, "" if never observed.
func stateOf(q *Queue, route Route) string {
	return q.Stats().Routes[route].State
}

// fakeCall is a Discord call a test switches between failing and working; it records when each
// call started.
type fakeCall struct {
	mu     sync.Mutex
	err    error
	starts []time.Time
}

func (c *fakeCall) set(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err
}

func (c *fakeCall) do(ctx context.Context, route Route) {
	c.mu.Lock()
	err := c.err
	c.starts = append(c.starts, time.Now())
	c.mu.Unlock()
	Observe(ctx, route, err)
}

func (c *fakeCall) calls() []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.starts)
}

// routed is an item of r named name on key listing routes, recording that it ran and making
// call on route A if call is set.
func (r *recorder) routed(key snowflake.ID, name string, routes []Route, call *fakeCall) Item {
	it := r.item(key, name)
	it.Routes = routes
	run := it.Run
	it.Run = func(ctx context.Context) error {
		if call != nil {
			call.do(ctx, routeA)
		}
		return run(ctx)
	}
	return it
}

// TestRouteClassify: After transient failures in a row open a route, whether 5xx, transport
// failures or timeouts; an answer (a success, a refusal, a 429) after 4 resets the run, so 5
// more are needed; Cancelled and Other change nothing.
func TestRouteClassify(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		errs []error
		want string
		run  int
	}{
		{"5xx", failures(5, errServer), "open", 5},
		{"network", failures(5, errNetwork), "open", 5},
		{"timeout", failures(5, errTimeout), "open", 5},
		{"4 then success", append(failures(4, errServer), nil), "closed", 0},
		{"4 then refused", append(failures(4, errServer), errRefused), "closed", 0},
		{"4 then rate limited", append(failures(4, errServer), errRateLimited), "closed", 0},
		{"success restarts the run", append(append(failures(4, errServer), nil), failures(4, errServer)...), "closed", 4},
		{"run restarted reaches 5", append(append(failures(4, errServer), errRefused), failures(5, errServer)...), "open", 5},
		{"cancelled and other ignored", append(failures(4, errServer), context.Canceled, errOther, errServer), "open", 5},
		{"only ignored", []error{context.Canceled, errOther, context.Canceled}, "closed", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
				startQueue(t, q)
				q.Enqueue(t.Context(), callItem(1, "calls", nil, routeA, tt.errs...))
				synctest.Wait()
				st := q.Stats().Routes[routeA]
				if st.State != tt.want || st.Run != tt.run {
					t.Errorf("route = %+v, want %s with run %d", st, tt.want, tt.run)
				}
			})
		})
	}
}

// TestRouteWindow: a failure more than Window after the route's previous one starts a new run
// at 1.
func TestRouteWindow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		q.Enqueue(t.Context(), callItem(1, "calls", nil, routeA, failures(4, errServer)...))
		synctest.Wait()
		time.Sleep(testPause.Window + time.Second)
		q.Enqueue(t.Context(), callItem(1, "calls", nil, routeA, errServer))
		synctest.Wait()
		if st := q.Stats().Routes[routeA]; st.State != "closed" || st.Run != 1 {
			t.Fatalf("route = %+v, want closed with run 1", st)
		}
		time.Sleep(testPause.Window) // exactly Window: still the same run
		q.Enqueue(t.Context(), callItem(1, "calls", nil, routeA, failures(4, errServer)...))
		synctest.Wait()
		if got := stateOf(q, routeA); got != "open" {
			t.Errorf("route %s, want open after 5 within the window", got)
		}
	})
}

// TestRouteIgnoredWhileGlobal: observations made while a global reset is pending are ignored,
// timeouts included.
func TestRouteIgnoredWhileGlobal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		cfg := routeConfig(1)
		cfg.Global = g
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		start := make(chan struct{})
		q.Enqueue(t.Context(), Item{Key: 1, Name: "calls", Run: func(ctx context.Context) error {
			<-start
			for _, err := range append(failures(5, errServer), failures(5, errTimeout)...) {
				Observe(ctx, routeA, err)
			}
			return nil
		}})
		synctest.Wait()
		g.set(time.Minute)
		close(start)
		synctest.Wait()
		if st := q.Stats().Routes[routeA]; st.State != "closed" || st.Run != 0 || st.Ignored != 10 || st.Failures != 0 {
			t.Errorf("route = %+v, want closed, all 10 ignored", st)
		}
	})
}

// TestObserveOutsideItem: Observe on a context outside any item, or after its item finished,
// does nothing.
func TestObserveOutsideItem(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		for range 10 {
			Observe(t.Context(), routeA, errServer)
		}
		var kept context.Context
		q.Enqueue(t.Context(), Item{Key: 1, Name: "keeps", Run: func(ctx context.Context) error {
			kept = ctx //nolint:fatcontext // the test observes on it after the item finished
			return nil
		}})
		synctest.Wait()
		for range 10 {
			Observe(kept, routeA, errServer)
		}
		if st := q.Stats().Routes; len(st) != 0 {
			t.Errorf("routes = %+v, want none observed", st)
		}
	})
}

// TestObserveAfterOwnContext: an observation after the item's own context ended, by its
// Timeout or by Drain's cut, is ignored; a Timeout from a 5 s sub-deadline derived from it
// counts.
func TestObserveAfterOwnContext(t *testing.T) {
	t.Parallel()
	afterEnd := func(ctx context.Context) error {
		<-ctx.Done()
		for range 5 {
			Observe(ctx, routeA, errTimeout)
		}
		return nil
	}
	t.Run("timeout", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
			startQueue(t, q)
			q.Enqueue(t.Context(), Item{Key: 1, Name: "late", Run: afterEnd})
			time.Sleep(2 * time.Minute)
			synctest.Wait()
			if st := q.Stats().Routes[routeA]; st.State != "closed" || st.Ignored != 5 {
				t.Errorf("route = %+v, want closed, 5 ignored", st)
			}
		})
	})
	t.Run("drain cut", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
			q.Enqueue(t.Context(), Item{Key: 1, Name: "late", Run: afterEnd})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := q.Drain(ctx); err != nil {
				t.Errorf("drain = %v", err)
			}
			if st := q.Stats().Routes[routeA]; st.State != "closed" || st.Ignored != 5 {
				t.Errorf("route = %+v, want closed, 5 ignored", st)
			}
		})
	})
	t.Run("sub-deadline counts", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
			startQueue(t, q)
			q.Enqueue(t.Context(), Item{Key: 1, Name: "fetches", Run: func(ctx context.Context) error {
				for range 5 {
					sub, cancel := context.WithTimeout(ctx, 5*time.Second)
					<-sub.Done()
					Observe(sub, routeA, sub.Err())
					cancel()
				}
				return nil
			}})
			time.Sleep(5 * 5 * time.Second)
			synctest.Wait()
			if got := stateOf(q, routeA); got != "open" {
				t.Errorf("route %s after 5 sub-deadline timeouts, want open", got)
			}
		})
	})
}

// TestRouteRunningNotInterrupted: an item listing A that is running when A opens goes on.
func TestRouteRunningNotInterrupted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(2), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		release := make(chan struct{})
		var interrupted atomic.Bool
		q.Enqueue(t.Context(), Item{Key: 50, Name: "running", Routes: onA, Run: func(ctx context.Context) error {
			<-release
			interrupted.Store(ctx.Err() != nil)
			return nil
		}})
		synctest.Wait()
		openRoute(t, q, routeA) // on the other worker
		close(release)
		synctest.Wait()
		if interrupted.Load() {
			t.Error("the running item was cancelled")
		}
	})
}

// TestRouteHolding: with route A open, items listing A wait in order, per key and across keys,
// while items listing only B run; an item listing A and B waits while either is open; held
// items keep their bytes and their Drop never runs. When A closes, the held items run in the
// queue's order.
func TestRouteHolding(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cfg := routeConfig(1)
		cfg.Pause = pauseFor(time.Hour) // A stays open until a call gets through
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		r := &recorder{}
		var dropped atomic.Int32
		for _, it := range []Item{
			r.routed(1, "1a", onA, nil), r.routed(2, "2a", onA, nil), r.routed(3, "3b", onB, nil),
			r.routed(1, "1b", nil, nil), r.routed(4, "4ab", onAB, nil), r.routed(5, "5", nil, nil),
		} {
			it.Drop = func() int { dropped.Add(1); return 1 }
			q.Enqueue(t.Context(), it)
		}
		synctest.Wait()
		if got, want := r.got(), []string{"3b", "5"}; !slices.Equal(got, want) {
			t.Fatalf("ran %v while A was open, want %v", got, want)
		}
		if st := q.Stats(); st.Bytes != 4*100 || dropped.Load() != 0 {
			t.Errorf("bytes %d, %d dropped; want the 4 held items' 400 bytes, none dropped", st.Bytes, dropped.Load())
		}
		// A non-probe item's success on A closes it.
		q.Enqueue(t.Context(), callItem(6, "gets through", nil, routeA, nil))
		synctest.Wait()
		if got, want := r.got(), []string{"3b", "5", "1a", "2a", "4ab", "1b"}; !slices.Equal(got, want) {
			t.Errorf("ran %v after A closed, want %v", got, want)
		}
	})
}

// TestRouteHoldingEither: an item listing A and B waits while B alone is open.
func TestRouteHoldingEither(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeB)
		r := &recorder{}
		q.Enqueue(t.Context(), r.routed(1, "ab", onAB, nil))
		q.Enqueue(t.Context(), r.routed(2, "a", onA, nil))
		synctest.Wait()
		if got := r.got(); !slices.Equal(got, []string{"a"}) {
			t.Errorf("ran %v with B open, want only the item listing A", got)
		}
		time.Sleep(testPause.First) // it probes B and runs before the cleanup's Drain
		synctest.Wait()
	})
}

// TestRouteProbe: at the pause's end exactly one item listing A runs, as its probe; its success
// closes A and the held items then run in order; the closing is logged with its attributes.
func TestRouteProbe(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &logRecorder{}
		q := New(routeConfig(4), time.Now, slog.New(logs))
		startQueue(t, q)
		openRoute(t, q, routeA)
		opened := time.Now()
		r := &recorder{}
		release := make(chan struct{})
		var running atomic.Int32
		call := &fakeCall{}
		for i := range snowflake.ID(4) {
			it := r.routed(i+1, string(rune('w'+i)), onA, nil)
			run := it.Run
			it.Run = func(ctx context.Context) error {
				running.Add(1)
				<-release
				err := run(ctx) // recorded before its call can close A
				call.do(ctx, routeA)
				return err
			}
			q.Enqueue(t.Context(), it)
		}
		time.Sleep(testPause.First - time.Millisecond)
		synctest.Wait()
		if running.Load() != 0 {
			t.Fatal("an item ran before the pause ended")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if got := running.Load(); got != 1 {
			t.Fatalf("%d items running at the pause's end, want the one probe", got)
		}
		if got := stateOf(q, routeA); got != "probing" {
			t.Errorf("route %s, want probing", got)
		}
		close(release)
		synctest.Wait()
		got := r.got()
		if len(got) != 4 || got[0] != "w" {
			t.Errorf("ran %v, want the probe w, then the 3 held", got)
		}
		if got := stateOf(q, routeA); got != "closed" {
			t.Errorf("route %s after the probe's success, want closed", got)
		}
		lines := logs.lines("actions resumed")
		if len(lines) != 1 || lines[0]["route"] != "a" || lines[0]["tries"] != "1" || lines[0]["held"] != "3" ||
			lines[0]["paused_for"] != time.Since(opened).String() || lines[0]["level"] != "INFO" {
			t.Errorf("resumed lines = %v, want one for a after 5s, 1 try, 3 held", lines)
		}
	})
}

// lines is the attributes (and level) of each record with message msg, in order.
func (l *logRecorder) lines(msg string) []map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]string
	for i := range l.records {
		if l.records[i].Message == msg {
			a := attrs(l.records[i])
			a["level"] = l.records[i].Level.String()
			out = append(out, a)
		}
	}
	return out
}

// TestRouteProbeBackoff: a failed probe reopens the route for 10, 20, 40, then 60 s, never
// more; each failed probe is logged at info with its tries and until, the opening once at warn.
func TestRouteProbeBackoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &logRecorder{}
		q := New(routeConfig(4), time.Now, slog.New(logs))
		startQueue(t, q)
		call := &fakeCall{}
		call.set(errServer)
		r := &recorder{}
		start := time.Now()
		for i := range snowflake.ID(5) {
			q.Enqueue(t.Context(), callItem(100+i, "fails", onA, routeA, errServer))
		}
		synctest.Wait()
		if got := stateOf(q, routeA); got != "open" {
			t.Fatalf("route %s, want open", got)
		}
		for i := range snowflake.ID(10) {
			q.Enqueue(t.Context(), r.routed(i+1, "held", onA, call))
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		got := make([]time.Duration, 0, 10)
		for _, at := range call.calls() {
			got = append(got, at.Sub(start))
		}
		want := []time.Duration{5, 15, 35, 75, 135, 195, 255, 315, 375, 435}
		for i := range want {
			want[i] *= time.Second
		}
		if !slices.Equal(got, want) {
			t.Errorf("probes at %v, want %v", got, want)
		}
		if n := logs.count(slog.LevelWarn); n != 1 {
			t.Errorf("%d warnings, want the one opening", n)
		}
		opening := logs.lines("actions paused: transient failures")
		if len(opening) != 1 || opening[0]["route"] != "a" || opening[0]["failures"] != "5" ||
			opening[0]["err"] != errServer.Error() || opening[0]["until"] != start.Add(5*time.Second).Round(0).String() {
			t.Errorf("opening = %v", opening)
		}
		ext := logs.lines("actions pause extended")
		if len(ext) != 10 || ext[0]["tries"] != "1" || ext[0]["until"] != start.Add(15*time.Second).Round(0).String() ||
			ext[3]["until"] != start.Add(135*time.Second).Round(0).String() || ext[9]["tries"] != "10" || ext[0]["level"] != "INFO" {
			t.Errorf("extended = %v", ext)
		}
	})
}

// TestRouteProbeFreed: a probe that finishes with no observation on A, with only an Other one,
// or that panics, frees the probe and the next item probes.
func TestRouteProbeFreed(t *testing.T) {
	t.Parallel()
	for name, run := range map[string]func(ctx context.Context) error{
		"no observation": func(context.Context) error { return nil },
		"only other":     func(ctx context.Context) error { Observe(ctx, routeA, errOther); return nil },
		"on another route": func(ctx context.Context) error {
			Observe(ctx, routeB, errServer)
			return nil
		},
		"panics": func(context.Context) error { panic("probe") }, //nolint:forbidigo // the panic under test
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				q := New(routeConfig(2), time.Now, slog.New(&logRecorder{}))
				startQueue(t, q)
				openRoute(t, q, routeA)
				q.Enqueue(t.Context(), Item{Key: 1, Name: "probe", Routes: onA, Run: run})
				r := &recorder{}
				call := &fakeCall{}
				call.set(errServer)
				q.Enqueue(t.Context(), r.routed(2, "next", onA, call))
				time.Sleep(testPause.First)
				synctest.Wait()
				if got := call.calls(); len(got) != 1 || !got[0].Equal(time.Now()) {
					t.Errorf("next probe calls at %v, want one now", got)
				}
				if got := stateOf(q, routeA); got != "open" {
					t.Errorf("route %s after the next probe failed, want open", got)
				}
			})
		})
	}
}

// TestRouteLateProbe: a probe's observation after another item closed A counts as a
// closed-state one: a failure adds 1 to the run and A stays closed.
func TestRouteLateProbe(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(2), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		release := make(chan struct{})
		q.Enqueue(t.Context(), Item{Key: 1, Name: "probe", Routes: onA, Run: func(ctx context.Context) error {
			<-release
			Observe(ctx, routeA, errServer)
			return nil
		}})
		time.Sleep(testPause.First)
		synctest.Wait()
		q.Enqueue(t.Context(), callItem(2, "other", nil, routeA, nil))
		synctest.Wait()
		if got := stateOf(q, routeA); got != "closed" {
			t.Fatalf("route %s after another item's success, want closed", got)
		}
		close(release)
		synctest.Wait()
		if st := q.Stats().Routes[routeA]; st.State != "closed" || st.Run != 1 {
			t.Errorf("route = %+v, want closed with run 1", st)
		}
	})
}

// TestRouteProbeAnswer: a probe's Refused or RateLimited result closes the route.
func TestRouteProbeAnswer(t *testing.T) {
	t.Parallel()
	for _, err := range []error{errRefused, errRateLimited} {
		t.Run(err.Error(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
				startQueue(t, q)
				openRoute(t, q, routeA)
				q.Enqueue(t.Context(), callItem(1, "probe", onA, routeA, err))
				time.Sleep(testPause.First)
				synctest.Wait()
				if got := stateOf(q, routeA); got != "closed" {
					t.Errorf("route %s, want closed", got)
				}
			})
		})
	}
}

// TestRouteNonProbe: an item that isn't the probe changes nothing on A with a failure and
// closes it with a success, while A is open and while it probes.
func TestRouteNonProbe(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(2), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		until := q.Stats().Routes[routeA].Until
		q.Enqueue(t.Context(), callItem(1, "fails", nil, routeA, failures(10, errServer)...))
		synctest.Wait()
		if st := q.Stats().Routes[routeA]; st.State != "open" || !st.Until.Equal(until) {
			t.Fatalf("route = %+v after a non-probe's failures, want open until %v", st, until)
		}
		release := make(chan struct{})
		defer close(release)
		q.Enqueue(t.Context(), Item{Key: 2, Name: "probe", Routes: onA, Run: func(context.Context) error {
			<-release
			return nil
		}})
		time.Sleep(testPause.First)
		synctest.Wait()
		q.Enqueue(t.Context(), callItem(3, "fails", nil, routeA, errServer))
		synctest.Wait()
		if got := stateOf(q, routeA); got != "probing" {
			t.Fatalf("route %s after a non-probe's failure while probing, want probing", got)
		}
		q.Enqueue(t.Context(), callItem(3, "works", nil, routeA, nil))
		synctest.Wait()
		if got := stateOf(q, routeA); got != "closed" {
			t.Errorf("route %s after a non-probe's success while probing, want closed", got)
		}
	})
}

// TestRouteProbeCap: a probe is still subject to the caps: the item listing A waits for its
// class's slot past the pause's end.
func TestRouteProbeCap(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cfg := routeConfig(2)
		cfg.Caps = map[Class]int{"ban": 1}
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		release := make(chan struct{})
		q.Enqueue(t.Context(), holdingItem(1, "ban", release))
		call := &fakeCall{}
		r := &recorder{}
		it := r.routed(2, "probe", onA, call)
		it.Class = "ban"
		q.Enqueue(t.Context(), it)
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := call.calls(); len(got) != 0 {
			t.Fatalf("probe ran at %v with its class at its cap", got)
		}
		close(release)
		synctest.Wait()
		if got := stateOf(q, routeA); len(call.calls()) != 1 || got != "closed" {
			t.Errorf("%d probe calls, route %s; want the probe run once the slot freed, A closed", len(call.calls()), got)
		}
	})
}

// TestRouteProbeGlobal: a global reset pending starts no probe; once it passes, the probe goes
// first.
func TestRouteProbeGlobal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		cfg := routeConfig(1)
		cfg.Global = g
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		reset := g.set(time.Minute)
		r := &recorder{}
		call := &fakeCall{}
		q.Enqueue(t.Context(), r.routed(1, "probe", onA, call))
		q.Enqueue(t.Context(), r.routed(2, "other", nil, nil))
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if got := stateOf(q, routeA); len(r.got()) != 0 || got != "probing" {
			t.Fatalf("ran %v, route %s during the reset; want nothing run, A probing", r.got(), got)
		}
		time.Sleep(time.Until(reset))
		synctest.Wait()
		if got := r.got(); !slices.Equal(got, []string{"probe", "other"}) {
			t.Errorf("ran %v after the reset, want the probe first", got)
		}
		if got := call.calls(); len(got) != 1 || !got[0].Equal(reset) {
			t.Errorf("probe at %v, want at the reset's end %v", got, reset)
		}
	})
}

// TestRouteHealth: health is Degraded while A is
// open (with the held count and the next try, after the global text), while A probes with an
// item held or its probe running, and OK with A probing and nothing waiting for it.
func TestRouteHealth(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		cfg := routeConfig(2)
		cfg.Global = g
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		check := func(what string, wantState core.State, want string) {
			t.Helper()
			if state, text, _ := healthtest.Queue(t, q); state != wantState || text != want {
				t.Errorf("%s: health = %v %q; want %v %q", what, state, text, wantState, want)
			}
		}
		check("before", core.StateOK, "")
		openRoute(t, q, routeA)
		until := time.Now().Add(testPause.First).UTC().Format(time.RFC3339)
		check("open, nothing held", core.StateDegraded, "Paused: Discord isn't answering, 0 waiting, retry "+until)
		release := make(chan struct{})
		q.Enqueue(t.Context(), Item{Key: 1, Name: "probe", Routes: onA, Run: func(context.Context) error {
			<-release
			return nil
		}})
		q.Enqueue(t.Context(), Item{Key: 2, Name: "held", Routes: onAB, Run: func(context.Context) error { return nil }})
		check("open, 2 held", core.StateDegraded, "Paused: Discord isn't answering, 2 waiting, retry "+until)
		reset := g.set(time.Second).UTC().Format(time.RFC3339)
		check("global first", core.StateDegraded, "Paused: Discord's rate limit, retry "+reset)
		time.Sleep(testPause.First)
		synctest.Wait()
		check("probe running, one held", core.StateDegraded, "Paused: Discord isn't answering, 1 waiting")
		close(release)
		synctest.Wait() // the probe found nothing to do: freed; the held item probes, finds nothing too
		check("probing, nothing waiting", core.StateOK, "")
		release = make(chan struct{})
		q.Enqueue(t.Context(), Item{Key: 4, Name: "probe", Routes: onA, Run: func(context.Context) error {
			<-release
			return nil
		}})
		synctest.Wait()
		check("probe running, nothing held", core.StateDegraded, "Paused: Discord isn't answering, 0 waiting")
		close(release)
		synctest.Wait()
		openRoute(t, q, routeB)
		untilB := time.Now().Add(testPause.First).UTC().Format(time.RFC3339)
		q.Enqueue(t.Context(), Item{Key: 3, Name: "held", Routes: onAB, Run: func(context.Context) error { return nil }})
		check("a probing with one waiting, b open", core.StateDegraded, "Paused: Discord isn't answering, 1 waiting, retry "+untilB)
		time.Sleep(testPause.First) // it probes and runs before the cleanup's Drain
		synctest.Wait()
	})
}

// TestRouteTooMany: a queue tracks 16 routes; the 17th is logged at error once and ignored.
func TestRouteTooMany(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &logRecorder{}
		q := New(routeConfig(1), time.Now, slog.New(logs))
		startQueue(t, q)
		q.Enqueue(t.Context(), Item{Key: 1, Name: "many", Run: func(ctx context.Context) error {
			for i := range 20 {
				for range 5 {
					Observe(ctx, Route(rune('a'+i)), errServer)
				}
			}
			return nil
		}})
		synctest.Wait()
		st := q.Stats().Routes
		if len(st) != maxRoutes {
			t.Errorf("%d routes tracked, want %d", len(st), maxRoutes)
		}
		if _, ok := st["q"]; ok {
			t.Error("the 17th route was tracked")
		}
		lines := logs.lines("action route ignored: too many routes")
		if len(lines) != 1 || lines[0]["route"] != "q" || lines[0]["level"] != "ERROR" {
			t.Errorf("lines = %v, want one error for q", lines)
		}
	})
}

// TestNewValidatesPause: with After above 0, Window and First must be above 0 and Max at least
// First; After may not be negative; the zero PauseConfig is valid.
func TestNewValidatesPause(t *testing.T) {
	t.Parallel()
	for name, p := range map[string]PauseConfig{
		"negative after": {After: -1},
		"no window":      {After: 5, Window: 0, First: time.Second, Max: time.Second},
		"no first":       {After: 5, Window: time.Minute, First: 0, Max: time.Second},
		"max below":      {After: 5, Window: time.Minute, First: time.Second, Max: time.Second - 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := routeConfig(1)
			cfg.Pause = p
			defer func() {
				if recover() == nil {
					t.Error("New accepted it")
				}
			}()
			New(cfg, time.Now, slog.New(slog.DiscardHandler))
		})
	}
	for _, p := range []PauseConfig{
		{}, // never pauses
		{After: 0, Window: -1, First: -1},
		{After: 1, Window: time.Second, First: time.Second, Max: time.Second},
	} {
		cfg := routeConfig(1)
		cfg.Pause = p
		New(cfg, time.Now, slog.New(slog.DiscardHandler)) // panics if refused
	}
}

// TestRouteNeverPauses: with the zero PauseConfig, routes are observed but never pause.
func TestRouteNeverPauses(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cfg := routeConfig(1)
		cfg.Pause = PauseConfig{}
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		q.Enqueue(t.Context(), callItem(1, "calls", onA, routeA, failures(20, errServer)...))
		r := &recorder{}
		q.Enqueue(t.Context(), r.routed(2, "next", onA, nil))
		synctest.Wait()
		if st := q.Stats().Routes[routeA]; st.State != "closed" || st.Failures != 20 || len(r.got()) != 1 {
			t.Errorf("route = %+v, ran %v; want closed, 20 failures counted, the next item run", st, r.got())
		}
		if state, text, _ := healthtest.Queue(t, q); state != core.StateOK {
			t.Errorf("health = %v %q, want OK", state, text)
		}
	})
}

// TestRouteHeldNoCapSlot: a held item takes no slot of its class's cap: another item of the
// class runs past it.
func TestRouteHeldNoCapSlot(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cfg := routeConfig(2)
		cfg.Caps = map[Class]int{"ban": 1}
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		r := &recorder{}
		held := r.routed(1, "held", onA, nil)
		held.Class = "ban"
		q.Enqueue(t.Context(), held)
		next := r.item(2, "next")
		next.Class = "ban"
		q.Enqueue(t.Context(), next)
		synctest.Wait()
		if got := r.got(); !slices.Equal(got, []string{"next"}) {
			t.Errorf("ran %v, want the other ban item past the held one", got)
		}
		time.Sleep(testPause.First)
		synctest.Wait()
	})
}

// TestRoutePauseResetsAfterClose: after a close, the next opening pauses for First again, not
// for the pause the probes had backed off to, and counts its tries afresh.
func TestRoutePauseResetsAfterClose(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &logRecorder{}
		q := New(routeConfig(1), time.Now, slog.New(logs))
		startQueue(t, q)
		openRoute(t, q, routeA)
		call := &fakeCall{}
		call.set(errServer)
		r := &recorder{}
		for i := range snowflake.ID(4) {
			q.Enqueue(t.Context(), r.routed(i+1, "probe", onA, call))
		}
		time.Sleep(35 * time.Second) // probes failed at 5, 15 and 35 s: paused for 40 s
		synctest.Wait()
		if st := q.Stats().Routes[routeA]; st.State != "open" || time.Until(st.Until) != 40*time.Second {
			t.Fatalf("route = %+v, want open for 40 s", st)
		}
		call.set(nil)
		time.Sleep(40 * time.Second) // the fourth probe closes it
		synctest.Wait()
		if got := stateOf(q, routeA); got != "closed" {
			t.Fatalf("route %s, want closed", got)
		}
		openRoute(t, q, routeA)
		if st := q.Stats().Routes[routeA]; time.Until(st.Until) != testPause.First {
			t.Errorf("reopened until %v from now, want First, %v", time.Until(st.Until), testPause.First)
		}
		q.Enqueue(t.Context(), callItem(9, "probe", onA, routeA, errServer))
		time.Sleep(testPause.First)
		synctest.Wait()
		ext := logs.lines("actions pause extended")
		if last := ext[len(ext)-1]; last["tries"] != "1" || last["until"] != time.Now().Add(2*testPause.First).Round(0).String() {
			t.Errorf("first failed probe after the reopening = %v, want try 1, paused for 10 s", last)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
	})
}

// TestRouteReopenFromNow: a failed probe reopens the route from when its call failed, not from
// when the probe started.
func TestRouteReopenFromNow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		start := time.Now()
		openRoute(t, q, routeA)
		q.Enqueue(t.Context(), Item{Key: 1, Name: "slow probe", Routes: onA, Run: func(ctx context.Context) error {
			time.Sleep(3 * time.Second) // the call's time
			Observe(ctx, routeA, errServer)
			return nil
		}})
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if until := q.Stats().Routes[routeA].Until; !until.Equal(start.Add(5*time.Second + 3*time.Second + 10*time.Second)) {
			t.Errorf("reopened until %v after the start, want 18 s", until.Sub(start))
		}
		time.Sleep(time.Minute)
		synctest.Wait()
	})
}

// TestRouteCloseWakes: a route closed by an item still running wakes the waiting workers: a
// held item runs before the closing item finishes.
func TestRouteCloseWakes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cfg := routeConfig(2)
		cfg.Pause = pauseFor(time.Hour)
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		r := &recorder{}
		q.Enqueue(t.Context(), r.routed(1, "held", onA, nil))
		synctest.Wait()
		release := make(chan struct{})
		q.Enqueue(t.Context(), Item{Key: 2, Name: "closer", Run: func(ctx context.Context) error {
			time.Sleep(time.Second) // the other worker waits by then, with no timer before the hour
			Observe(ctx, routeA, nil)
			<-release
			return nil
		}})
		time.Sleep(time.Second)
		synctest.Wait()
		if got := r.got(); !slices.Equal(got, []string{"held"}) {
			t.Errorf("ran %v while the closer ran, want the held item", got)
		}
		close(release)
		synctest.Wait()
	})
}

// TestRouteProbeTwoRoutes: an item listing A and B, both probing, probes both at once: while it
// runs, items listing only A or only B are held; its success on A closes A and frees B's probe
// for the next item listing B.
func TestRouteProbeTwoRoutes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(3), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		openRoute(t, q, routeB)
		release := make(chan struct{})
		q.Enqueue(t.Context(), Item{Key: 1, Name: "both", Routes: onAB, Run: func(ctx context.Context) error {
			<-release
			Observe(ctx, routeA, nil)
			return nil
		}})
		time.Sleep(testPause.First)
		synctest.Wait()
		r := &recorder{}
		callB := &fakeCall{}
		q.Enqueue(t.Context(), r.routed(2, "a", onA, nil))
		bItem := r.routed(3, "b", onB, nil)
		runB := bItem.Run
		bItem.Run = func(ctx context.Context) error { callB.do(ctx, routeB); return runB(ctx) }
		q.Enqueue(t.Context(), bItem)
		synctest.Wait()
		if got := r.got(); len(got) != 0 {
			t.Fatalf("ran %v while one item probed A and B, want both held", got)
		}
		close(release)
		synctest.Wait()
		if got := r.got(); len(got) != 2 || len(callB.calls()) != 1 {
			t.Errorf("ran %v, %d calls on B; want both, b probing B", got, len(callB.calls()))
		}
		if a, b := stateOf(q, routeA), stateOf(q, routeB); a != "closed" || b != "closed" {
			t.Errorf("routes a %s, b %s; want both closed", a, b)
		}
	})
}

// TestRouteExpireWhileHeld: an item held by an open route expires at its MaxAge on the workers'
// timer, though the route's pause ends later.
func TestRouteExpireWhileHeld(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cfg := routeConfig(1)
		cfg.Pause, cfg.MaxAge = pauseFor(time.Hour), time.Minute
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		var dropped atomic.Int32
		q.Enqueue(t.Context(), Item{
			Key: 1, Name: "held", Routes: onA, Size: 100,
			Run:  func(context.Context) error { t.Error("the held item ran"); return nil },
			Drop: func() int { dropped.Add(1); return 1 },
		})
		time.Sleep(time.Minute)
		synctest.Wait()
		if st := q.Stats(); st.Expired != 1 || dropped.Load() != 1 || st.Bytes != 0 {
			t.Errorf("stats %+v, %d dropped; want the held item expired at its minute", st, dropped.Load())
		}
		q.Enqueue(t.Context(), callItem(2, "closer", nil, routeA, nil))
		synctest.Wait()
	})
}

// TestAttempt: an optional call on a route the item doesn't list is skipped while the route is
// open and holds no item; once the pause ends the first item to attempt it probes it, and its
// answer closes the route. Outside an item it is always attempted.
func TestAttempt(t *testing.T) {
	t.Parallel()
	if !Attempt(t.Context(), routeA) {
		t.Error("outside an item: not attempted")
	}
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(1), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		openRoute(t, q, routeA)
		var mu sync.Mutex
		var tried []bool
		attempt := func(err error) Item {
			return Item{Key: 1, Name: "optional", Routes: onB, Size: 100, Run: func(ctx context.Context) error {
				Observe(ctx, routeB, nil)
				ok := Attempt(ctx, routeA)
				if ok {
					Observe(ctx, routeA, err)
				}
				mu.Lock()
				tried = append(tried, ok)
				mu.Unlock()
				return nil
			}}
		}
		q.Enqueue(t.Context(), attempt(nil))
		synctest.Wait()
		if got := stateOf(q, routeA); got != "open" {
			t.Fatalf("route %s, want open", got)
		}
		time.Sleep(testPause.First)
		q.Enqueue(t.Context(), attempt(errServer))
		synctest.Wait()
		if got := stateOf(q, routeA); got != "open" {
			t.Fatalf("after a failed probe %s, want open again", got)
		}
		time.Sleep(2 * testPause.First)
		q.Enqueue(t.Context(), attempt(nil))
		synctest.Wait()
		if got := stateOf(q, routeA); got != "closed" {
			t.Fatalf("after an answered probe %s, want closed", got)
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(tried, []bool{false, true, true}) {
			t.Errorf("attempted %v, want skipped while open, then the probes", tried)
		}
	})
}

// TestRouteEndsBetweenReadings: a pause that ends between any two of a worker's readings of the
// clock still ends for the item it holds.
func TestRouteEndsBetweenReadings(t *testing.T) {
	t.Parallel()
	for reading := range int64(12) {
		synctest.Test(t, func(t *testing.T) {
			var armed atomic.Bool
			var readings atomic.Int64
			now := func() time.Time {
				if armed.Load() && readings.Add(1) > reading {
					return time.Now().Add(time.Second)
				}
				return time.Now()
			}
			q := New(routeConfig(1), now, slog.New(&logRecorder{}))
			startQueue(t, q)
			openRoute(t, q, routeA)
			time.Sleep(testPause.First - time.Second/2)
			synctest.Wait()
			armed.Store(true)
			rec := &recorder{}
			q.Enqueue(t.Context(), rec.routed(1, "held", onA, nil))
			time.Sleep(time.Minute)
			synctest.Wait()
			if got := rec.got(); !slices.Equal(got, []string{"held"}) {
				t.Errorf("ending after reading %d: ran %v, want the held item", reading, got)
			}
		})
	}
}
