// Package actionq runs a module's slow side effects (Discord calls and their bookkeeping) on its
// own workers, so an event handler or chain step only decides and enqueues (ADR 0014 §4). Items
// with the same key run in enqueue order, one at a time; the workers take keys round-robin, with
// a cap on running items per class. The queue is bounded by count and by estimated bytes, with a
// share of each kept from low-priority items, and drops the incoming item at a bound. While a
// global rate-limit reset is pending the workers take nothing (ADR 0014 §4, the global pause).
package actionq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strconv"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
)

const (
	// Low-priority items are admitted only while the queue holds fewer than lowShareDiv-th of its
	// slots and their bytes stay within that share of the bound; the others may use all of both.
	lowShareDiv = 2
	// dropWarnEvery spaces the warnings about dropped items; health stays Degraded as long.
	dropWarnEvery = time.Minute
)

// Config is a queue's sizes and budgets.
type Config struct {
	Workers  int           // items that run at once
	MaxItems int           // waiting items over all keys; past it an item is dropped
	Caps     map[Class]int // running items per class, each below Workers so one worker serves the rest
	Timeout  time.Duration // each item, from when a worker takes it (time spent queued costs none)
	// Bookkeeping bounds Bookkeeping's contexts, and is what Drain leaves running items for theirs.
	Bookkeeping  time.Duration
	BacklogDepth int           // health is Degraded at this many waiting
	BacklogAge   time.Duration // or the oldest waiting this long
	MaxBytes     int64         // estimated bytes of the waiting and running items, above 0
	// Global pauses the workers while its reset is pending; nil never pauses. Drain beginning
	// while one is pending drops the waiting items rather than run them against it. The workers
	// wait for the reset on a timer set from the queue's clock, so that clock and the limiter's
	// must agree (main gives both time.Now).
	Global GlobalLimit
}

// GlobalLimit is the consumer side of restlimit.Limiter: the process-wide reset Discord or
// Cloudflare set.
type GlobalLimit interface {
	// Until is the pending reset, or the zero time once it has passed.
	Until() time.Time
}

// invalid returns what is wrong with c, "" if nothing.
func (c *Config) invalid() string {
	switch {
	case c.Workers <= 0:
		return fmt.Sprintf("%d workers, want above 0", c.Workers)
	case c.Timeout <= 0:
		return fmt.Sprintf("timeout %v, want above 0", c.Timeout)
	case c.MaxBytes <= 0:
		return fmt.Sprintf("max bytes %d, want above 0", c.MaxBytes)
	}
	for class, limit := range c.Caps {
		if limit >= c.Workers {
			return fmt.Sprintf("cap %d on %q, want below the %d workers", limit, class, c.Workers)
		}
	}
	return ""
}

// Class groups items for Config.Caps; "" is uncapped.
type Class string

// Item is one unit of a module's slow work.
type Item struct {
	Key   snowflake.ID // one key's items run in enqueue order, one at a time
	Name  string       // for logs: "honeypot", "duplicates", "deletes"
	Class Class
	Run   func(ctx context.Context) error
	// Drop undoes what the item holds when it never runs (dropped or abandoned): a claim, a batch.
	// It returns how many units that gives up; nil counts one. Called without the queue's lock;
	// must not block. A run settles or releases what it holds itself.
	Drop func() int
	// Size is the module's estimate of the bytes the item holds, charged at Enqueue and released
	// when it finishes or is dropped while waiting; 0 costs only a slot.
	Size int64
	// Low marks a low-priority item: admitted only within the low share of slots and bytes.
	Low bool

	queuedAt time.Time
}

// given drops it and returns how many it gave up.
func (it *Item) given() int {
	if it.Drop == nil {
		return 1
	}
	return it.Drop()
}

// keyQueue is one key's items in order.
type keyQueue struct {
	items   []Item
	running bool // one of them runs now
	ready   bool // listed in Queue.ready
}

// Queue runs items on its own workers. It is safe for concurrent use.
type Queue struct {
	cfg Config
	log *slog.Logger
	now func() time.Time

	workers sync.WaitGroup // the workers, from start until close

	mu      sync.Mutex
	keys    map[snowflake.ID]*keyQueue
	ready   []snowflake.ID // keys with an item to run and none running, oldest first
	queued  int            // items waiting
	pending int            // items waiting or running
	idle    chan struct{}  // closed while pending is 0
	changed chan struct{}  // closed and replaced on every change a waiting worker needs
	running map[Class]int  // items running per capped class
	started bool           // the workers run
	hard    time.Time      // close's deadline, which bookkeeping never runs past; zero if none
	stop    func()         // cancels the workers' context
	closed  bool           // close ran: enqueue drops, workers stop once nothing is queued
	bytes   int64          // estimated bytes of the waiting and running items and their charges

	shutdownLeft int   // items Drain dropped from the queue rather than run (Drain's error)
	pauseLeft    bool  // of them, some because a global reset was pending
	dropped      int64 // units given up: a full queue (count, bytes, low share), or shutdown
	droppedProt  int64 // of them, those of protected items (not low)
	failed       int64 // items that ran and returned an error or panicked
	unwarned     int64
	unwarnedProt int64
	dropWhy      string // the last drop's reason
	protWhy      string // the last protected drop's reason
	lastDrop     time.Time
	lastProtDrop time.Time
	warnedAt     time.Time
	overReleased bool // a release took bytes below zero; logged once
}

// New returns a queue; cfg.Workers, cfg.Timeout and cfg.MaxBytes must be above 0 and each cap
// below cfg.Workers, else it panics. now is the clock of its health and drops.
func New(cfg Config, now func() time.Time, log *slog.Logger) *Queue {
	if msg := cfg.invalid(); msg != "" {
		panic("action queue: " + msg) //nolint:forbidigo // a programming error
	}
	cfg.Caps = maps.Clone(cfg.Caps)
	q := &Queue{
		cfg: cfg, log: log, now: now,
		keys: map[snowflake.ID]*keyQueue{}, idle: make(chan struct{}), changed: make(chan struct{}),
		running: map[Class]int{},
	}
	close(q.idle)
	return q
}

// refusedLocked returns why n more bytes, of a low-priority item or not, are refused; "" if
// admitted. slot is whether they come with an item, which takes a slot. q.mu must be held.
func (q *Queue) refusedLocked(n int64, low, slot bool) string {
	switch {
	case q.closed:
		return "shutdown"
	case low && (q.queued >= q.cfg.MaxItems/lowShareDiv || q.bytes+n > q.cfg.MaxBytes/lowShareDiv):
		return "low-priority share full" // within the whole bound too: the share is the tighter
	case slot && q.queued >= q.cfg.MaxItems:
		return "queue full"
	case q.bytes+n > q.cfg.MaxBytes:
		return "queue bytes full"
	}
	return ""
}

// Charge adds n bytes an item gains while it waits (a delete joining its batch), within the
// same bounds as the item itself; refused, it counts one unit dropped and returns false.
func (q *Queue) Charge(ctx context.Context, n int64, low bool) bool {
	if n < 0 {
		panic(fmt.Sprintf("action queue: charge of %d bytes", n)) //nolint:forbidigo // a programming error
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if why := q.refusedLocked(n, low, false); why != "" {
		q.dropLocked(ctx, why, 1, !low)
		return false
	}
	q.bytes += n
	return true
}

// Release gives back n charged bytes.
func (q *Queue) Release(n int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.releaseLocked(n)
}

// releaseLocked takes n bytes off the counter. Going below zero is a bug (a release twice):
// the counter stays at 0 and the first time is logged. q.mu must be held.
func (q *Queue) releaseLocked(n int64) {
	if n < 0 {
		panic(fmt.Sprintf("action queue: release of %d bytes", n)) //nolint:forbidigo // a programming error
	}
	q.bytes -= n
	if q.bytes < 0 {
		q.bytes = 0
		if !q.overReleased {
			q.overReleased = true
			q.log.Error("action queue bytes released twice", slog.Int64("bytes", n))
		}
	}
}

// broadcastLocked wakes every waiting worker. q.mu must be held.
func (q *Queue) broadcastLocked() {
	close(q.changed)
	q.changed = make(chan struct{})
}

// addPendingLocked moves pending by n, opening or closing idle at zero. q.mu must be held.
func (q *Queue) addPendingLocked(n int) {
	was := q.pending
	q.pending += n
	switch {
	case was == 0 && q.pending > 0:
		q.idle = make(chan struct{})
	case was > 0 && q.pending == 0:
		close(q.idle)
	}
}

// Enqueue queues it behind its key's earlier items and returns at once. A full queue (by count,
// by bytes, or its low share), or a closed one, drops it: its Drop runs on the caller's
// goroutine, and the drop is counted and warned about at most once a minute.
func (q *Queue) Enqueue(ctx context.Context, it Item) {
	if it.Size < 0 {
		panic(fmt.Sprintf("action queue: %s of %d bytes", it.Name, it.Size)) //nolint:forbidigo // a programming error
	}
	q.mu.Lock()
	if why := q.refusedLocked(it.Size, it.Low, true); why != "" {
		q.mu.Unlock()
		n := it.given()
		q.mu.Lock()
		q.dropLocked(ctx, why, int64(n), !it.Low)
		q.mu.Unlock()
		return
	}
	q.bytes += it.Size
	it.queuedAt = q.now()
	kq := q.keys[it.Key]
	if kq == nil {
		kq = &keyQueue{}
		q.keys[it.Key] = kq
	}
	kq.items = append(kq.items, it)
	q.queued++
	q.addPendingLocked(1)
	if !kq.running && !kq.ready {
		kq.ready = true
		q.ready = append(q.ready, it.Key)
	}
	q.broadcastLocked()
	q.mu.Unlock()
}

// atCapLocked reports whether c's running items are at its cap. q.mu must be held.
func (q *Queue) atCapLocked(c Class) bool {
	limit, capped := q.cfg.Caps[c]
	return capped && c != "" && q.running[c] >= limit
}

// nextLocked takes the next item to run: the first ready key's whose head isn't of a class at
// its cap. q.mu must be held.
func (q *Queue) nextLocked() (Item, bool) {
	for i, k := range q.ready {
		kq := q.keys[k]
		head := kq.items[0]
		if q.atCapLocked(head.Class) {
			continue
		}
		q.ready = append(q.ready[:i], q.ready[i+1:]...)
		kq.ready, kq.running = false, true
		kq.items[0] = Item{}
		kq.items = kq.items[1:]
		q.queued--
		if head.Class != "" {
			q.running[head.Class]++
		}
		return head, true
	}
	return Item{}, false
}

// finish marks it done: its bytes are released and its key's next item becomes ready.
func (q *Queue) finish(it *Item) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.releaseLocked(it.Size)
	kq := q.keys[it.Key]
	kq.running = false
	if it.Class != "" {
		q.running[it.Class]--
	}
	if len(kq.items) > 0 {
		kq.ready = true
		q.ready = append(q.ready, it.Key)
	} else {
		delete(q.keys, it.Key)
	}
	q.addPendingLocked(-1)
	q.broadcastLocked()
}

// dropLocked counts n units dropped for why, protected or not, and warns unless a warning came
// less than dropWarnEvery ago. q.mu must be held.
func (q *Queue) dropLocked(ctx context.Context, why string, n int64, protected bool) {
	q.countDropLocked(why, n, protected)
	if now := q.now(); now.Sub(q.warnedAt) >= dropWarnEvery {
		q.warnDropsLocked(ctx, now)
	}
}

// countDropLocked counts n units dropped for why. q.mu must be held.
func (q *Queue) countDropLocked(why string, n int64, protected bool) {
	now := q.now()
	q.dropped += n
	q.unwarned += n
	q.dropWhy, q.lastDrop = why, now
	if protected && n > 0 {
		q.droppedProt += n
		q.unwarnedProt += n
		q.protWhy, q.lastProtDrop = why, now
	}
}

func (q *Queue) warnDropsLocked(ctx context.Context, now time.Time) {
	if q.unwarned == 0 {
		return
	}
	attrs := []slog.Attr{
		slog.Int64("dropped", q.unwarned), slog.Int64("protected", q.unwarnedProt), slog.String("reason", q.dropWhy),
	}
	if q.unwarnedProt > 0 {
		attrs = append(attrs, slog.String("protected_reason", q.protWhy))
	}
	q.log.LogAttrs(ctx, slog.LevelWarn, "actions dropped", attrs...)
	q.unwarned, q.unwarnedProt = 0, 0
	q.warnedAt = now
}

// Job is the queue's job, "actions". It starts the workers on its context without the
// cancellation and holds until shutdown; the workers outlive it until Drain, since the host's
// shards, which enqueue, drain after the jobs' context ends. Without the job nothing runs until
// Drain.
func (q *Queue) Job() core.Job { return core.Job{Name: "actions", Run: q.run} }

func (q *Queue) run(ctx context.Context) error {
	q.start(context.WithoutCancel(ctx))
	<-ctx.Done()
	return nil
}

// start starts the workers on ctx unless they run already.
func (q *Queue) start(ctx context.Context) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.started {
		return
	}
	q.started = true
	work, stop := context.WithCancel(ctx)
	q.stop = stop
	for range q.cfg.Workers {
		q.workers.Go(func() { q.work(work) })
	}
}

// Bookkeeping is the context for an item's database writes and alert, which outlive the item's
// own context: ctx without its cancellation, for Config.Bookkeeping, and never past Drain's
// deadline. An item that used up its time, or that shutdown cancelled, still records and alerts.
func (q *Queue) Bookkeeping(ctx context.Context) (context.Context, context.CancelFunc) {
	q.mu.Lock()
	hard := q.hard
	q.mu.Unlock()
	end := time.Now().Add(q.cfg.Bookkeeping)
	if !hard.IsZero() && hard.Before(end) {
		end = hard
	}
	return context.WithDeadline(context.WithoutCancel(ctx), end)
}

// Drain runs what is queued within ctx and stops the workers; Enqueue drops from then on. The
// host calls it (core.Drainer) after its shards, so nothing enqueues any more; without the job
// having run, the items run on ctx. If ctx has a deadline, the items get until
// Config.Bookkeeping before it (at most half of what is left), so the bookkeeping of the ones it
// cancels fits before the deadline, and Drain returns by it; with ctx already ended the cut is
// immediate. When that cut comes first, Drain cancels the running items, drops what is still
// queued (Drop run, counted and logged) and returns an error counting the dropped items. It
// returns nil when the cut found nothing waiting: the running items it cancelled were taken, so
// their failure is theirs to log and count, not a drop. With a global reset pending (at the start
// or while it runs), what waits is dropped at once instead, the same way: it would only fail
// against the reset, and the running items finish as usual. The error's count is every item
// Drain dropped from the queue, those at the pause and at the cut together.
func (q *Queue) Drain(ctx context.Context) error {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil
	}
	q.closed = true
	d, hasDeadline := ctx.Deadline()
	if hasDeadline {
		q.hard = d
	}
	var left []Item
	if !q.pausedLocked().IsZero() {
		left = q.takeWaitingLocked(true)
	}
	q.broadcastLocked()
	q.mu.Unlock()
	q.dropShutdown(ctx, left)
	if hasDeadline {
		grace := min(q.cfg.Bookkeeping, time.Until(d)/2)
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, d.Add(-grace))
		defer cancel()
	}
	q.start(ctx)

	done := make(chan struct{})
	go func() { // ends once the workers have, which a cancelled context ensures
		q.workers.Wait()
		close(done)
	}()
	q.mu.Lock()
	stop := q.stop
	q.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		stop()
		<-done
	}
	stop()
	// Workers stop only when nothing is queued or their context ended: what is left is for
	// this deadline.
	q.mu.Lock()
	left = q.takeWaitingLocked(false)
	q.mu.Unlock()
	q.dropShutdown(ctx, left)
	var err error
	q.mu.Lock()
	switch n := q.shutdownLeft; {
	case n > 0 && q.pauseLeft:
		err = fmt.Errorf("%w; %d actions dropped", errGlobalLimit, n)
	case n > 0:
		err = fmt.Errorf("%w; %d actions dropped", context.Cause(ctx), n)
	}
	q.warnDropsLocked(ctx, q.now())
	q.mu.Unlock()
	return err
}

// errGlobalLimit is Drain's cause when it dropped items because a global reset was pending.
var errGlobalLimit = errors.New("global rate limit")

// pausedLocked is the pending global reset, or the zero time if none is (or there is no
// Config.Global). q.mu must be held; Until takes only its limiter's own lock.
func (q *Queue) pausedLocked() time.Time {
	if q.cfg.Global == nil {
		return time.Time{}
	}
	return q.cfg.Global.Until()
}

// takeWaitingLocked takes every waiting item out of the queue, releasing their bytes, and
// returns them for dropShutdown; paused says a global reset is why. A running item's key keeps
// its queue for finish. Drain is the caller, or a worker after Drain began. q.mu must be held.
func (q *Queue) takeWaitingLocked(paused bool) []Item {
	var left []Item
	for k, kq := range q.keys {
		left = append(left, kq.items...)
		kq.items, kq.ready = nil, false
		if !kq.running {
			delete(q.keys, k)
		}
	}
	q.ready, q.queued = nil, 0
	var size int64
	for i := range left {
		size += left[i].Size
	}
	q.releaseLocked(size)
	q.addPendingLocked(-len(left))
	q.shutdownLeft += len(left)
	q.pauseLeft = q.pauseLeft || (paused && len(left) > 0)
	if len(left) > 0 {
		q.broadcastLocked()
	}
	return left
}

// dropShutdown runs the Drop of left, items taken out of the queue, and counts them with reason
// shutdown. q.mu must not be held.
func (q *Queue) dropShutdown(ctx context.Context, left []Item) {
	if len(left) == 0 {
		return
	}
	var low, protected int64
	for i := range left {
		if left[i].Low {
			low += int64(left[i].given())
		} else {
			protected += int64(left[i].given())
		}
	}
	q.mu.Lock()
	q.countDropLocked("shutdown", low, false)
	q.dropLocked(ctx, "shutdown", protected, true)
	q.mu.Unlock()
}

// work runs items until ctx ends, or until the queue is closed and nothing is queued. While a
// global reset is pending it takes nothing and waits for the reset to pass or Drain to begin;
// after Drain began, a pending reset drops what waits.
func (q *Queue) work(ctx context.Context) {
	for {
		q.mu.Lock()
		if ctx.Err() != nil { // checked under the lock: what is left stays for Drain's cut
			q.mu.Unlock()
			return
		}
		until := q.pausedLocked()
		if !until.IsZero() && q.closed && q.queued > 0 {
			left := q.takeWaitingLocked(true)
			q.mu.Unlock()
			q.dropShutdown(ctx, left)
			continue
		}
		if until.IsZero() {
			if it, ok := q.nextLocked(); ok {
				q.mu.Unlock()
				q.runOne(ctx, &it)
				q.finish(&it)
				continue
			}
		}
		if q.closed && q.queued == 0 {
			q.mu.Unlock()
			return
		}
		changed := q.changed
		q.mu.Unlock()
		q.wait(ctx, changed, until)
	}
}

// wait returns when ctx ends, changed is closed, or until passes (if not zero). A reset cleared
// early (restlimit's Reset, which nothing calls) doesn't wake it: the workers resume at the
// old until or the next change.
func (q *Queue) wait(ctx context.Context, changed <-chan struct{}, until time.Time) {
	var passed <-chan time.Time
	if !until.IsZero() {
		t := time.NewTimer(until.Sub(q.now()))
		defer t.Stop()
		passed = t.C
	}
	select {
	case <-ctx.Done():
	case <-changed:
	case <-passed:
	}
}

// runOne runs it under its timeout, logging and counting a failure or panic. An item whose
// context ended before it started (shutdown) is dropped instead.
func (q *Queue) runOne(ctx context.Context, it *Item) {
	if ctx.Err() != nil {
		n := it.given()
		q.mu.Lock()
		q.dropLocked(ctx, "shutdown", int64(n), !it.Low)
		q.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(ctx, q.cfg.Timeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			q.fail()
			q.log.ErrorContext(ctx, "action panicked", slog.String("action", it.Name),
				slog.Uint64("key", uint64(it.Key)), slog.Any("panic", r))
		}
	}()
	if err := it.Run(ctx); err != nil {
		q.fail()
		q.log.ErrorContext(ctx, "action failed", slog.String("action", it.Name),
			slog.Uint64("key", uint64(it.Key)), slog.Any("err", err))
	}
}

func (q *Queue) fail() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.failed++
}

// Settled returns a channel closed once no item is queued or running; for tests.
func (q *Queue) Settled() <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.idle
}

// Stats is what the queue has counted; for tests.
type Stats struct {
	Bytes           int64  // estimated bytes of the waiting and running items and their charges
	Dropped         int64  // units dropped
	Protected       int64  // of them, those of protected items
	Reason          string // the last drop's reason
	ProtectedReason string // the last protected drop's reason
}

// Stats returns what the queue has counted; for tests of a module's charges and drops.
func (q *Queue) Stats() Stats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return Stats{q.bytes, q.dropped, q.droppedProt, q.dropWhy, q.protWhy}
}

// Health is the queue's part of its module's health: Degraded while a global reset pauses it,
// for a minute after a drop (the protected drop's reason while one is that recent), and while
// the backlog is deep, old or large.
func (q *Queue) Health(ctx context.Context) (core.State, string, []core.Field) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	if now.Sub(q.warnedAt) >= dropWarnEvery {
		q.warnDropsLocked(ctx, now)
	}
	var oldest time.Duration
	for _, kq := range q.keys {
		if len(kq.items) > 0 {
			oldest = max(oldest, now.Sub(kq.items[0].queuedAt))
		}
	}
	oldest = oldest.Truncate(time.Second)
	fields := []core.Field{
		{Name: "Queued actions", Value: strconv.Itoa(q.queued)},
		{Name: "Queued size", Value: sizeText(q.bytes)},
		{Name: "Oldest queued action", Value: duration.Format(oldest)},
		{Name: "Dropped actions", Value: strconv.FormatInt(q.dropped, 10)},
	}
	if q.droppedProt > 0 {
		fields = append(fields, core.Field{Name: "Dropped protected actions", Value: strconv.FormatInt(q.droppedProt, 10)})
	}
	fields = append(fields, core.Field{Name: "Failed actions", Value: strconv.FormatInt(q.failed, 10)})
	until := q.pausedLocked()
	if q.cfg.Global != nil {
		paused := "no"
		if !until.IsZero() {
			paused = "until " + until.UTC().Format(time.RFC3339)
		}
		fields = append(fields, core.Field{Name: "Paused", Value: paused})
	}
	switch {
	case !until.IsZero():
		return core.StateDegraded, "paused: global rate limit until " + until.UTC().Format(time.RFC3339), fields
	case !q.lastProtDrop.IsZero() && now.Sub(q.lastProtDrop) < dropWarnEvery:
		return core.StateDegraded, "dropping protected actions: " + q.protWhy, fields
	case !q.lastDrop.IsZero() && now.Sub(q.lastDrop) < dropWarnEvery:
		return core.StateDegraded, "dropping actions: " + q.dropWhy, fields
	case q.queued >= q.cfg.BacklogDepth || oldest >= q.cfg.BacklogAge || q.bytes >= q.cfg.MaxBytes/lowShareDiv:
		return core.StateDegraded, fmt.Sprintf("action backlog: %d queued, %s, oldest %s",
			q.queued, sizeText(q.bytes), duration.Format(oldest)), fields
	}
	return core.StateOK, "", fields
}

// sizeText is an estimate in KiB under 1 MiB, else in MiB, as the host's queued size (its twin
// is /status's size in internal/status/status.go).
func sizeText(n int64) string {
	if kib := float64(n) / (1 << 10); kib < 1023.95 {
		return strconv.FormatFloat(kib, 'f', 1, 64) + " KiB"
	}
	return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
}
