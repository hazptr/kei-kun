package actionq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/logtest"
)

// Per-route pauses at Drain, in the full period's hold (G5b), under concurrency and in outages
// (ADR 0014 G3b).

// heldItem is a protected item for subject on key listing routes that fails the test if it
// runs and counts its Drop in dropped.
func heldItem(t *testing.T, key, subject snowflake.ID, routes []Route, dropped *atomic.Int32) Item {
	t.Helper()
	return Item{
		Key: key, Subject: subject, Name: "held", Routes: routes, Size: 100,
		Run:  func(context.Context) error { t.Errorf("held item %d ran", subject); return nil },
		Drop: func() int { dropped.Add(1); return 1 },
	}
}

// reportQueue is a queue of workers workers and maxItems slots pausing routes as p, reporting
// to r, on the bubble's clock.
func reportQueue(workers, maxItems int, p PauseConfig, timeout time.Duration, r *reports, log *slog.Logger) *Queue {
	cfg := routeConfig(workers)
	cfg.MaxItems, cfg.Pause, cfg.Timeout, cfg.Report = maxItems, p, timeout, r.report
	q := New(cfg, time.Now, log)
	r.mu.Lock()
	r.q = q
	r.mu.Unlock()
	return q
}

// TestRouteDrain: the items of an open route are dropped at once when Drain begins, with reason
// shutdown and into the shutdown period, also one behind a key's running item and one behind a
// key's waiting head, whose keys' later items listing none run in order; the others run; the
// error names the route.
func TestRouteDrain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		p := pauseFor(time.Hour)
		q := reportQueue(2, actionQueueSize, p, time.Minute, r, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		openRoute(t, q, routeA)
		rec := &recorder{}
		release := make(chan struct{})
		x := rec.item(5, "5x")
		run := x.Run
		x.Run = func(ctx context.Context) error { <-release; return run(ctx) }
		q.Enqueue(t.Context(), x)
		y := rec.item(7, "7x")
		runY := y.Run
		y.Run = func(ctx context.Context) error { <-release; return runY(ctx) }
		q.Enqueue(t.Context(), y) // both workers busy
		synctest.Wait()
		var dropped atomic.Int32
		q.Enqueue(t.Context(), heldItem(t, 5, 105, onA, &dropped)) // behind 5x, which runs
		q.Enqueue(t.Context(), rec.item(5, "5z"))
		q.Enqueue(t.Context(), rec.item(6, "6a")) // waits: no worker free
		q.Enqueue(t.Context(), heldItem(t, 6, 106, onA, &dropped))
		q.Enqueue(t.Context(), rec.item(6, "6c"))
		q.Enqueue(t.Context(), heldItem(t, 1, 1, onA, &dropped))
		q.Enqueue(t.Context(), heldItem(t, 2, 2, onAB, &dropped))
		q.Enqueue(t.Context(), rec.item(3, "3"))
		synctest.Wait()
		errc := make(chan error, 1)
		go func() { errc <- q.Drain(context.WithoutCancel(t.Context())) }()
		synctest.Wait()
		if got := dropped.Load(); got != 4 {
			t.Fatalf("%d dropped at Drain's start, want the 4 listing A", got)
		}
		if st := q.Stats(); st.Dropped != 4 || st.Reason != "shutdown" {
			t.Errorf("stats = %+v, want 4 dropped for shutdown", st)
		}
		close(release)
		err := <-errc
		if err == nil || err.Error() != "routes paused (a); 4 actions dropped" {
			t.Errorf("drain = %v", err)
		}
		got := rec.got()
		before := func(a, b string) bool { return slices.Index(got, a) < slices.Index(got, b) }
		if len(got) != 6 || !before("5x", "5z") || !before("6a", "6c") || !slices.Contains(got, "3") || !slices.Contains(got, "7x") {
			t.Errorf("ran %v, want 3, 7x, 5x before 5z and 6a before 6c", got)
		}
		rs := r.all()
		if len(rs) != 1 || !slices.Equal(sorted(rs[0].Shutdown.Subjects), []snowflake.ID{1, 2, 105, 106}) {
			t.Errorf("reports = %+v, want the 4 in the shutdown part", rs)
		}
	})
}

// TestRouteDrainProbing: a probing route's items probe and run as usual at Drain.
func TestRouteDrainProbing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(routeConfig(1), time.Now, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		openRoute(t, q, routeA)
		release := make(chan struct{})
		q.Enqueue(t.Context(), holdingItem(9, "", release)) // the one worker, busy past the pause
		synctest.Wait()
		rec := &recorder{}
		call := &fakeCall{}
		q.Enqueue(t.Context(), rec.routed(1, "probe", onA, call))
		q.Enqueue(t.Context(), rec.routed(2, "next", onA, nil))
		time.Sleep(testPause.First + time.Second)
		if got := stateOf(q, routeA); got != "probing" {
			t.Fatalf("route %s when Drain begins, want probing", got)
		}
		errc := make(chan error, 1)
		go func() { errc <- q.Drain(context.WithoutCancel(t.Context())) }()
		synctest.Wait()
		if st := q.Stats(); st.Dropped != 0 {
			t.Fatalf("Drain dropped %d of a probing route's items", st.Dropped)
		}
		close(release)
		if err := <-errc; err != nil {
			t.Errorf("drain = %v", err)
		}
		if got := rec.got(); !slices.Equal(got, []string{"probe", "next"}) {
			t.Errorf("ran %v, want both", got)
		}
	})
}

// TestRouteDrainOpens: a route opening during Drain drops its held items once a worker comes
// back for them, whether from closed or by a failed probe reopening it.
func TestRouteDrainOpens(t *testing.T) {
	t.Parallel()
	t.Run("from closed", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			q := New(routeConfig(1), time.Now, slog.New(slog.DiscardHandler))
			for i := range snowflake.ID(5) {
				q.Enqueue(t.Context(), callItem(i+1, "fails", onA, routeA, errServer))
			}
			var dropped atomic.Int32
			q.Enqueue(t.Context(), heldItem(t, 6, 6, onA, &dropped))
			q.Enqueue(t.Context(), heldItem(t, 7, 7, onA, &dropped))
			err := q.Drain(context.WithoutCancel(t.Context()))
			if err == nil || err.Error() != "routes paused (a); 2 actions dropped" || dropped.Load() != 2 {
				t.Errorf("drain = %v, %d dropped; want the 2 held by A", err, dropped.Load())
			}
		})
	})
	t.Run("failed probe", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			q := New(routeConfig(1), time.Now, slog.New(slog.DiscardHandler))
			startQueue(t, q)
			openRoute(t, q, routeA)
			q.Enqueue(t.Context(), callItem(1, "probe", onA, routeA, errServer))
			var dropped atomic.Int32
			q.Enqueue(t.Context(), heldItem(t, 2, 2, onA, &dropped))
			time.Sleep(testPause.First - time.Second)
			synctest.Wait()
			time.Sleep(time.Second)
			err := q.Drain(context.WithoutCancel(t.Context()))
			if err == nil || err.Error() != "routes paused (a); 1 actions dropped" || dropped.Load() != 1 {
				t.Errorf("drain = %v, %d dropped; want the one held after the probe failed", err, dropped.Load())
			}
		})
	})
}

// TestRouteDrainJoined: items dropped for an open route and for a global reset during Drain
// name both causes; Drain returns by its deadline with a probe hung.
func TestRouteDrainJoined(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		cfg := routeConfig(1)
		cfg.Global = g
		cfg.Pause = pauseFor(time.Hour)
		q := New(cfg, time.Now, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		openRoute(t, q, routeA)
		release := make(chan struct{})
		q.Enqueue(t.Context(), holdingItem(1, "", release))
		synctest.Wait()
		var dropped atomic.Int32
		q.Enqueue(t.Context(), heldItem(t, 2, 2, onA, &dropped))
		q.Enqueue(t.Context(), heldItem(t, 3, 3, nil, &dropped))
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		deadline, _ := ctx.Deadline()
		errc := make(chan error, 1)
		go func() { errc <- q.Drain(ctx) }()
		synctest.Wait()
		g.set(time.Minute)
		close(release)
		err := <-errc
		if err == nil || err.Error() != "global rate limit; routes paused (a); 2 actions dropped" ||
			!errors.Is(err, errGlobalLimit) || dropped.Load() != 2 {
			t.Errorf("drain = %v, %d dropped; want both causes and the 2", err, dropped.Load())
		}
		if time.Now().After(deadline) {
			t.Errorf("drain returned %v past its deadline", time.Since(deadline))
		}
	})
	t.Run("deadline", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			q := New(routeConfig(1), time.Now, slog.New(slog.DiscardHandler))
			startQueue(t, q)
			openRoute(t, q, routeA)
			q.Enqueue(t.Context(), Item{Key: 1, Name: "hung probe", Routes: onA, Run: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}})
			time.Sleep(testPause.First)
			synctest.Wait()
			ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
			defer cancel()
			deadline, _ := ctx.Deadline()
			_ = q.Drain(ctx)
			if time.Now().After(deadline) {
				t.Errorf("drain returned %v past its deadline", time.Since(deadline))
			}
		})
	})
}

// TestRouteHoldReport: the full period stays open while A is open and while its probe runs,
// past its quiet minute; a probing route with no probe running doesn't hold, so the period
// reports once the probe has ended.
func TestRouteHoldReport(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		p := pauseFor(5 * time.Minute)
		q := reportQueue(1, 1, p, time.Minute, r, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		start := time.Now()
		openRoute(t, q, routeA)
		q.Enqueue(t.Context(), Item{Key: 1, Subject: 1, Name: "probe", Routes: onA, Run: func(ctx context.Context) error {
			<-ctx.Done() // runs its whole minute, observing nothing
			return nil
		}})
		q.Enqueue(t.Context(), subjectItem(2, 1)) // dropped at queue full
		time.Sleep(4*time.Minute + 30*time.Second)
		q.Enqueue(t.Context(), subjectItem(3, 1)) // and another, so the quiet minute ends at 5:30
		synctest.Wait()
		if got := r.all(); len(got) != 0 {
			t.Fatalf("reported %+v while A was open", got)
		}
		time.Sleep(time.Until(start.Add(6*time.Minute - time.Second)))
		synctest.Wait()
		if got := r.all(); len(got) != 0 {
			t.Fatalf("reported %+v while A's probe ran", got)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		rs := r.all()
		if len(rs) != 1 || !slices.Equal(rs[0].Full.Subjects, []snowflake.ID{2, 3}) {
			t.Errorf("reports = %+v, want 2 and 3 once the probe ended", rs)
		}
		if got := stateOf(q, routeA); got != "probing" {
			t.Errorf("route %s, want probing with no probe running", got)
		}
	})
}

// TestRouteHoldReportClosed: a period held by an open route reports after a probe closes it,
// at most a Config.Timeout late.
func TestRouteHoldReportClosed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		p := pauseFor(5 * time.Minute)
		q := reportQueue(1, 1, p, time.Minute, r, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		openRoute(t, q, routeA)
		q.Enqueue(t.Context(), callItem(1, "probe", onA, routeA, nil))
		q.Enqueue(t.Context(), subjectItem(2, 1))
		time.Sleep(5*time.Minute - time.Second)
		synctest.Wait()
		if got := r.all(); len(got) != 0 {
			t.Fatalf("reported %+v while A was open", got)
		}
		time.Sleep(time.Minute + time.Second) // the probe closed A at 5:00
		synctest.Wait()
		rs := r.all()
		if len(rs) != 1 || !slices.Equal(rs[0].Full.Subjects, []snowflake.ID{2}) || stateOf(q, routeA) != "closed" {
			t.Fatalf("reports = %+v, route %s; want 2 reported after A closed", rs, stateOf(q, routeA))
		}
	})
}

// TestRouteHoldCapped: a route open for an hour lets the period report by 10 minutes after it
// opened, then every 10 minutes.
func TestRouteHoldCapped(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		p := pauseFor(time.Hour)
		q := reportQueue(1, 1, p, time.Minute, r, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		opened := time.Now()
		openRoute(t, q, routeA)
		q.Enqueue(t.Context(), callItem(1, "probe", onA, routeA, nil)) // closes A at its hour
		var times []time.Duration
		seen := 0
		for i := range snowflake.ID(110) { // a drop every 30 s for 55 minutes
			q.Enqueue(t.Context(), subjectItem(100+i, 1))
			time.Sleep(30 * time.Second)
			synctest.Wait()
			if rs := r.all(); len(rs) > seen {
				seen = len(rs)
				times = append(times, time.Since(opened))
			}
		}
		// The first by the tenth minute (not at the hour the route holds); then dropnote's spacing,
		// each period opening at its first drop, 30 s after the report.
		if len(times) < 5 || times[0] != 10*time.Minute {
			t.Fatalf("reports at %v, want the first at 10 minutes, then every 10", times)
		}
		for i := 1; i < len(times); i++ {
			if gap := times[i] - times[i-1]; gap < 10*time.Minute || gap > 11*time.Minute {
				t.Errorf("reports at %v: %v between two, want 10 to 11 minutes", times, gap)
			}
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
	})
}

// TestRouteHoldNoDeadlock: drops at the bound while a route opens, probes and reopens neither
// deadlock nor race: Hold reads the atomic while the period's Note runs under q.mu, with the
// period's timer firing and Health and Stats read concurrently (run with -race).
func TestRouteHoldNoDeadlock(t *testing.T) {
	t.Parallel()
	// A deadlock on a mutex isn't a durable block, so the bubble would hang until go test's
	// timeout: fail fast on the real clock instead.
	watchdog := time.AfterFunc(time.Minute, func() {
		panic("TestRouteHoldNoDeadlock: no progress in a minute, deadlocked") //nolint:forbidigo // the watchdog under test
	})
	defer watchdog.Stop()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		q := reportQueue(2, 4, testPause, time.Minute, r, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		call := &fakeCall{}
		call.set(errServer)
		end := time.Now().Add(15 * time.Minute)
		var wg sync.WaitGroup
		for g := range snowflake.ID(4) {
			wg.Go(func() {
				for i := snowflake.ID(0); time.Now().Before(end); i++ {
					it := subjectItem(g*100_000+i+1, 1)
					it.Routes = onA
					it.Run = func(ctx context.Context) error { call.do(ctx, routeA); return nil }
					q.Enqueue(t.Context(), it)
					time.Sleep(200 * time.Millisecond)
				}
			})
		}
		wg.Go(func() {
			for time.Now().Before(end) {
				healthtest.Queue(t, q)
				time.Sleep(time.Second)
			}
		})
		time.Sleep(7 * time.Minute)
		call.set(nil) // recovery midway: the route closes, then fills again
		time.Sleep(time.Minute)
		call.set(errServer)
		wg.Wait()
		call.set(nil)
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if len(r.all()) == 0 {
			t.Error("no report in 15 minutes of drops")
		}
	})
}

// TestRouteObserveRace: Observe from many goroutines inside items, with the workers taking and
// probing and Drain cutting them, races with nothing (run with -race).
func TestRouteObserveRace(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		cfg := routeConfig(4)
		cfg.Global = g
		cfg.MaxItems = 200
		q := New(cfg, time.Now, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		results := []error{nil, errServer, errServer, errServer, errTimeout, errRefused, errOther, context.Canceled}
		var mu sync.Mutex
		rnd := rand.New(rand.NewPCG(7, 11))
		pick := func() error {
			mu.Lock()
			defer mu.Unlock()
			return results[rnd.IntN(len(results))]
		}
		for i := range snowflake.ID(400) {
			routes := [][]Route{onA, onB, onAB, nil}[i%4]
			q.Enqueue(t.Context(), Item{Key: i % 16, Name: "racer", Routes: routes, Run: func(ctx context.Context) error {
				var wg sync.WaitGroup
				for _, route := range onAB {
					wg.Go(func() {
						for range 3 {
							Observe(ctx, route, pick())
							time.Sleep(10 * time.Millisecond)
						}
					})
				}
				wg.Wait()
				go func() { // after its item finished
					time.Sleep(time.Second)
					Observe(ctx, routeA, errServer)
				}()
				return nil
			}})
			if i%50 == 0 {
				g.set(time.Second)
				healthtest.Queue(t, q)
			}
			time.Sleep(100 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Second)
		defer cancel()
		_ = q.Drain(ctx)
		time.Sleep(2 * time.Second) // the late observers
		if st := q.Stats(); len(st.Routes) != 2 {
			t.Errorf("routes = %+v, want A and B", st.Routes)
		}
	})
}

// TestRoutePartialOutage: a call failing 30 % of the time at random (a fixed seed), 1000 calls
// on one route at one a second, pauses at most once in 200 calls and holds under 5 % of the time.
func TestRoutePartialOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &logtest.Log{}
		q := New(routeConfig(1), time.Now, slog.New(logs))
		startQueue(t, q)
		rnd := rand.New(rand.NewPCG(2026, 12)) // drawn by the one worker, in order
		var calls atomic.Int32
		start := time.Now()
		for i := range snowflake.ID(1000) {
			q.Enqueue(t.Context(), Item{Key: i, Name: "call", Routes: onA, Run: func(ctx context.Context) error {
				calls.Add(1)
				var err error
				if rnd.Float64() < 0.3 {
					err = errServer
				}
				Observe(ctx, routeA, err)
				return nil
			}})
			time.Sleep(time.Second)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		total := time.Since(start)
		opens := len(logs.Find("actions paused: transient failures"))
		var held time.Duration
		for _, l := range logs.Find("actions resumed") {
			d, err := time.ParseDuration(l.Attrs["paused_for"])
			if err != nil {
				t.Fatal(err)
			}
			held += d
		}
		if calls.Load() != 1000 || stateOf(q, routeA) != "closed" {
			t.Fatalf("%d calls, route %s; want 1000, closed", calls.Load(), stateOf(q, routeA))
		}
		if opens > 1000/200 || held*100 >= total*5 {
			t.Errorf("%d pauses, held %v of %v; want at most 5, under 5 %%", opens, held, total)
		}
		t.Logf("%d pauses, held %v of %v", opens, held, total)
	})
}

// TestRouteFullOutage: a call failing every time for an hour: at most 8 items fail at the
// onset, probes come at 5, 15, 35, 75 s and every 60 s after (± the probe's call), at most 63
// in the hour, the queue's other items are kept, and once the call works again they all run, in
// order per key, within 61 s.
func TestRouteFullOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const items, keys = 300, 4
		q := New(routeConfig(4), time.Now, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		call := &fakeCall{}
		call.set(errServer)
		var mu sync.Mutex
		ran := map[snowflake.ID][]int{}
		var last time.Time
		var dropped atomic.Int32
		start := time.Now()
		for i := range items {
			key := snowflake.ID(i % keys)
			q.Enqueue(t.Context(), Item{
				Key: key, Name: fmt.Sprint(i), Routes: onA,
				Run: func(ctx context.Context) error {
					time.Sleep(10 * time.Millisecond) // the call's time
					call.do(ctx, routeA)
					mu.Lock()
					defer mu.Unlock()
					ran[key] = append(ran[key], i)
					last = time.Now()
					return nil
				},
				Drop: func() int { dropped.Add(1); return 1 },
			})
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		var onset, probes []time.Duration
		for _, at := range call.calls() {
			if d := at.Sub(start); d < time.Second {
				onset = append(onset, d)
			} else {
				probes = append(probes, d)
			}
		}
		if len(onset) > 8 {
			t.Errorf("%d items failed at the onset, want at most 8", len(onset))
		}
		if len(probes) > 63 || len(probes) < 60 {
			t.Errorf("%d probes in the hour, want 60 to 63", len(probes))
		}
		wantGap := []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second}
		if len(probes) > 0 && (probes[0] < 5*time.Second || probes[0] > 5*time.Second+100*time.Millisecond) {
			t.Errorf("first probe at %v, want 5 s after the onset", probes[0])
		}
		for i := 1; i < len(probes); i++ {
			want := time.Minute
			if i <= len(wantGap) {
				want = wantGap[i-1]
			}
			if gap := probes[i] - probes[i-1]; gap < want || gap > want+100*time.Millisecond {
				t.Errorf("probe %d %v after the one before, want %v plus the call", i, gap, want)
			}
		}
		failed := len(onset) + len(probes)
		call.set(nil)
		recovered := time.Now()
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for key, got := range ran {
			n += len(got)
			if !slices.IsSorted(got) {
				t.Errorf("key %d ran %v, want in enqueue order", key, got)
			}
		}
		if n != items || dropped.Load() != 0 || q.Stats().Dropped != 0 {
			t.Errorf("%d ran (%d failed), %d dropped; want all %d run, none dropped", n, failed, dropped.Load(), items)
		}
		if d := last.Sub(recovered); d > 61*time.Second {
			t.Errorf("the backlog finished %v after the recovery, want within 61 s", d)
		}
		if got := stateOf(q, routeA); got != "closed" {
			t.Errorf("route %s, want closed", got)
		}
	})
}

// TestRouteHoldBusyWorkers: a route whose pause ends while every worker is busy keeps holding
// the full period while an item waits on it for the probe (G3c, a G3b race: the hold ended at
// the pause's end, and a timer firing then reported before any worker could take the probe).
// The period reports once the probe, taken when a worker frees, closes the route.
func TestRouteHoldBusyWorkers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		q := reportQueue(2, 1, pauseFor(2*time.Minute), 5*time.Minute, r, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		start := time.Now()
		openRoute(t, q, routeA)
		for key := range snowflake.ID(2) { // every worker busy until 2:30, past the pause's end
			q.Enqueue(t.Context(), Item{Key: 10 + key, Name: "busy", Run: func(context.Context) error {
				time.Sleep(150 * time.Second)
				return nil
			}})
			synctest.Wait() // taken: the one slot is free again
		}
		q.Enqueue(t.Context(), callItem(1, "probe", onA, routeA, nil)) // held; probes with a success
		q.Enqueue(t.Context(), subjectItem(2, 1))                      // dropped at queue full
		if st := q.Stats(); st.Dropped != 1 {
			t.Fatalf("dropped %d, want only the subject at queue full", st.Dropped)
		}
		time.Sleep(time.Until(start.Add(2*time.Minute + 29*time.Second)))
		synctest.Wait()
		if got := r.all(); len(got) != 0 {
			t.Fatalf("reported %+v while the probe waited for a worker", got)
		}
		if got := stateOf(q, routeA); got != "probing" {
			t.Fatalf("route %s at 2:29, want probing with its item held", got)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		rs := r.all()
		if len(rs) != 1 || !slices.Equal(rs[0].Full.Subjects, []snowflake.ID{2}) || stateOf(q, routeA) != "closed" {
			t.Errorf("reports = %+v, route %s; want 2 reported once the probe closed A", rs, stateOf(q, routeA))
		}
	})
}

// TestRouteHoldProbeTaken: when the probe takes the last item held on its route, the hold goes
// from the cap to the probe's start plus Config.Timeout without passing through none: the probe
// starts before the item stops counting as waiting, so a timer firing between the two stores
// can't report.
func TestRouteHoldProbeTaken(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		q := reportQueue(1, 10, pauseFor(time.Minute), time.Minute, r, slog.New(slog.DiscardHandler))
		var mu sync.Mutex
		var stored []int64
		q.holdStored = func(n int64) { // set before the workers start
			mu.Lock()
			defer mu.Unlock()
			stored = append(stored, n)
		}
		startQueue(t, q)
		openRoute(t, q, routeA)
		release := make(chan struct{})
		q.Enqueue(t.Context(), Item{Key: 1, Name: "probe", Routes: onA, Run: func(context.Context) error {
			<-release // the probe runs: its hold, then none once it ends
			return nil
		}})
		mu.Lock()
		stored = stored[:0]
		mu.Unlock()
		time.Sleep(time.Minute) // the pause ends: the worker takes the probe
		synctest.Wait()
		mu.Lock()
		got := slices.Clone(stored)
		mu.Unlock()
		if len(got) == 0 {
			t.Fatal("no hold stored when the probe was taken")
		}
		for i, n := range got {
			if n == 0 {
				t.Errorf("holds stored %v: none at %d while the probe was taken, want the cap then the probe's", got, i)
			}
		}
		close(release)
	})
}

// TestRouteFreedProbeHold: a probe that ends early without deciding stops holding the period at
// once, not at its start plus Config.Timeout.
func TestRouteFreedProbeHold(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		q := reportQueue(1, 1, pauseFor(5*time.Minute), time.Minute, r, slog.New(slog.DiscardHandler))
		startQueue(t, q)
		start := time.Now()
		openRoute(t, q, routeA)
		q.Enqueue(t.Context(), Item{Key: 1, Subject: 1, Name: "probe", Routes: onA, Run: func(context.Context) error {
			time.Sleep(10 * time.Second) // ends at 5:10, observing nothing
			return nil
		}})
		time.Sleep(4*time.Minute + 30*time.Second)
		q.Enqueue(t.Context(), subjectItem(2, 1)) // dropped: the quiet minute ends at 5:30
		time.Sleep(time.Until(start.Add(5*time.Minute + 30*time.Second)))
		synctest.Wait()
		if rs := r.all(); len(rs) != 1 {
			t.Errorf("reports at 5:30 = %+v, want the one, the freed probe holding nothing", rs)
		}
	})
}
