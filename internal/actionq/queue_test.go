package actionq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// The tests run the queue with anti-spam's sizes and budgets (internal/antispam/queue.go).
const (
	actionWorkers    = 4
	maxBanActions    = actionWorkers - 1
	actionQueueSize  = 1000
	actionQueueBytes = 512 << 20
	backlogAge       = 2 * time.Minute
)

// newActionQueue returns a queue with anti-spam's config, bounded at maxBytes.
func newActionQueue(now func() time.Time, maxBytes int64, log *slog.Logger) *Queue {
	return New(Config{
		Workers: actionWorkers, MaxItems: actionQueueSize, Caps: map[Class]int{"ban": maxBanActions},
		Timeout: time.Minute, Bookkeeping: 5 * time.Second, BacklogDepth: 500, BacklogAge: backlogAge,
		MaxBytes: maxBytes,
	}, now, log)
}

// clock is the queue's clock in tests.
func clock() time.Time { return time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC) }

// testClock is the queue's clock: clock() until a test moves it on.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// logRecorder is a slog handler that keeps every record.
type logRecorder struct {
	mu      sync.Mutex
	records []slog.Record
}

func (l *logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (l *logRecorder) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, r)
	return nil
}

func (l *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logRecorder) WithGroup(string) slog.Handler      { return l }

// count counts the records at level.
func (l *logRecorder) count(level slog.Level) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for i := range l.records {
		if l.records[i].Level == level {
			n++
		}
	}
	return n
}

// errorRecords is the attributes of each error-level record, in order.
func (l *logRecorder) errorRecords() []map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]string
	for i := range l.records {
		if l.records[i].Level >= slog.LevelError {
			out = append(out, attrs(l.records[i]))
		}
	}
	return out
}

// startQueue runs q's job as the host would. endJob ends the job's context (the start of
// shutdown) and waits for it to return; cleanup drains the queue.
func startQueue(tb testing.TB, q *Queue) (endJob func()) {
	tb.Helper()
	ctx, cancel := context.WithCancel(context.WithoutCancel(tb.Context()))
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := q.Job().Run(ctx); err != nil {
			tb.Errorf("run = %v", err)
		}
	})
	endJob = sync.OnceFunc(func() {
		cancel()
		wg.Wait()
	})
	tb.Cleanup(func() {
		endJob()
		if err := q.Drain(context.WithoutCancel(tb.Context())); err != nil {
			tb.Errorf("drain = %v", err)
		}
	})
	return endJob
}

// waitFor receives from ch or fails the test after a generous bound.
func waitFor(tb testing.TB, ch <-chan struct{}, what string) {
	tb.Helper()
	select {
	case <-ch:
	case <-time.After(30 * time.Second):
		tb.Fatalf("timed out waiting for %s", what)
	}
}

// field is the value of the health field named name, "" if absent.
func field(fields []core.Field, name string) string {
	for _, f := range fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// TestJob: the queue's job is named "actions".
func TestJob(t *testing.T) {
	t.Parallel()
	if name := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{})).Job().Name; name != "actions" {
		t.Errorf("job = %q, want actions", name)
	}
}

// TestQueueMemberOrder: one member's actions run one at a time in enqueue order, whichever
// rule queued them; another member's run meanwhile.
func TestQueueMemberOrder(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
	startQueue(t, q)
	var (
		mu    sync.Mutex
		order []string
	)
	note := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, s)
	}
	started, release := make(chan struct{}), make(chan struct{})
	bDone := make(chan struct{})
	q.Enqueue(t.Context(), Item{Key: 1, Name: "honeypot", Run: func(context.Context) error {
		note("a1 start")
		close(started)
		<-release
		note("a1 end")
		return nil
	}})
	q.Enqueue(t.Context(), Item{Key: 1, Name: "duplicates", Run: func(context.Context) error {
		note("a2")
		return nil
	}})
	waitFor(t, started, "a1")
	q.Enqueue(t.Context(), Item{Key: 2, Name: "duplicates", Run: func(context.Context) error {
		note("b1")
		close(bDone)
		return nil
	}})
	waitFor(t, bDone, "b1 while a1 runs")
	close(release)
	waitFor(t, q.Settled(), "idle queue")

	want := []string{"a1 start", "b1", "a1 end", "a2"}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(order, want) {
		t.Errorf("order = %v, want %v", order, want)
	}
}

// TestQueueBanCap: with bans of many members stuck on the ban bucket, at most workers-1 of
// them run, so another member's timeout still runs.
func TestQueueBanCap(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
	startQueue(t, q)
	var running atomic.Int32
	started := make(chan struct{}, 16)
	release := make(chan struct{})
	const raiders = 8
	for i := range raiders {
		q.Enqueue(t.Context(), Item{Key: snowflake.ID(100 + i), Class: "ban", Run: func(context.Context) error {
			running.Add(1)
			started <- struct{}{}
			<-release
			running.Add(-1)
			return nil
		}})
	}
	for range maxBanActions {
		waitFor(t, started, "a ban")
	}
	done := make(chan struct{})
	q.Enqueue(t.Context(), Item{Key: 1, Run: func(context.Context) error {
		close(done)
		return nil
	}})
	waitFor(t, done, "the timeout while bans wait")
	if n := running.Load(); n != maxBanActions {
		t.Errorf("bans running = %d, want %d", n, maxBanActions)
	}
	close(release)
	waitFor(t, q.Settled(), "idle queue")
}

// TestQueueOverflow: a full queue drops the newest action, releases its claim and counts what
// it gave up, warning once; health is Degraded for a minute after a drop, then while the
// backlog is deep or old.
func TestQueueOverflow(t *testing.T) {
	t.Parallel()
	logs := &logRecorder{}
	tc := &testClock{t: clock()}
	q := newActionQueue(tc.now, actionQueueBytes, slog.New(logs)) // no workers: nothing leaves the queue
	noop := func(context.Context) error { return nil }
	for i := range actionQueueSize {
		q.Enqueue(t.Context(), Item{Key: snowflake.ID(i % 7), Run: noop, Drop: func() int {
			t.Error("accepted action dropped")
			return 1
		}})
	}
	released := 0
	for range 3 {
		q.Enqueue(t.Context(), Item{Key: 1, Run: noop, Drop: func() int { released++; return 1 }})
	}
	q.Enqueue(t.Context(), Item{Key: 2, Name: "deletes", Run: noop, Drop: func() int { return 5 }})

	if released != 3 {
		t.Errorf("released = %d, want the 3 dropped actions' claims", released)
	}
	state, detail, fields := q.Health(t.Context())
	wantFields := []core.Field{
		{Name: "Queued actions", Value: fmt.Sprint(actionQueueSize)},
		{Name: "Queued size", Value: "0.0 KiB"},
		{Name: "Oldest queued action", Value: "0"},
		{Name: "Dropped actions", Value: "8"},
		{Name: "Dropped protected actions", Value: "8"},
		{Name: "Failed actions", Value: "0"},
	}
	if state != core.StateDegraded || detail != "dropping protected actions: queue full" || !slices.Equal(fields, wantFields) {
		t.Errorf("health = %v %q %v; want Degraded, queue full, %v", state, detail, fields, wantFields)
	}
	if n := logs.count(slog.LevelWarn); n != 1 {
		t.Errorf("warnings = %d, want 1 for the drops", n)
	}

	tc.advance(3 * time.Minute)
	if state, detail, _ := q.Health(t.Context()); state != core.StateDegraded || detail != "action backlog: 1000 queued, 0.0 KiB, oldest 3m" {
		t.Errorf("health 3m on = %v %q, want Degraded by the backlog", state, detail)
	}
}

// TestQueueBacklogAge: one action queued for two minutes makes health Degraded.
func TestQueueBacklogAge(t *testing.T) {
	t.Parallel()
	tc := &testClock{t: clock()}
	q := newActionQueue(tc.now, actionQueueBytes, slog.New(&logRecorder{}))
	q.Enqueue(t.Context(), Item{Key: 1, Run: func(context.Context) error { return nil }})
	if state, _, _ := q.Health(t.Context()); state != core.StateOK {
		t.Errorf("state = %v, want ok", state)
	}
	tc.advance(backlogAge)
	state, detail, fields := q.Health(t.Context())
	if state != core.StateDegraded || detail != "action backlog: 1 queued, 0.0 KiB, oldest 2m" || field(fields, "Oldest queued action") != "2m" {
		t.Errorf("health = %v %q %v, want Degraded by age", state, detail, fields)
	}
}

// TestQueueFailures: an action's error or panic is logged once at error and counted; the
// worker goes on with the next action.
func TestQueueFailures(t *testing.T) {
	t.Parallel()
	logs := &logRecorder{}
	q := newActionQueue(clock, actionQueueBytes, slog.New(logs))
	startQueue(t, q)
	ran := make(chan struct{})
	q.Enqueue(t.Context(), Item{Key: 1, Run: func(context.Context) error { return errors.New("403") }})
	q.Enqueue(t.Context(), Item{Key: 1, Run: func(context.Context) error {
		panic("bug") //nolint:forbidigo // the panic the worker must survive
	}})
	q.Enqueue(t.Context(), Item{Key: 1, Run: func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("action without a deadline")
		}
		close(ran)
		return nil
	}})
	waitFor(t, ran, "the action after the failures")
	waitFor(t, q.Settled(), "idle queue")
	if errs := logs.errorRecords(); len(errs) != 2 || errs[0]["key"] != "1" || errs[1]["key"] != "1" ||
		errs[0]["user"] != "" || errs[1]["user"] != "" {
		t.Errorf("errors logged = %v, want 2 naming key 1", errs)
	}
	if _, _, fields := q.Health(t.Context()); field(fields, "Failed actions") != "2" {
		t.Errorf("failed = %s, want 2", field(fields, "Failed actions"))
	}
}

// TestQueueShutdownDrains: the workers outlive the job, so actions the shards queue while the
// host drains still run; drain runs what is left and then refuses more.
func TestQueueShutdownDrains(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
	endJob := startQueue(t, q)
	var (
		mu  sync.Mutex
		ran int
	)
	count := func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		ran++
		return nil
	}
	hold := make(chan struct{})
	q.Enqueue(t.Context(), Item{Key: 1, Run: func(context.Context) error { <-hold; return nil }})
	for i := range 5 {
		q.Enqueue(t.Context(), Item{Key: snowflake.ID(i + 1), Run: count})
	}
	endJob()
	q.Enqueue(t.Context(), Item{Key: 1, Run: count}) // a chain step while the host drains
	close(hold)
	if err := q.Drain(t.Context()); err != nil {
		t.Fatalf("drain = %v", err)
	}
	released := false
	q.Enqueue(t.Context(), Item{Key: 2, Run: count, Drop: func() int { released = true; return 1 }})
	mu.Lock()
	defer mu.Unlock()
	if ran != 6 {
		t.Errorf("ran = %d, want all 6", ran)
	}
	if !released {
		t.Error("action queued after drain kept its claim")
	}
}

// TestQueueDrainWithoutJob: with the job never started, drain runs the queue on its context.
func TestQueueDrainWithoutJob(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
	var ran atomic.Int32
	for i := range 10 {
		q.Enqueue(t.Context(), Item{Key: snowflake.ID(i + 1), Run: func(context.Context) error {
			ran.Add(1)
			return nil
		}})
	}
	if err := q.Drain(t.Context()); err != nil {
		t.Fatalf("drain = %v", err)
	}
	if n := ran.Load(); n != 10 {
		t.Errorf("ran = %d, want 10", n)
	}
}

// TestQueueShutdownAbandons: when drain's context ends first, the running action is cancelled,
// what is still queued is dropped with its claim released, and drain says how many.
func TestQueueShutdownAbandons(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
	endJob := startQueue(t, q)
	started := make(chan struct{})
	var cancelled error
	q.Enqueue(t.Context(), Item{Key: 1, Run: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		cancelled = ctx.Err()
		return nil
	}})
	released := 0
	for range 3 {
		q.Enqueue(t.Context(), Item{Key: 1, Run: func(context.Context) error {
			t.Error("abandoned action ran")
			return nil
		}, Drop: func() int { released++; return 1 }})
	}
	waitFor(t, started, "the first action")
	endJob()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	err := q.Drain(ctx)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || err.Error() != "context deadline exceeded; 3 actions dropped" {
		t.Errorf("drain = %v, want the deadline and 3 dropped", err)
	}
	if !errors.Is(cancelled, context.Canceled) {
		t.Errorf("running action's context = %v, want cancelled", cancelled)
	}
	if released != 3 {
		t.Errorf("released = %d, want the 3 abandoned actions' claims", released)
	}
	if _, detail, fields := q.Health(t.Context()); field(fields, "Dropped protected actions") != "3" ||
		detail != "dropping protected actions: shutdown" {
		t.Errorf("health = %q %v, want 3 dropped at shutdown", detail, fields)
	}
	waitFor(t, q.Settled(), "idle queue")
}

// TestQueueDrainBudget: drain cancels a running action early enough for its bookkeeping, and
// cuts bookkeeping that hangs at the deadline, so drain returns by it. It runs on synctest's
// clock, so the budget's split is exact rather than at the scheduler's mercy.
func TestQueueDrainBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
		endJob := startQueue(t, q)
		started := make(chan struct{})
		var cancelledAt time.Time
		var bookkeepingErr error
		q.Enqueue(t.Context(), Item{Key: 1, Run: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			cancelledAt = time.Now()
			bctx, cancel := q.Bookkeeping(ctx)
			defer cancel()
			<-bctx.Done() // a database write that never answers
			bookkeepingErr = bctx.Err()
			return nil
		}})
		waitFor(t, started, "the action")
		endJob()
		const budget = 400 * time.Millisecond
		ctx, cancel := context.WithTimeout(t.Context(), budget)
		defer cancel()
		deadline, _ := ctx.Deadline()
		if err := q.Drain(ctx); err != nil {
			t.Errorf("drain = %v, want nil: nothing was left queued", err)
		}
		if late := time.Since(deadline); late > 0 {
			t.Errorf("drain returned %v after its deadline", late)
		}
		if left := deadline.Sub(cancelledAt); left != budget/2 {
			t.Errorf("action cancelled %v before the deadline, want half the budget (%v) for bookkeeping", left, budget/2)
		}
		if !errors.Is(bookkeepingErr, context.DeadlineExceeded) {
			t.Errorf("bookkeeping context = %v, want cut at drain's deadline", bookkeepingErr)
		}
	})
}

// TestQueueRoundRobin: the workers take members in turn, one action each, however many one
// member has queued; a member with nothing left is forgotten.
func TestQueueRoundRobin(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{})) // not started: the test takes the actions
	for i, m := range []snowflake.ID{1, 1, 1, 2, 3} {
		q.Enqueue(t.Context(), Item{Key: m, Name: fmt.Sprintf("%d-%d", m, i), Run: func(context.Context) error { return nil }})
	}
	next := func() Item {
		t.Helper()
		q.mu.Lock()
		defer q.mu.Unlock()
		a, ok := q.nextLocked()
		if !ok {
			t.Fatal("nothing to run")
		}
		return a
	}
	got := make([]string, 0, 5)
	a := next()
	got = append(got, a.Name)
	q.finish(&a)
	for range 4 {
		a := next()
		got = append(got, a.Name)
		q.finish(&a)
	}
	if want := []string{"1-0", "2-3", "3-4", "1-1", "1-2"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.keys) != 0 || len(q.ready) != 0 || q.pending != 0 {
		t.Errorf("after all ran: keys %v, ready %v, pending %d; want none", q.keys, q.ready, q.pending)
	}
}

// TestNewValidates: New refuses a config without workers, a timeout or a byte bound, or with a
// cap that leaves no worker for other classes, and keeps its own copy of the caps.
func TestNewValidates(t *testing.T) {
	t.Parallel()
	valid := func() Config {
		return Config{Workers: 4, Caps: map[Class]int{"ban": 3}, Timeout: time.Minute, MaxBytes: 1}
	}
	tests := []struct {
		name string
		edit func(*Config)
	}{
		{"no workers", func(c *Config) { c.Workers = 0 }},
		{"no timeout", func(c *Config) { c.Timeout = 0 }},
		{"no byte bound", func(c *Config) { c.MaxBytes = 0 }},
		{"cap at the workers", func(c *Config) { c.Caps["ban"] = 4 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := valid()
			tt.edit(&cfg)
			defer func() {
				if recover() == nil {
					t.Error("New didn't panic")
				}
			}()
			New(cfg, clock, slog.New(&logRecorder{}))
		})
	}

	cfg := valid()
	q := New(cfg, clock, slog.New(&logRecorder{}))
	cfg.Caps["ban"] = 100 // the caller's map changing later leaves the queue's cap alone
	q.mu.Lock()
	got := q.cfg.Caps["ban"]
	q.mu.Unlock()
	if got != 3 {
		t.Errorf("cap = %d after the caller's map changed, want 3", got)
	}
}

// TestDropOfNothing: an item refused whose Drop gives up no units (the honeypot notice's) leaves
// the drop count, reason and health alone, and doesn't hide a real drop's reason.
func TestDropOfNothing(t *testing.T) {
	t.Parallel()
	logs := &logRecorder{}
	tc := &testClock{t: clock()}
	q := newActionQueue(tc.now, actionQueueBytes, slog.New(logs)) // no workers: nothing leaves the queue
	noop := func(context.Context) error { return nil }
	for i := range actionQueueSize / 2 {
		q.Enqueue(t.Context(), Item{Key: snowflake.ID(i + 1), Low: true, Run: noop})
	}
	nothing := Item{Key: 1, Low: true, Run: noop, Drop: func() int { return 0 }}
	q.Enqueue(t.Context(), nothing)
	// The backlog alone may make it Degraded; never a drop.
	if _, detail, _ := q.Health(t.Context()); strings.HasPrefix(detail, "dropping") || q.Stats().Reason != "" {
		t.Errorf("after a refusal of nothing: %q, reason %q; want no drop", detail, q.Stats().Reason)
	}
	q.Enqueue(t.Context(), Item{Key: 2, Low: true, Run: noop, Drop: func() int { return 1 }})
	tc.advance(time.Second)
	q.Enqueue(t.Context(), nothing)
	if st := q.Stats(); st.Dropped != 1 || st.Reason != "low-priority share full" {
		t.Errorf("stats %+v, want the real drop and its reason", st)
	}
	if n := logs.count(slog.LevelWarn); n != 1 {
		t.Errorf("warnings = %d, want 1 for the real drop", n)
	}
}
