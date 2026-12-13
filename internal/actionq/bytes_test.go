package actionq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// The byte bound (ADR 0014 G9c), on synthetic sizes and a shrunk bound.

func noop(context.Context) error { return nil }

// attrs is a record's attributes as text.
func attrs(r slog.Record) map[string]string {
	out := map[string]string{}
	r.Attrs(func(a slog.Attr) bool {
		out[a.Key] = a.Value.String()
		return true
	})
	return out
}

// warnings is the attributes of each "actions dropped" warning, in order.
func (l *logRecorder) warnings() []map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]string
	for i := range l.records {
		if l.records[i].Message == "actions dropped" {
			out = append(out, attrs(l.records[i]))
		}
	}
	return out
}

// releasedTwice counts the released-twice errors.
func (l *logRecorder) releasedTwice() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for i := range l.records {
		if l.records[i].Message == "action queue bytes released twice" {
			n++
		}
	}
	return n
}

// queueBytes is the queue's byte counter.
func queueBytes(q *Queue) int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.bytes
}

// dropState is what the queue has counted of its drops.
type dropState struct {
	dropped, protected int64
	why, protWhy       string
}

func drops(q *Queue) dropState {
	q.mu.Lock()
	defer q.mu.Unlock()
	return dropState{q.dropped, q.droppedProt, q.dropWhy, q.protWhy}
}

// TestQueueBytesBound: protected actions fill the bytes; low actions and charges stop at half;
// at the bound the incoming action is dropped, never a queued one, with queue bytes full.
func TestQueueBytesBound(t *testing.T) {
	t.Parallel()
	logs := &logRecorder{}
	tc := &testClock{t: clock()}
	q := newActionQueue(tc.now, 1000, slog.New(logs)) // not started: nothing leaves the queue
	kept := func() int { t.Error("queued action dropped"); return 1 }
	for i := range 4 {
		q.Enqueue(t.Context(), Item{Key: snowflake.ID(i), Low: true, Size: 100, Run: noop, Drop: kept})
	}
	q.Enqueue(t.Context(), Item{Key: 9, Low: true, Size: 101, Run: noop}) // 501 > 500
	if d := drops(q); d.dropped != 1 || d.protected != 0 || d.why != "low-priority share full" {
		t.Errorf("after a low action past half the bytes: %+v", d)
	}
	if !q.Charge(t.Context(), 100, true) || q.Charge(t.Context(), 1, true) {
		t.Error("low charges: want the first up to half the bytes, then refused")
	}
	if d := drops(q); d.dropped != 2 || d.protected != 0 || d.why != "low-priority share full" {
		t.Errorf("after a refused low charge: %+v", d)
	}
	for i := range 4 {
		q.Enqueue(t.Context(), Item{Key: snowflake.ID(10 + i), Size: 100, Run: noop, Drop: kept})
	}
	if !q.Charge(t.Context(), 100, false) {
		t.Error("protected charge refused below the bound")
	}
	if got := queueBytes(q); got != 1000 {
		t.Errorf("bytes = %d, want the bound filled", got)
	}
	dropped := 0
	q.Enqueue(t.Context(), Item{Key: 20, Size: 1, Run: noop, Drop: func() int { dropped++; return 1 }})
	if q.Charge(t.Context(), 1, false) {
		t.Error("protected charge past the bound admitted")
	}
	if d := drops(q); dropped != 1 || d.dropped != 4 || d.protected != 2 || d.why != "queue bytes full" ||
		d.protWhy != "queue bytes full" {
		t.Errorf("at the bound: dropped %d, %+v", dropped, d)
	}
	q.Enqueue(t.Context(), Item{Key: 21, Run: noop, Drop: kept}) // size 0: a slot only
	state, detail, fields := q.Health(t.Context())
	want := []core.Field{
		{Name: "Queued actions", Value: "9"},
		{Name: "Queued size", Value: "1.0 KiB"},
		{Name: "Oldest queued action", Value: "0"},
		{Name: "Dropped actions", Value: "4"},
		{Name: "Dropped protected actions", Value: "2"},
		{Name: "Failed actions", Value: "0"},
	}
	if state != core.StateDegraded || detail != "dropping protected actions: queue bytes full" || fmt.Sprint(fields) != fmt.Sprint(want) {
		t.Errorf("health = %v %q %v, want Degraded, %v", state, detail, fields, want)
	}
	w := logs.warnings()
	if len(w) != 1 || w[0]["dropped"] != "1" || w[0]["protected"] != "0" || w[0]["reason"] != "low-priority share full" ||
		w[0]["protected_reason"] != "" {
		t.Errorf("warnings = %v, want the first drop's, low", w)
	}
	tc.advance(dropWarnEvery)
	q.Health(t.Context())
	if w = logs.warnings(); len(w) != 2 || w[1]["dropped"] != "3" || w[1]["protected"] != "2" ||
		w[1]["reason"] != "queue bytes full" || w[1]["protected_reason"] != "queue bytes full" {
		t.Errorf("warnings = %v, want the held-back drops with 2 protected", w)
	}
	if n := logs.releasedTwice(); n != 0 {
		t.Errorf("released twice logged %d times", n)
	}
}

// TestQueueLowShareSlots: a low action is refused once half the slots wait, with its own
// reason; protected actions use every slot, then meet queue full.
func TestQueueLowShareSlots(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
	for i := range actionQueueSize / 2 {
		q.Enqueue(t.Context(), Item{Key: snowflake.ID(i), Size: 1, Run: noop})
	}
	q.Enqueue(t.Context(), Item{Key: 1, Low: true, Size: 1, Run: noop})
	if d := drops(q); d.dropped != 1 || d.protected != 0 || d.why != "low-priority share full" {
		t.Errorf("low action at 500 waiting: %+v, want refused at the low share", d)
	}
	if q.Charge(t.Context(), 1, true) {
		t.Error("low charge admitted at 500 waiting")
	}
	for i := range actionQueueSize / 2 {
		q.Enqueue(t.Context(), Item{Key: snowflake.ID(i), Size: 1, Run: noop})
	}
	q.Enqueue(t.Context(), Item{Key: 1, Size: 1, Run: noop})
	if d := drops(q); d.dropped != 3 || d.protected != 1 || d.why != "queue full" || d.protWhy != "queue full" {
		t.Errorf("protected action at 1000 waiting: %+v, want queue full", d)
	}
	if !q.Charge(t.Context(), 1, false) {
		t.Error("protected charge refused for the count: a charge takes no slot")
	}
}

// TestQueueProtectedThenLow: a low drop after a protected one within the minute keeps the
// protected detail, and the next warning's protected_reason is the protected drop's, never the
// low share's.
func TestQueueProtectedThenLow(t *testing.T) {
	t.Parallel()
	logs := &logRecorder{}
	tc := &testClock{t: clock()}
	q := newActionQueue(tc.now, 1000, slog.New(logs))
	q.Enqueue(t.Context(), Item{Key: 1, Size: 900, Run: noop})
	q.Enqueue(t.Context(), Item{Key: 2, Size: 1, Low: true, Run: noop}) // low, warned at once
	tc.advance(10 * time.Second)
	q.Enqueue(t.Context(), Item{Key: 3, Size: 200, Run: noop}) // protected: queue bytes full, held back
	tc.advance(10 * time.Second)
	q.Enqueue(t.Context(), Item{Key: 4, Size: 1, Low: true, Run: noop}) // low again, held back
	if _, detail, _ := q.Health(t.Context()); detail != "dropping protected actions: queue bytes full" {
		t.Errorf("detail after the later low drop = %q, want the protected drop's", detail)
	}
	tc.advance(40 * time.Second) // a minute after the first warning
	if _, detail, _ := q.Health(t.Context()); detail != "dropping protected actions: queue bytes full" {
		t.Errorf("detail = %q, want the protected drop's", detail)
	}
	w := logs.warnings()
	if len(w) != 2 || w[0]["protected"] != "0" || w[0]["protected_reason"] != "" ||
		w[1]["dropped"] != "2" || w[1]["protected"] != "1" || w[1]["reason"] != "low-priority share full" ||
		w[1]["protected_reason"] != "queue bytes full" {
		t.Errorf("warnings = %v, want the low drop's, then the held-back pair with the protected drop's reason", w)
	}
	tc.advance(11 * time.Second) // the protected drop a minute ago, the last low drop not yet
	if _, detail, _ := q.Health(t.Context()); detail != "dropping actions: low-priority share full" {
		t.Errorf("detail = %q, want the low drop's", detail)
	}
	tc.advance(10 * time.Second)
	if state, detail, _ := q.Health(t.Context()); state != core.StateDegraded || detail != "action backlog: 1 queued, 0.9 KiB, oldest 1m21s" {
		t.Errorf("health after the drops = %v %q, want the backlog by age", state, detail)
	}
}

// TestQueueBytesBacklog: half the bound queued makes health Degraded with the size.
func TestQueueBytesBacklog(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, 4<<20, slog.New(&logRecorder{}))
	q.Enqueue(t.Context(), Item{Key: 1, Size: 2<<20 - 1, Run: noop})
	if state, _, fields := q.Health(t.Context()); state != core.StateOK || field(fields, "Queued size") != "2.0 MiB" {
		t.Errorf("health under half the bound = %v %v, want OK", state, fields)
	}
	q.Charge(t.Context(), 1, false)
	if state, detail, _ := q.Health(t.Context()); state != core.StateDegraded || detail != "action backlog: 1 queued, 2.0 MiB, oldest 0" {
		t.Errorf("health at half the bound = %v %q, want Degraded by size", state, detail)
	}
}

// TestQueueZeroValues: no byte bound is a programming error, as is a negative size; an action
// of size 0 costs a slot and no bytes.
func TestQueueZeroValues(t *testing.T) {
	t.Parallel()
	panics := func(name string, f func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s didn't panic", name)
			}
		}()
		f()
	}
	panics("max bytes 0", func() { newActionQueue(clock, 0, slog.New(&logRecorder{})) })
	q := newActionQueue(clock, 100, slog.New(&logRecorder{}))
	panics("negative size", func() { q.Enqueue(t.Context(), Item{Key: 1, Size: -1, Run: noop}) })
	panics("negative charge", func() { q.Charge(t.Context(), -1, false) })
	panics("negative release", func() { q.Release(-1) })
	q.Enqueue(t.Context(), Item{Key: 1, Run: noop})
	if _, _, fields := q.Health(t.Context()); field(fields, "Queued actions") != "1" || field(fields, "Queued size") != "0.0 KiB" {
		t.Errorf("fields = %v, want a slot and no bytes", fields)
	}
}

// TestQueueReleasedTwice: a release below zero clamps the counter at 0 and is logged once.
func TestQueueReleasedTwice(t *testing.T) {
	t.Parallel()
	logs := &logRecorder{}
	q := newActionQueue(clock, 100, slog.New(logs))
	q.Charge(t.Context(), 10, false)
	q.Release(10)
	q.Release(10)
	q.Release(1)
	if got := queueBytes(q); got != 0 {
		t.Errorf("bytes = %d, want 0", got)
	}
	if n := logs.releasedTwice(); n != 1 {
		t.Errorf("released twice logged %d times, want once", n)
	}
}

// TestQueueChargeAfterDrain: once closed, a charge is refused at shutdown.
func TestQueueChargeAfterDrain(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, 100, slog.New(&logRecorder{}))
	if err := q.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if q.Charge(t.Context(), 1, true) {
		t.Error("charge admitted after drain")
	}
	if d := drops(q); d.dropped != 1 || d.why != "shutdown" {
		t.Errorf("drops = %+v, want one at shutdown", d)
	}
}

// TestQueueShutdownBytesFull: drain with the bytes full and a hung run returns by its deadline,
// every waiting action dropped and counted, the counter back to 0.
func TestQueueShutdownBytesFull(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &logRecorder{}
		q := newActionQueue(clock, 10_000, slog.New(logs))
		endJob := startQueue(t, q)
		started := make(chan struct{})
		q.Enqueue(t.Context(), Item{Key: 1, Size: 100, Run: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}})
		waitFor(t, started, "the hung action")
		for i := range 200 { // behind the hung one: they wait until the cut
			q.Enqueue(t.Context(), Item{Key: 1, Size: 100, Low: i%2 == 0, Run: noop})
		}
		if got := queueBytes(q); got > 10_000 || got < 9_900 {
			t.Fatalf("bytes = %d, want the bound nearly full", got)
		}
		endJob()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		deadline, _ := ctx.Deadline()
		err := q.Drain(ctx)
		if late := time.Since(deadline); late > 0 {
			t.Errorf("drain returned %v after its deadline", late)
		}
		d := drops(q)
		if !errors.Is(err, context.DeadlineExceeded) || d.why != "shutdown" || d.dropped != 200 {
			t.Errorf("drain = %v, drops %+v; want 200 dropped at shutdown", err, d)
		}
		if got := queueBytes(q); got != 0 || logs.releasedTwice() != 0 {
			t.Errorf("bytes after drain = %d (released twice %d), want 0", got, logs.releasedTwice())
		}
	})
}

// accountedItem is one action of the accounting test: its size and the charges it holds.
type accountedItem struct {
	size    int64
	charges int64
	low     bool
	mode    int  // 0 succeeds, 1 fails, 2 panics, 3 hangs until its context ends
	done    bool // finished or dropped
}

// TestQueueByteAccounting: a seeded random sequence of enqueues (protected and low), charges,
// runs that succeed, fail and panic, refusals, the shutdown drop in runOne, and drain with and
// without a deadline (the cut and abandon). After every step the counter is the waiting and
// running actions' sizes plus their unreleased charges; it is 0 after drain, never negative,
// and no release is logged as a second one.
func TestQueueByteAccounting(t *testing.T) {
	t.Parallel()
	const seeds = 24
	seen := make(chan string, seeds*4100)
	t.Cleanup(func() { // after every seed's run
		close(seen)
		reasons := map[string]bool{}
		for r := range seen {
			reasons[r] = true
		}
		for _, r := range []string{"queue full", "queue bytes full", "low-priority share full", "shutdown"} {
			if !reasons[r] {
				t.Errorf("no drop at %q in any seed", r)
			}
		}
	})
	for seed := range uint64(seeds) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { accountingRun(t, seed, seen, 0) })
		})
	}
}

// TestQueueByteAccountingExpiry: the same invariant with Config.MaxAge set and the clock moving
// on between steps, so items expire at a take (the stale heads) and on a waiting worker's look
// (every stale item), as well as at Drain; an expired item's charges are given back by its Drop.
func TestQueueByteAccountingExpiry(t *testing.T) {
	t.Parallel()
	const seeds = 12
	seen := make(chan string, seeds*4100)
	var expired atomic.Int64
	t.Cleanup(func() {
		close(seen)
		if expired.Load() == 0 {
			t.Error("nothing expired in any seed")
		}
	})
	for seed := range uint64(seeds) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { expired.Add(accountingRun(t, seed, seen, time.Minute)) })
		})
	}
}

// accounting is one run of TestQueueByteAccounting: the queue and the model of what it holds.
type accounting struct {
	t      *testing.T
	r      *rand.Rand
	q      *Queue
	live   []*accountedItem // admitted and not known to be done
	last   atomic.Pointer[accountedItem]
	manual bool // runs happen on the test's goroutine, so the model is exact inside them
	seen   chan<- string
	clk    *testClock // the queue's clock, moved on only with Config.MaxAge
}

func (a *accounting) expected() int64 {
	var n int64
	for _, it := range a.live {
		if !it.done {
			n += it.size + it.charges
		}
	}
	return n
}

func (a *accounting) check(step string) {
	a.t.Helper()
	if got, want := queueBytes(a.q), a.expected(); got != want || got < 0 {
		a.t.Fatalf("after %s: bytes %d, want %d", step, got, want)
	}
	checkWaitingOn(a.t, a.q, step)
}

// checkWaitingOn checks the queue's waiting count per route (G3c, the routes' hold) against a
// recount of the waiting items' Routes.
func checkWaitingOn(t *testing.T, q *Queue, step string) {
	t.Helper()
	q.mu.Lock()
	defer q.mu.Unlock()
	recount := map[Route]int{}
	for _, kq := range q.keys {
		for i := range kq.items {
			for _, r := range kq.items[i].Routes {
				recount[r]++
			}
		}
	}
	if !maps.Equal(q.waitingOn, recount) {
		t.Fatalf("after %s: waiting per route %v, recount %v", step, q.waitingOn, recount)
	}
}

// accountedRoutes are the routes an accounting item lists, one picked per item.
//
//nolint:gochecknoglobals // test fixtures, never written
var accountedRoutes = [][]Route{nil, onA, onB, onAB}

// noteDrop records the reason of a drop since before.
func (a *accounting) noteDrop(before dropState) {
	if d := drops(a.q); d.dropped != before.dropped {
		a.seen <- d.why
	}
}

func (a *accounting) enqueue(member snowflake.ID, low bool, mode int) {
	size := a.r.Int64N(64)
	if a.r.IntN(4) == 0 {
		size = a.r.Int64N(4096)
	}
	it := &accountedItem{size: size, low: low, mode: mode}
	routes := accountedRoutes[a.r.IntN(len(accountedRoutes))]
	observes := mode == 1 && len(routes) > 0 && a.r.IntN(8) == 0 // a transient failure on its route
	before := drops(a.q)
	a.q.Enqueue(a.t.Context(), Item{
		Key: member, Low: low, Size: size, Routes: routes,
		Drop: func() int { // as a batch's drop: gives back what it was charged
			a.last.Store(it)
			a.q.Release(it.charges)
			it.charges, it.done = 0, true
			return 1
		},
		Run: func(ctx context.Context) error {
			a.last.Store(it)
			if a.manual {
				if got, want := queueBytes(a.q), a.expected(); got != want {
					a.t.Errorf("while running: bytes %d, want %d", got, want)
				}
			}
			defer func() { // as a batch's run: also when it panics
				a.q.Release(it.charges)
				it.charges = 0
			}()
			switch it.mode {
			case 1:
				if observes {
					Observe(ctx, routes[0], errServer)
				}
				return errors.New("refused")
			case 2:
				panic("bug") //nolint:forbidigo // the panic the queue must survive
			case 3:
				<-ctx.Done()
			}
			return nil
		},
	})
	a.noteDrop(before)
	if !it.done {
		a.live = append(a.live, it)
	}
	a.check("enqueue")
}

func (a *accounting) charge() {
	var waiting []*accountedItem
	for _, it := range a.live {
		if !it.done {
			waiting = append(waiting, it)
		}
	}
	if len(waiting) == 0 {
		return
	}
	it := waiting[a.r.IntN(len(waiting))]
	n := a.r.Int64N(512)
	before := drops(a.q)
	if a.q.Charge(a.t.Context(), n, it.low) {
		it.charges += n
	}
	a.noteDrop(before)
	a.check("charge")
}

// expire expires the stale items as a worker does: the ready keys' heads, or with all every
// key's (a waiting worker's look).
func (a *accounting) expire(ctx context.Context, all bool) {
	a.q.mu.Lock()
	stale := a.q.expireLocked(a.clk.now(), all)
	a.q.mu.Unlock()
	a.q.expire(ctx, stale) // each Drop marks its item done
	a.check("expire")
}

// runNext runs the next action on the test's goroutine as a worker would, after expiring the
// stale heads; with ctx ended, the worker's shutdown drop.
func (a *accounting) runNext(ctx context.Context) {
	a.expire(ctx, false)
	a.q.mu.Lock()
	next, ok := a.q.nextLocked()
	a.q.mu.Unlock()
	if !ok {
		return
	}
	a.last.Store(nil)
	before := drops(a.q)
	a.q.runOne(ctx, &next)
	a.q.finish(&next)
	a.noteDrop(before)
	if it := a.last.Load(); it != nil {
		it.done = true
	}
	a.check("run")
}

// accountingRun is one seed of the accounting tests, with items expiring at maxAge (0: never);
// it returns the units expired.
func accountingRun(t *testing.T, seed uint64, seen chan<- string, maxAge time.Duration) int64 {
	t.Helper()
	logs := &logRecorder{}
	maxBytes := int64(48 << 10) // the bytes bind
	if seed%3 == 0 {
		maxBytes = 1 << 20 // the count binds
	}
	a := &accounting{t: t, r: rand.New(rand.NewPCG(seed, 9)), manual: true, seen: seen, clk: &testClock{t: clock()}}
	a.q = newActionQueue(a.clk.now, maxBytes, slog.New(logs))
	a.q.cfg.MaxAge = maxAge // before anything runs; New copies the config
	// A route opens after 15 transient failures, about halfway, and stays open for the run, so
	// held items are dropped at the bound, expire, and are taken by Drain (an open route's, or
	// the cut's).
	a.q.cfg.Pause = PauseConfig{After: 15, Window: time.Hour, First: time.Hour, Max: time.Hour}
	member := func() snowflake.ID { return snowflake.ID(a.r.IntN(40) + 1) }
	for range 4000 {
		if maxAge > 0 {
			switch a.r.IntN(20) {
			case 0:
				a.clk.advance(time.Duration(a.r.Int64N(int64(maxAge))))
			case 1:
				a.expire(t.Context(), true)
			}
		}
		switch k := a.r.IntN(10); {
		case k < 4:
			a.enqueue(member(), false, a.r.IntN(3))
		case k < 7:
			a.enqueue(member(), true, a.r.IntN(3))
		case k < 8:
			a.charge()
		default:
			ctx := t.Context()
			if a.r.IntN(20) == 0 {
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			}
			a.runNext(ctx)
		}
	}
	// The end: drain without a deadline, or with one and a hung action at a member's head, so
	// the cut comes and abandon drops what waits behind it.
	a.manual = false
	if seed%2 == 1 {
		a.enqueue(1000, false, 3)
		for range 5 {
			a.enqueue(1000, seed%4 == 1, 0)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_ = a.q.Drain(ctx) // the cut's error is expected
	} else if err := a.q.Drain(t.Context()); err != nil && !strings.HasPrefix(err.Error(), "routes paused (") {
		t.Fatalf("drain = %v", err)
	}
	if got := queueBytes(a.q); got != 0 {
		t.Errorf("bytes after drain = %d, want 0", got)
	}
	checkWaitingOn(t, a.q, "drain")
	select {
	case <-a.q.Settled():
	default:
		t.Error("not settled after drain")
	}
	if n := logs.releasedTwice(); n != 0 {
		t.Errorf("released twice logged %d times", n)
	}
	a.seen <- drops(a.q).why
	return a.q.Stats().Expired
}
