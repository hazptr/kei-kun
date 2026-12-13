package actionq

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// fakeGlobal is restlimit.Limiter's pending reset on the bubble's clock.
type fakeGlobal struct {
	mu    sync.Mutex
	until time.Time
}

func (g *fakeGlobal) Until() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.until.After(time.Now()) {
		return time.Time{}
	}
	return g.until
}

// set records a reset d from now, or extends the pending one, as restlimit does.
func (g *fakeGlobal) set(d time.Duration) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if until := time.Now().Add(d); until.After(g.until) {
		g.until = until
	}
	return g.until
}

// newPausedQueue is a queue of workers workers paused by g, on the bubble's clock.
func newPausedQueue(workers int, g GlobalLimit, log *slog.Logger) *Queue {
	return New(Config{
		Workers: workers, MaxItems: actionQueueSize, Timeout: time.Minute, Bookkeeping: 5 * time.Second,
		BacklogDepth: 500, BacklogAge: backlogAge, MaxBytes: actionQueueBytes, Global: g,
	}, time.Now, log)
}

// recorder records which items ran, in order.
type recorder struct {
	mu  sync.Mutex
	ran []string
}

func (r *recorder) item(key snowflake.ID, name string) Item {
	return Item{Key: key, Name: name, Size: 100, Run: func(context.Context) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.ran = append(r.ran, name)
		return nil
	}}
}

func (r *recorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ran)
}

// TestQueuePause: while a reset is pending the workers take nothing, an item already running
// is not interrupted, a reset extended while paused holds them on, health is Degraded `paused`,
// and once it passes they resume in the queue's order.
func TestQueuePause(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		q := newPausedQueue(1, g, slog.New(&logRecorder{}))
		startQueue(t, q)
		if state, _, fields := q.Health(t.Context()); state != core.StateOK || field(fields, "Paused") != "no" {
			t.Errorf("health before = %v %v, want OK, not paused", state, fields)
		}
		r := &recorder{}
		hold := make(chan struct{})
		var interrupted atomic.Bool
		q.Enqueue(t.Context(), Item{Key: 9, Name: "running", Run: func(ctx context.Context) error {
			<-hold
			interrupted.Store(ctx.Err() != nil)
			return nil
		}})
		synctest.Wait()
		g.set(10 * time.Second)
		for _, it := range []Item{r.item(1, "1a"), r.item(2, "2"), r.item(3, "3"), r.item(1, "1b")} {
			q.Enqueue(t.Context(), it)
		}
		close(hold)
		synctest.Wait()
		if interrupted.Load() {
			t.Error("the running item was cancelled by the pause")
		}
		if got := r.got(); len(got) != 0 {
			t.Fatalf("ran %v while paused, want nothing", got)
		}
		time.Sleep(5 * time.Second)
		until := g.set(15 * time.Second) // a later 429 extends the reset
		time.Sleep(5 * time.Second)      // the first reset's end
		synctest.Wait()
		if got := r.got(); len(got) != 0 {
			t.Fatalf("ran %v at the first reset's end, want nothing until the extended one", got)
		}
		state, detail, fields := q.Health(t.Context())
		want := "paused: global rate limit until " + until.UTC().Format(time.RFC3339)
		if state != core.StateDegraded || detail != want || field(fields, "Paused") != "until "+until.UTC().Format(time.RFC3339) ||
			field(fields, "Queued actions") != "4" {
			t.Errorf("health paused = %v %q %v, want Degraded %q with 4 queued", state, detail, fields, want)
		}
		time.Sleep(time.Until(until))
		synctest.Wait()
		if got, want := r.got(), []string{"1a", "2", "3", "1b"}; !slices.Equal(got, want) {
			t.Errorf("ran %v, want %v: the queue's order", got, want)
		}
		if state, detail, fields := q.Health(t.Context()); state != core.StateOK || field(fields, "Paused") != "no" {
			t.Errorf("health after = %v %q %v, want OK, not paused", state, detail, fields)
		}
	})
}

// TestQueueNoGlobal: without Config.Global health has no Paused field.
func TestQueueNoGlobal(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
	if _, _, fields := q.Health(t.Context()); slices.ContainsFunc(fields, func(f core.Field) bool { return f.Name == "Paused" }) {
		t.Errorf("fields = %v, want no Paused", fields)
	}
}

// pausedItem is an item on key that releases its claim into released when dropped and fails
// the test if it runs.
func pausedItem(t *testing.T, key snowflake.ID, low bool, released *atomic.Int32) Item {
	t.Helper()
	return Item{
		Key: key, Size: 100, Low: low,
		Run:  func(context.Context) error { t.Error("an item ran against the reset"); return nil },
		Drop: func() int { released.Add(1); return 1 },
	}
}

// pausedBacklog enqueues n pausedItems on keys 1..n, low or not in turn.
func pausedBacklog(t *testing.T, q *Queue, n int, released *atomic.Int32) {
	t.Helper()
	for i := range n {
		q.Enqueue(t.Context(), pausedItem(t, snowflake.ID(i+1), i%2 == 1, released))
	}
}

// TestQueueDrainPaused: with a reset pending when Drain begins, the waiting items are dropped at
// once, by Drain itself while every worker is busy (claims released, bytes freed, counted as
// shutdown), the one behind a running item on its key included, while the running ones finish;
// Drain's error says why and how many.
func TestQueueDrainPaused(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		q := newPausedQueue(actionWorkers, g, slog.New(&logRecorder{}))
		endJob := startQueue(t, q)
		hold := make(chan struct{})
		var finished atomic.Int32
		for i := range actionWorkers {
			q.Enqueue(t.Context(), Item{Key: snowflake.ID(100 + i), Run: func(ctx context.Context) error {
				<-hold
				if ctx.Err() == nil {
					finished.Add(1)
				}
				return nil
			}})
		}
		synctest.Wait() // every worker runs one
		g.set(10 * time.Minute)
		var released atomic.Int32
		pausedBacklog(t, q, 5, &released)
		q.Enqueue(t.Context(), pausedItem(t, 100, false, &released)) // behind a running item
		endJob()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		errc := make(chan error, 1)
		go func() { errc <- q.Drain(ctx) }()
		synctest.Wait()
		if n := released.Load(); n != 6 {
			t.Errorf("released = %d at Drain's start, want the 6 waiting at once", n)
		}
		if st := q.Stats(); st.Dropped != 6 || st.Protected != 4 || st.Reason != "shutdown" || st.ProtectedReason != "shutdown" {
			t.Errorf("stats = %+v, want 6 dropped (4 protected) at shutdown", st)
		}
		close(hold)
		err := <-errc
		if !errors.Is(err, errGlobalLimit) || err.Error() != "global rate limit; 6 actions dropped" {
			t.Errorf("drain = %v, want the global rate limit and 6 dropped", err)
		}
		if n := finished.Load(); n != actionWorkers {
			t.Errorf("%d running items finished on their own context, want %d", n, actionWorkers)
		}
		if b := q.Stats().Bytes; b != 0 {
			t.Errorf("bytes = %d, want 0", b)
		}
		waitFor(t, q.Settled(), "idle queue")
	})
}

// TestQueueDrainPausedLater: a reset recorded after Drain began drops what still waits once a
// worker comes back for it.
func TestQueueDrainPausedLater(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		q := newPausedQueue(1, g, slog.New(&logRecorder{}))
		endJob := startQueue(t, q)
		hold := make(chan struct{})
		q.Enqueue(t.Context(), Item{Key: 100, Run: func(context.Context) error { <-hold; return nil }})
		var released atomic.Int32
		pausedBacklog(t, q, 3, &released)
		q.Enqueue(t.Context(), pausedItem(t, 100, false, &released)) // behind the running item
		endJob()
		errc := make(chan error, 1)
		go func() { errc <- q.Drain(context.WithoutCancel(t.Context())) }()
		synctest.Wait()
		g.set(time.Minute)
		close(hold)
		if err := <-errc; !errors.Is(err, errGlobalLimit) {
			t.Errorf("drain = %v, want the global rate limit", err)
		}
		if n := released.Load(); n != 4 {
			t.Errorf("released = %d, want 4", n)
		}
	})
}

// TestQueueHealthOrder: a pending reset's `paused` comes before a recent protected drop's text.
func TestQueueHealthOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		q := New(Config{
			Workers: 1, MaxItems: 0, Timeout: time.Minute, BacklogDepth: 500, BacklogAge: backlogAge,
			MaxBytes: actionQueueBytes, Global: g,
		}, time.Now, slog.New(&logRecorder{}))
		q.Enqueue(t.Context(), Item{Key: 1}) // dropped: queue full, protected
		if _, detail, _ := q.Health(t.Context()); detail != "dropping protected actions: queue full" {
			t.Fatalf("detail = %q, want the protected drop", detail)
		}
		until := g.set(time.Minute)
		state, detail, fields := q.Health(t.Context())
		if want := "paused: global rate limit until " + until.UTC().Format(time.RFC3339); state != core.StateDegraded ||
			detail != want || field(fields, "Dropped protected actions") != "1" {
			t.Errorf("health = %v %q %v, want %q with the drop counted", state, detail, fields, want)
		}
	})
}

// TestQueueDrainResetPassed: with the reset passed by the time Drain begins, the queue runs.
func TestQueueDrainResetPassed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		q := newPausedQueue(actionWorkers, g, slog.New(&logRecorder{})) // not started: Drain runs it
		g.set(5 * time.Second)
		r := &recorder{}
		for i := range 5 {
			q.Enqueue(t.Context(), r.item(snowflake.ID(i+1), "x"))
		}
		time.Sleep(5 * time.Second)
		if err := q.Drain(t.Context()); err != nil {
			t.Errorf("drain = %v, want nil", err)
		}
		if n := len(r.got()); n != 5 {
			t.Errorf("ran %d, want 5", n)
		}
		if st := q.Stats(); st.Dropped != 0 {
			t.Errorf("dropped = %d, want 0", st.Dropped)
		}
	})
}
