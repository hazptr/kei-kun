package antispam

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/duration"
)

// The action queue's sizes and budgets (docs/antispam.md#action-queue).
const (
	// actionWorkers is how many actions run at once.
	actionWorkers = 4
	// maxBanActions is how many of them may be bans. All bans of a server share one rate-limit
	// bucket, so in a raid every ban waits on it; one worker always stays free for timeouts,
	// deletes and the database work of members who aren't being banned.
	maxBanActions = actionWorkers - 1
	// actionQueueSize is how many actions wait, over all members. A ban or timeout holds a
	// claim (one per member and burst) and deletes come in batches, so at Discord's ban rate a
	// full queue is minutes of work; beyond it an action is dropped and its claim released.
	actionQueueSize = 1000
	// actionQueueBytes bounds the estimated bytes the waiting and running actions hold (ADR 0014
	// G9c): each closes over a whole message, so the count alone bounds no memory.
	actionQueueBytes = 512 << 20
	// Low-priority actions (delete batches) are admitted only while the queue holds fewer than
	// lowShareDiv-th of its slots and their bytes stay within that share of the bound; the
	// others, which hold claims, may use all of both.
	lowShareDiv = 2
	// actionTimeout bounds each action's Discord calls, from when a worker picks it up (time
	// spent queued costs none).
	actionTimeout = time.Minute
	// dropWarnEvery spaces the warnings about dropped actions; health stays Degraded as long.
	dropWarnEvery = time.Minute
	// backlogDepth and backlogAge make health Degraded: this many actions queued, or the oldest
	// queued this long.
	backlogDepth = 500
	backlogAge   = 2 * time.Minute
)

// action is one rule's Discord and database work for one member, run off the chain.
type action struct {
	member snowflake.ID // orders the member's actions: one at a time, in enqueue order
	name   string       // for logs: "honeypot", "duplicates", "deletes"
	ban    bool         // waits on the server's ban bucket: at most maxBanActions run at once
	run    func(ctx context.Context) error
	// drop undoes what the action holds when it never runs (dropped or abandoned): its burst
	// claim, its delete batch. It returns how many offences or deletes that gives up; nil
	// counts one. A run settles or releases its claim itself.
	drop func() int
	// size is the module's estimate of the bytes the action holds, charged at enqueue and
	// released when it finishes or is dropped while waiting; 0 costs only a slot.
	size int64
	// low marks a low-priority action (a delete batch): admitted only within the low share.
	low      bool
	queuedAt time.Time
}

// given drops a and returns how many it gave up.
func (a *action) given() int {
	if a.drop == nil {
		return 1
	}
	return a.drop()
}

// memberQueue is one member's actions in order.
type memberQueue struct {
	items   []action
	running bool // one of them runs now
	ready   bool // listed in actionQueue.ready
}

// actionQueue runs anti-spam's actions on its own workers, so a chain step only decides and
// enqueues: a ban waiting on Discord's rate limit holds up neither the chain nor other
// members' actions. Each member's actions run in enqueue order, one at a time; the workers
// take members round-robin, and at most maxBanActions of them run bans. It is bounded by count
// and by estimated bytes, with a share of each for low-priority actions. It is safe for
// concurrent use.
type actionQueue struct {
	log *slog.Logger
	now func() time.Time

	timeout  time.Duration // actionTimeout; tests shorten it
	maxBytes int64         // actionQueueBytes; tests shrink it

	workers sync.WaitGroup // the workers, from start until close

	mu      sync.Mutex
	members map[snowflake.ID]*memberQueue
	ready   []snowflake.ID // members with an action to run and none running, oldest first
	queued  int            // actions waiting
	pending int            // actions waiting or running
	idle    chan struct{}  // closed while pending is 0
	changed chan struct{}  // closed and replaced on every change a waiting worker needs
	bans    int            // ban actions running
	started bool           // the workers run
	hard    time.Time      // close's deadline, which bookkeeping never runs past; zero if none
	stop    func()         // cancels the workers' context
	closed  bool           // close ran: enqueue drops, workers stop once nothing is queued
	bytes   int64          // estimated bytes of the waiting and running actions and their charges

	dropped      int64 // offences and deletes given up: a full queue (count, bytes, low share), or shutdown
	droppedProt  int64 // of them, those of protected actions (not low)
	failed       int64 // actions that ran and returned an error or panicked
	unwarned     int64
	unwarnedProt int64
	dropWhy      string // the last drop's reason
	protWhy      string // the last protected drop's reason
	lastDrop     time.Time
	lastProtDrop time.Time
	warnedAt     time.Time
	overReleased bool // a release took bytes below zero; logged once
}

// newActionQueue returns a queue bounded at maxBytes estimated bytes, above 0.
func newActionQueue(now func() time.Time, maxBytes int64, log *slog.Logger) *actionQueue {
	if maxBytes <= 0 {
		panic(fmt.Sprintf("action queue: max bytes %d, want above 0", maxBytes)) //nolint:forbidigo // a programming error
	}
	q := &actionQueue{
		log: log, now: now, timeout: actionTimeout, maxBytes: maxBytes,
		members: map[snowflake.ID]*memberQueue{}, idle: make(chan struct{}), changed: make(chan struct{}),
	}
	close(q.idle)
	return q
}

// refusedLocked returns why n more bytes, of a low-priority action or not, are refused; ""
// if admitted. slot is whether they come with an action, which takes a slot. q.mu must be
// held.
func (q *actionQueue) refusedLocked(n int64, low, slot bool) string {
	switch {
	case q.closed:
		return "shutdown"
	case low && (q.queued >= actionQueueSize/lowShareDiv || q.bytes+n > q.maxBytes/lowShareDiv):
		return "low-priority share full" // within the whole bound too: the share is the tighter
	case slot && q.queued >= actionQueueSize:
		return "queue full"
	case q.bytes+n > q.maxBytes:
		return "queue bytes full"
	}
	return ""
}

// charge adds n bytes an action gains while it waits (a delete joining its batch), within the
// same bounds as the action itself; refused, it counts one unit dropped and returns false.
func (q *actionQueue) charge(ctx context.Context, n int64, low bool) bool {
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

// release gives back n charged bytes.
func (q *actionQueue) release(n int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.releaseLocked(n)
}

// releaseLocked takes n bytes off the counter. Going below zero is a bug (a release twice):
// the counter stays at 0 and the first time is logged. q.mu must be held.
func (q *actionQueue) releaseLocked(n int64) {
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
func (q *actionQueue) broadcastLocked() {
	close(q.changed)
	q.changed = make(chan struct{})
}

// addPendingLocked moves pending by n, opening or closing idle at zero. q.mu must be held.
func (q *actionQueue) addPendingLocked(n int) {
	was := q.pending
	q.pending += n
	switch {
	case was == 0 && q.pending > 0:
		q.idle = make(chan struct{})
	case was > 0 && q.pending == 0:
		close(q.idle)
	}
}

// enqueue queues a behind its member's earlier actions and returns at once. A full queue (by
// count, by bytes, or a's low share), or a closed one, drops a: its claim is released so a
// later message acts again, and the drop is counted and warned about at most once a minute.
func (q *actionQueue) enqueue(ctx context.Context, a action) {
	if a.size < 0 {
		panic(fmt.Sprintf("action queue: %s of %d bytes", a.name, a.size)) //nolint:forbidigo // a programming error
	}
	q.mu.Lock()
	if why := q.refusedLocked(a.size, a.low, true); why != "" {
		q.mu.Unlock()
		n := a.given()
		q.mu.Lock()
		q.dropLocked(ctx, why, int64(n), !a.low)
		q.mu.Unlock()
		return
	}
	q.bytes += a.size
	a.queuedAt = q.now()
	mq := q.members[a.member]
	if mq == nil {
		mq = &memberQueue{}
		q.members[a.member] = mq
	}
	mq.items = append(mq.items, a)
	q.queued++
	q.addPendingLocked(1)
	if !mq.running && !mq.ready {
		mq.ready = true
		q.ready = append(q.ready, a.member)
	}
	q.broadcastLocked()
	q.mu.Unlock()
}

// nextLocked takes the next action to run: the first ready member's whose head isn't a ban
// over the cap. q.mu must be held.
func (q *actionQueue) nextLocked() (action, bool) {
	for i, m := range q.ready {
		mq := q.members[m]
		head := mq.items[0]
		if head.ban && q.bans >= maxBanActions {
			continue
		}
		q.ready = append(q.ready[:i], q.ready[i+1:]...)
		mq.ready, mq.running = false, true
		mq.items[0] = action{}
		mq.items = mq.items[1:]
		q.queued--
		if head.ban {
			q.bans++
		}
		return head, true
	}
	return action{}, false
}

// finish marks a done: its bytes are released and its member's next action becomes ready.
func (q *actionQueue) finish(a *action) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.releaseLocked(a.size)
	mq := q.members[a.member]
	mq.running = false
	if a.ban {
		q.bans--
	}
	if len(mq.items) > 0 {
		mq.ready = true
		q.ready = append(q.ready, a.member)
	} else {
		delete(q.members, a.member)
	}
	q.addPendingLocked(-1)
	q.broadcastLocked()
}

// dropLocked counts n units dropped for why, protected or not, and warns unless a warning came
// less than dropWarnEvery ago. q.mu must be held.
func (q *actionQueue) dropLocked(ctx context.Context, why string, n int64, protected bool) {
	q.countDropLocked(why, n, protected)
	if now := q.now(); now.Sub(q.warnedAt) >= dropWarnEvery {
		q.warnDropsLocked(ctx, now)
	}
}

// countDropLocked counts n units dropped for why. q.mu must be held.
func (q *actionQueue) countDropLocked(why string, n int64, protected bool) {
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

func (q *actionQueue) warnDropsLocked(ctx context.Context, now time.Time) {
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

// run is the queue's job. It starts the workers on its context without the cancellation and
// holds until shutdown; the workers outlive it until close, since the host's shards, which
// queue actions, drain after the jobs' context ends.
func (q *actionQueue) run(ctx context.Context) error {
	q.start(context.WithoutCancel(ctx))
	<-ctx.Done()
	return nil
}

// start starts the workers on ctx unless they run already.
func (q *actionQueue) start(ctx context.Context) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.started {
		return
	}
	q.started = true
	work, stop := context.WithCancel(ctx)
	q.stop = stop
	for range actionWorkers {
		q.workers.Go(func() { q.work(work) })
	}
}

// bookkeepingTimeout bounds an action's database writes and alert, which run on their own
// context: a ban that used up the action's time, or shutdown cancelling it, still gets its hit
// row, case and alert.
const bookkeepingTimeout = 5 * time.Second

// bookkeeping is the context for an action's database writes and alert: ctx without its
// cancellation, for bookkeepingTimeout, and never past close's deadline.
func (q *actionQueue) bookkeeping(ctx context.Context) (context.Context, context.CancelFunc) {
	q.mu.Lock()
	hard := q.hard
	q.mu.Unlock()
	end := time.Now().Add(bookkeepingTimeout)
	if !hard.IsZero() && hard.Before(end) {
		end = hard
	}
	return context.WithDeadline(context.WithoutCancel(ctx), end)
}

// close runs what is queued within ctx and stops the workers; enqueue drops from then on. Call
// it after the host has shut down, so no chain step queues any more; without the job having
// run, the actions run on ctx. If ctx has a deadline, the actions get until bookkeepingTimeout
// before it (at most half of what is left), so the database writes and alerts of the ones it
// cancels fit before the deadline, and close returns by it. When that cut comes first, close
// cancels the running actions, drops what is still queued (claims released, counted and
// logged) and returns an error.
func (q *actionQueue) close(ctx context.Context) error {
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
	q.broadcastLocked()
	q.mu.Unlock()
	if hasDeadline {
		grace := min(bookkeepingTimeout, time.Until(d)/2)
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
	var err error
	if n := q.abandon(ctx); n > 0 {
		err = fmt.Errorf("close: %w; %d actions dropped", context.Cause(ctx), n)
	}
	q.mu.Lock()
	q.warnDropsLocked(ctx, q.now())
	q.mu.Unlock()
	return err
}

// abandon drops what is still queued, releasing the claims and the bytes, and returns how many
// actions it dropped. The workers have stopped.
func (q *actionQueue) abandon(ctx context.Context) int {
	q.mu.Lock()
	var left []action
	for m, mq := range q.members {
		left = append(left, mq.items...)
		delete(q.members, m)
	}
	q.ready, q.queued = nil, 0
	var size int64
	for i := range left {
		size += left[i].size
	}
	q.releaseLocked(size)
	q.addPendingLocked(-len(left))
	q.mu.Unlock()
	if len(left) == 0 {
		return 0
	}
	var low, protected int64
	for i := range left {
		if left[i].low {
			low += int64(left[i].given())
		} else {
			protected += int64(left[i].given())
		}
	}
	q.mu.Lock()
	q.countDropLocked("shutdown", low, false)
	q.dropLocked(ctx, "shutdown", protected, true)
	q.mu.Unlock()
	return len(left)
}

// work runs actions until ctx ends, or until the queue is closed and nothing is queued.
func (q *actionQueue) work(ctx context.Context) {
	for {
		q.mu.Lock()
		if ctx.Err() != nil { // checked under the lock: what is left stays for abandon
			q.mu.Unlock()
			return
		}
		if a, ok := q.nextLocked(); ok {
			q.mu.Unlock()
			q.runOne(ctx, &a)
			q.finish(&a)
			continue
		}
		if q.closed && q.queued == 0 {
			q.mu.Unlock()
			return
		}
		changed := q.changed
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// runOne runs a under its timeout, logging and counting a failure or panic. An action whose
// context ended before it started (shutdown) is dropped instead.
func (q *actionQueue) runOne(ctx context.Context, a *action) {
	if ctx.Err() != nil {
		n := a.given()
		q.mu.Lock()
		q.dropLocked(ctx, "shutdown", int64(n), !a.low)
		q.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(ctx, q.timeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			q.fail()
			q.log.ErrorContext(ctx, "action panicked", slog.String("action", a.name),
				slog.Uint64("user", uint64(a.member)), slog.Any("panic", r))
		}
	}()
	if err := a.run(ctx); err != nil {
		q.fail()
		q.log.ErrorContext(ctx, "action failed", slog.String("action", a.name),
			slog.Uint64("user", uint64(a.member)), slog.Any("err", err))
	}
}

func (q *actionQueue) fail() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.failed++
}

// settled returns a channel closed once no action is queued or running.
func (q *actionQueue) settled() <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.idle
}

// health is the queue's part of the module's health: Degraded for a minute after a drop (the
// protected drop's reason while one is that recent), and while the backlog is deep, old or
// large.
func (q *actionQueue) health(ctx context.Context) (core.State, string, []core.Field) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	if now.Sub(q.warnedAt) >= dropWarnEvery {
		q.warnDropsLocked(ctx, now)
	}
	var oldest time.Duration
	for _, mq := range q.members {
		if len(mq.items) > 0 {
			oldest = max(oldest, now.Sub(mq.items[0].queuedAt))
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
	switch {
	case !q.lastProtDrop.IsZero() && now.Sub(q.lastProtDrop) < dropWarnEvery:
		return core.StateDegraded, "dropping protected actions: " + q.protWhy, fields
	case !q.lastDrop.IsZero() && now.Sub(q.lastDrop) < dropWarnEvery:
		return core.StateDegraded, "dropping actions: " + q.dropWhy, fields
	case q.queued >= backlogDepth || oldest >= backlogAge || q.bytes >= q.maxBytes/lowShareDiv:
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

// refused reports whether Discord definitely refused the call: a 4xx other than 429. Only then
// does an action keep its burst claim; anything else (rate limited, timed out, cancelled, a
// reset connection, a 5xx) may go through next time, so the claim is given back.
func refused(err error) bool {
	return discorderr.Classify(err).Kind == discorderr.Refused
}
