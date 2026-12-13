package antispam

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// startQueue runs q's job as the host would. endJob ends the job's context (the start of
// shutdown) and waits for it to return; cleanup closes the queue.
func startQueue(tb testing.TB, q *actionQueue) (endJob func()) {
	tb.Helper()
	ctx, cancel := context.WithCancel(context.WithoutCancel(tb.Context()))
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := q.run(ctx); err != nil {
			tb.Errorf("run = %v", err)
		}
	})
	endJob = sync.OnceFunc(func() {
		cancel()
		wg.Wait()
	})
	tb.Cleanup(func() {
		endJob()
		if err := q.close(context.WithoutCancel(tb.Context())); err != nil {
			tb.Errorf("close = %v", err)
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

// restErr is the error disgo returns for an HTTP status.
func restErr(code int) error {
	return &rest.Error{Response: &http.Response{StatusCode: code, Status: http.StatusText(code)}}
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
	q.enqueue(t.Context(), action{member: 1, name: "honeypot", run: func(context.Context) error {
		note("a1 start")
		close(started)
		<-release
		note("a1 end")
		return nil
	}})
	q.enqueue(t.Context(), action{member: 1, name: "duplicates", run: func(context.Context) error {
		note("a2")
		return nil
	}})
	waitFor(t, started, "a1")
	q.enqueue(t.Context(), action{member: 2, name: "duplicates", run: func(context.Context) error {
		note("b1")
		close(bDone)
		return nil
	}})
	waitFor(t, bDone, "b1 while a1 runs")
	close(release)
	waitFor(t, q.settled(), "idle queue")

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
		q.enqueue(t.Context(), action{member: snowflake.ID(100 + i), ban: true, run: func(context.Context) error {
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
	q.enqueue(t.Context(), action{member: 1, run: func(context.Context) error {
		close(done)
		return nil
	}})
	waitFor(t, done, "the timeout while bans wait")
	if n := running.Load(); n != maxBanActions {
		t.Errorf("bans running = %d, want %d", n, maxBanActions)
	}
	close(release)
	waitFor(t, q.settled(), "idle queue")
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
		q.enqueue(t.Context(), action{member: snowflake.ID(i % 7), run: noop, drop: func() int {
			t.Error("accepted action dropped")
			return 1
		}})
	}
	released := 0
	for range 3 {
		q.enqueue(t.Context(), action{member: 1, run: noop, drop: func() int { released++; return 1 }})
	}
	q.enqueue(t.Context(), action{member: 2, name: "deletes", run: noop, drop: func() int { return 5 }})

	if released != 3 {
		t.Errorf("released = %d, want the 3 dropped actions' claims", released)
	}
	state, detail, fields := q.health(t.Context())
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
	if state, detail, _ := q.health(t.Context()); state != core.StateDegraded || detail != "action backlog: 1000 queued, 0.0 KiB, oldest 3m" {
		t.Errorf("health 3m on = %v %q, want Degraded by the backlog", state, detail)
	}
}

// TestQueueBacklogAge: one action queued for two minutes makes health Degraded.
func TestQueueBacklogAge(t *testing.T) {
	t.Parallel()
	tc := &testClock{t: clock()}
	q := newActionQueue(tc.now, actionQueueBytes, slog.New(&logRecorder{}))
	q.enqueue(t.Context(), action{member: 1, run: func(context.Context) error { return nil }})
	if state, _, _ := q.health(t.Context()); state != core.StateOK {
		t.Errorf("state = %v, want ok", state)
	}
	tc.advance(backlogAge)
	state, detail, fields := q.health(t.Context())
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
	q.enqueue(t.Context(), action{member: 1, run: func(context.Context) error { return errors.New("403") }})
	q.enqueue(t.Context(), action{member: 1, run: func(context.Context) error {
		panic("bug") //nolint:forbidigo // the panic the worker must survive
	}})
	q.enqueue(t.Context(), action{member: 1, run: func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("action without a deadline")
		}
		close(ran)
		return nil
	}})
	waitFor(t, ran, "the action after the failures")
	waitFor(t, q.settled(), "idle queue")
	if n := logs.errors(); n != 2 {
		t.Errorf("errors logged = %d, want 2", n)
	}
	if _, _, fields := q.health(t.Context()); field(fields, "Failed actions") != "2" {
		t.Errorf("failed = %s, want 2", field(fields, "Failed actions"))
	}
}

// TestQueueShutdownDrains: the workers outlive the job, so actions the shards queue while the
// host drains still run; close runs what is left and then refuses more.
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
	q.enqueue(t.Context(), action{member: 1, run: func(context.Context) error { <-hold; return nil }})
	for i := range 5 {
		q.enqueue(t.Context(), action{member: snowflake.ID(i + 1), run: count})
	}
	endJob()
	q.enqueue(t.Context(), action{member: 1, run: count}) // a chain step while the host drains
	close(hold)
	if err := q.close(t.Context()); err != nil {
		t.Fatalf("close = %v", err)
	}
	released := false
	q.enqueue(t.Context(), action{member: 2, run: count, drop: func() int { released = true; return 1 }})
	mu.Lock()
	defer mu.Unlock()
	if ran != 6 {
		t.Errorf("ran = %d, want all 6", ran)
	}
	if !released {
		t.Error("action queued after close kept its claim")
	}
}

// TestQueueCloseWithoutJob: with the job never started, close runs the queue on its context.
func TestQueueCloseWithoutJob(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
	var ran atomic.Int32
	for i := range 10 {
		q.enqueue(t.Context(), action{member: snowflake.ID(i + 1), run: func(context.Context) error {
			ran.Add(1)
			return nil
		}})
	}
	if err := q.close(t.Context()); err != nil {
		t.Fatalf("close = %v", err)
	}
	if n := ran.Load(); n != 10 {
		t.Errorf("ran = %d, want 10", n)
	}
}

// TestQueueShutdownAbandons: when close's context ends first, the running action is cancelled,
// what is still queued is dropped with its claim released, and close says how many.
func TestQueueShutdownAbandons(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
	endJob := startQueue(t, q)
	started := make(chan struct{})
	var cancelled error
	q.enqueue(t.Context(), action{member: 1, run: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		cancelled = ctx.Err()
		return nil
	}})
	released := 0
	for range 3 {
		q.enqueue(t.Context(), action{member: 1, run: func(context.Context) error {
			t.Error("abandoned action ran")
			return nil
		}, drop: func() int { released++; return 1 }})
	}
	waitFor(t, started, "the first action")
	endJob()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	err := q.close(ctx)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || err.Error() != "close: context deadline exceeded; 3 actions dropped" {
		t.Errorf("close = %v, want the deadline and 3 dropped", err)
	}
	if !errors.Is(cancelled, context.Canceled) {
		t.Errorf("running action's context = %v, want cancelled", cancelled)
	}
	if released != 3 {
		t.Errorf("released = %d, want the 3 abandoned actions' claims", released)
	}
	if _, detail, fields := q.health(t.Context()); field(fields, "Dropped protected actions") != "3" ||
		detail != "dropping protected actions: shutdown" {
		t.Errorf("health = %q %v, want 3 dropped at shutdown", detail, fields)
	}
	waitFor(t, q.settled(), "idle queue")
}

// TestQueueCloseBudget: close cancels a running action early enough for its bookkeeping, and
// cuts bookkeeping that hangs at the deadline, so close returns by it. It runs on synctest's
// clock, so the budget's split is exact rather than at the scheduler's mercy.
func TestQueueCloseBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{}))
		endJob := startQueue(t, q)
		started := make(chan struct{})
		var cancelledAt time.Time
		var bookkeepingErr error
		q.enqueue(t.Context(), action{member: 1, run: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			cancelledAt = time.Now()
			bctx, cancel := q.bookkeeping(ctx)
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
		if err := q.close(ctx); err != nil {
			t.Errorf("close = %v, want nil: nothing was left queued", err)
		}
		if late := time.Since(deadline); late > 0 {
			t.Errorf("close returned %v after its deadline", late)
		}
		if left := deadline.Sub(cancelledAt); left != budget/2 {
			t.Errorf("action cancelled %v before the deadline, want half the budget (%v) for bookkeeping", left, budget/2)
		}
		if !errors.Is(bookkeepingErr, context.DeadlineExceeded) {
			t.Errorf("bookkeeping context = %v, want cut at close's deadline", bookkeepingErr)
		}
	})
}

// TestQueueRoundRobin: the workers take members in turn, one action each, however many one
// member has queued; a member with nothing left is forgotten.
func TestQueueRoundRobin(t *testing.T) {
	t.Parallel()
	q := newActionQueue(clock, actionQueueBytes, slog.New(&logRecorder{})) // not started: the test takes the actions
	for i, m := range []snowflake.ID{1, 1, 1, 2, 3} {
		q.enqueue(t.Context(), action{member: m, name: fmt.Sprintf("%d-%d", m, i), run: func(context.Context) error { return nil }})
	}
	next := func() action {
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
	got = append(got, a.name)
	q.finish(&a)
	for range 4 {
		a := next()
		got = append(got, a.name)
		q.finish(&a)
	}
	if want := []string{"1-0", "2-3", "3-4", "1-1", "1-2"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.members) != 0 || len(q.ready) != 0 || q.pending != 0 {
		t.Errorf("after all ran: members %v, ready %v, pending %d; want none", q.members, q.ready, q.pending)
	}
}

// TestRefused: only a definite refusal keeps a claim.
func TestRefused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"403", fmt.Errorf("ban: %w", restErr(http.StatusForbidden)), true},
		{"404", discordtest.ErrUnknownMember, true},
		{"429", restErr(http.StatusTooManyRequests), false},
		{"503", restErr(http.StatusServiceUnavailable), false},
		{"deadline", fmt.Errorf("error locking bucket in rest client: %w", context.DeadlineExceeded), false},
		{"cancelled", context.Canceled, false},
		{"eof", fmt.Errorf("error doing request in rest client: %w", io.ErrUnexpectedEOF), false},
		{"reset", errors.New("read: connection reset by peer"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := refused(tt.err); got != tt.want {
				t.Errorf("refused(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// messageFrom is message n of another plain member.
func messageFrom(n int, user, channelID snowflake.ID, content string) discord.Message {
	m := message(n, channelID, content)
	m.Author = discord.User{ID: user, Username: "other_" + user.String()}
	return m
}

// countCalls counts the recorded calls of method.
func countCalls(r *discordtest.Rest, method string) int {
	n := 0
	for _, m := range r.Methods() {
		if m == method {
			n++
		}
	}
	return n
}

// deletedMessages counts the messages deleted, singly or in bulk.
func deletedMessages(r *discordtest.Rest) int {
	n := countCalls(r, discordtest.MethodDeleteMessage)
	for _, b := range r.BulkDeletes() {
		n += len(b.MessageIDs)
	}
	return n
}

// banned lists the users banned, in order.
func banned(r *discordtest.Rest) []snowflake.ID {
	var out []snowflake.ID
	calls := r.Calls()
	for i := range calls {
		if calls[i].Method == discordtest.MethodAddBan {
			out = append(out, calls[i].UserID)
		}
	}
	return out
}

// TestChainDoesNotWaitOnREST: with the ban held on Discord's rate limit, the chain step returns
// at once, a second honeypot message is a repeat, and another member's duplicate run is timed
// out before the ban goes through.
func TestChainDoesNotWaitOnREST(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	timeoutWaiting, openTimeout := h.gates.hold(discordtest.MethodUpdateMember)
	defer openTimeout()
	const other = snowflake.ID(1215000000000000099)

	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(1, honeypotCh, spamText)))
	waitFor(t, waiting, "the ban at the gate")
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(2, honeypotCh, spamText)))
	for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(3+i, other, ch, dupText)))
	}
	waitFor(t, timeoutWaiting, "the other member's timeout while the ban waits")
	openTimeout()
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != 0 {
		t.Fatalf("bans made = %d before the gate opened", n)
	}

	open()
	h.svc.flush()
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != 1 {
		t.Errorf("bans = %d, want 1: the second message is a repeat", n)
	}
	if got := len(h.cases(t)); got != 2 {
		t.Errorf("cases = %d, want the ban's and the timeout's", got)
	}
	if got := len(h.hits(t)); got != 1 {
		t.Errorf("hits = %d, want 1", got)
	}
}

// TestTimeoutsFlowDuringBanRaid: with many raiders' bans stuck on the ban bucket, a duplicate
// spammer is still timed out before any ban goes through.
func TestTimeoutsFlowDuringBanRaid(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	banWaiting, openBans := h.gates.hold(discordtest.MethodAddBan)
	defer openBans()
	timeoutWaiting, openTimeout := h.gates.hold(discordtest.MethodUpdateMember)
	defer openTimeout()
	const raiders = 20
	for i := range raiders {
		raider := snowflake.ID(1215000000000001000 + i)
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(i+1, raider, honeypotCh, spamText)))
	}
	for range maxBanActions {
		waitFor(t, banWaiting, "bans at the gate")
	}
	const spammer = snowflake.ID(1215000000000000099)
	for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(100+i, spammer, ch, dupText)))
	}
	waitFor(t, timeoutWaiting, "the spammer's timeout while the bans wait")
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != 0 {
		t.Fatalf("bans made = %d before the gate opened", n)
	}
	openTimeout()
	openBans()
	h.svc.flush()
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != raiders {
		t.Errorf("bans = %d, want %d", n, raiders)
	}
	if n := countCalls(h.rest, discordtest.MethodUpdateMember); n != 1 {
		t.Errorf("timeouts = %d, want 1", n)
	}
}

// TestShadowSwitchedDuringBacklog: switching shadow mode on while bans wait in the queue stops
// the ones not yet started; their hits are recorded as shadow.
func TestShadowSwitchedDuringBacklog(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	const raiders = maxBanActions + 2
	for i := range raiders {
		raider := snowflake.ID(1215000000000001000 + i)
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(i+1, raider, honeypotCh, spamText)))
	}
	for range maxBanActions {
		waitFor(t, waiting, "bans at the gate")
	}
	h.live.set(func(s *Settings) { s.Shadow = true })
	open()
	h.svc.flush()

	if n := countCalls(h.rest, discordtest.MethodAddBan); n != maxBanActions {
		t.Errorf("bans = %d, want only the %d already running", n, maxBanActions)
	}
	shadow := 0
	for _, hit := range h.hits(t) {
		if hit.Shadow {
			shadow++
		}
	}
	if shadow != raiders-maxBanActions {
		t.Errorf("shadow hits = %d, want %d", shadow, raiders-maxBanActions)
	}
}

// TestClaimRelease: a ban or timeout keeps its claim only when Discord definitely refused it
// (a 4xx other than 429); anything else gives the claim back, so the next trigger acts again.
func TestClaimRelease(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		method   string
		err      error // nil: the call is held until the action's timeout
		wantRuns int   // bans or timeouts tried for two bursts, one alert each
	}{
		{"ban rate limited", discordtest.MethodAddBan, restErr(http.StatusTooManyRequests), 2},
		{"ban timed out", discordtest.MethodAddBan, nil, 2},
		{"ban server error", discordtest.MethodAddBan, restErr(http.StatusBadGateway), 2},
		{"ban connection reset", discordtest.MethodAddBan, errors.New("read: connection reset by peer"), 2},
		{"ban refused", discordtest.MethodAddBan, restErr(http.StatusForbidden), 1},
		{"timeout rate limited", discordtest.MethodUpdateMember, restErr(http.StatusTooManyRequests), 2},
		{"timeout timed out", discordtest.MethodUpdateMember, nil, 2},
		{"timeout server error", discordtest.MethodUpdateMember, restErr(http.StatusInternalServerError), 2},
		{"timeout refused", discordtest.MethodUpdateMember, restErr(http.StatusForbidden), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var opts []func(*Module)
			if tt.err == nil { // only the held rows run out of time
				opts = append(opts, func(m *Module) { m.queue.timeout = 50 * time.Millisecond })
			}
			h := newHarness(t, baseConfig(), opts...)
			if tt.err != nil {
				h.rest.Fail(tt.method, tt.err)
			} else {
				_, open := h.gates.hold(tt.method)
				defer open()
			}
			burst := func(n int) {
				if tt.method == discordtest.MethodAddBan {
					h.send(message(n, honeypotCh, spamText))
					return
				}
				for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
					h.send(message(n+i, ch, dupText))
				}
			}
			burst(1)
			burst(10)
			// One alert per attempt; a burst that is a repeat or late copies posts none.
			if got := h.alerts(t); len(got) != tt.wantRuns {
				t.Errorf("alerts = %q, want %d", got, tt.wantRuns)
			}
			if n := len(h.cases(t)); n != 0 {
				t.Errorf("cases = %d, want none for failed actions", n)
			}
		})
	}
}

// TestHitAfterBanTimeout: a ban held until the action's time runs out still gets its hit row,
// with the error, and its alert.
func TestHitAfterBanTimeout(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig(), func(m *Module) { m.queue.timeout = 50 * time.Millisecond })
	_, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	h.send(message(1, honeypotCh, spamText))
	hits := h.hits(t)
	if len(hits) != 1 || hits[0].Error == nil {
		t.Fatalf("hits = %+v, want one with the ban's error", hits)
	}
	if got := h.alerts(t); !slices.Equal(got, []string{"Honeypot: ban failed"}) {
		t.Errorf("alerts = %q, want the failed ban's", got)
	}
}

// alerts returns the posted alert titles.
func (h *harness) alerts(tb testing.TB) []string {
	tb.Helper()
	var out []string
	for _, c := range h.rest.Calls() {
		if c.Method == discordtest.MethodCreateMessage && c.Message != nil {
			for i := range c.Message.Embeds {
				out = append(out, c.Message.Embeds[i].Title)
			}
		}
	}
	return out
}

// TestMemberOrderAcrossRules: an app's honeypot message and the installing member's own
// duplicate run reach the chain on different shards; their actions still run in enqueue order,
// one at a time, so a strike count under escalation sees the earlier action's case.
func TestMemberOrderAcrossRules(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.client.Caches.AddMember(discord.Member{
		GuildID: guildID, User: discord.User{ID: userID, Username: username}, RoleIDs: []snowflake.ID{plainRole},
	})
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()

	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, appMessage(1, honeypotCh, spamText, userID, userInstalled())))
	waitFor(t, waiting, "the ban at the gate")
	for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(2+i, ch, dupText)))
	}
	if n := countCalls(h.rest, discordtest.MethodUpdateMember); n != 0 {
		t.Fatalf("timeouts = %d while the member's ban waits", n)
	}
	open()
	h.svc.flush()

	var got []string
	for _, c := range h.rest.Calls() {
		if c.Method == discordtest.MethodAddBan || c.Method == discordtest.MethodUpdateMember {
			got = append(got, c.Method)
		}
	}
	if want := []string{discordtest.MethodAddBan, discordtest.MethodUpdateMember}; !slices.Equal(got, want) {
		t.Errorf("member actions = %v, want %v", got, want)
	}
	cs := h.cases(t)
	if len(cs) != 2 || cs[0].Action != string(ActionBan) || cs[1].Action != string(ActionTimeout) {
		t.Errorf("cases = %+v, want the ban's then the timeout's", cs)
	}
}

// TestShutdownWithHeldBan: a ban held past Close's budget is cancelled, its hit still
// recorded, and what is queued behind it dropped. (A message still in the chain at shutdown
// having its action run by Close: cmd/kei-kun's TestModulesThroughHost.)
func TestShutdownWithHeldBan(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(1, honeypotCh, spamText)))
	waitFor(t, waiting, "the ban at the gate")
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(2, honeypotCh, spamText))) // repeat: a queued delete

	ctx := context.WithoutCancel(t.Context())
	if err := h.svc.host.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown = %v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second) // half for the ban, half for its hit row
	defer cancel()
	if err := h.svc.m.Close(ctx); err == nil {
		t.Error("Close = nil, want the queued delete dropped")
	}
	if ctx.Err() != nil {
		t.Error("Close returned after its deadline")
	}
	if n := countCalls(h.rest, discordtest.MethodAddBan); n != 0 {
		t.Errorf("bans = %d, want the held ban cancelled", n)
	}
	if hits := h.hits(t); len(hits) != 1 || hits[0].Error == nil {
		t.Errorf("hits = %+v, want the cancelled ban's", hits)
	}
	if _, detail, fields := h.svc.m.queue.health(t.Context()); field(fields, "Dropped actions") != "1" ||
		field(fields, "Dropped protected actions") != "" || detail != "dropping actions: shutdown" {
		t.Errorf("health = %q %v, want the queued delete dropped at shutdown", detail, fields)
	}
	waitFor(t, h.svc.m.queue.settled(), "idle queue")
}

// TestDeleteFloodCoalesced: a member flooding the honeypot while their ban waits takes one
// queue slot per 100 deletes, each one bulk delete, and another member is still banned.
func TestDeleteFloodCoalesced(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	waiting, open := h.gates.hold(discordtest.MethodAddBan)
	defer open()
	const flood = 300
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(1, honeypotCh, spamText)))
	waitFor(t, waiting, "the ban at the gate")
	for i := 2; i <= flood; i++ {
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(i, honeypotCh, spamText)))
	}
	const neighbour = snowflake.ID(1215000000000000099)
	h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(flood+1, neighbour, honeypotCh, spamText)))
	waitFor(t, waiting, "the neighbour's ban at the gate")

	if _, _, fields := h.svc.m.queue.health(t.Context()); field(fields, "Queued actions") != "3" ||
		field(fields, "Dropped actions") != "0" {
		t.Errorf("queue = %v, want the 3 delete batches queued, none dropped", fields)
	}
	open()
	h.svc.flush()
	got := banned(h.rest)
	slices.Sort(got)
	if want := []snowflake.ID{userID, neighbour}; !slices.Equal(got, want) {
		t.Errorf("bans = %v, want %v", got, want)
	}
	if n := deletedMessages(h.rest); n != flood-1 {
		t.Errorf("deleted = %d, want every repeat (%d)", n, flood-1)
	}
	if n := countCalls(h.rest, discordtest.MethodBulkDeleteMessages); n != 3 {
		t.Errorf("bulk deletes = %d, want one per batch", n)
	}
}

// TestDeleteAll: deletes go per channel and reason, in bulk where Discord allows it, singly for
// Reasons of test deletes that are not honeypot repeats.
const (
	spamReason  = "duplicate spam in 3 channels"
	otherReason = "duplicate spam in 4 channels"
)

// testDelete is a pending delete of message n in ch from the plain test member.
func testDelete(n int, ch snowflake.ID, reason string) pendingDelete {
	m := message(n, ch, spamText)
	return pendingDelete{
		guildID: guildID, who: sender{User: m.Author, Member: m.Member}, msg: m,
		reason: reason, honeypot: reason == honeypotReason, what: "test",
	}
}

// deleteCalls lists the deletes made, in order, as "delete ch/id" and "bulk ch/[ids]".
func deleteCalls(r *discordtest.Rest) []string {
	var got []string
	bulks := r.BulkDeletes()
	calls := r.Calls()
	for i := range calls {
		switch c := &calls[i]; c.Method {
		case discordtest.MethodDeleteMessage:
			got = append(got, fmt.Sprintf("delete %d/%d", c.ChannelID, c.MessageID))
		case discordtest.MethodBulkDeleteMessages:
			got = append(got, fmt.Sprintf("bulk %d/%v", bulks[0].ChannelID, bulks[0].MessageIDs))
			bulks = bulks[1:]
		}
	}
	return got
}

// TestDeleteAll: per channel and reason, each message once, in bulk deletes of up to 100;
// singly for one left over or one too old for a bulk delete; nothing in shadow mode.
func TestDeleteAll(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	old := testDelete(0, chanA, spamReason)
	old.msg.ID = snowflake.New(clock().Add(-15 * 24 * time.Hour))
	refs := []pendingDelete{
		testDelete(1, chanA, spamReason), old, testDelete(2, chanA, spamReason), testDelete(3, chanB, spamReason),
		testDelete(1, chanA, spamReason), testDelete(4, chanA, otherReason), testDelete(5, chanA, otherReason),
		testDelete(6, chanA, spamReason),
	}
	if err := h.svc.m.deleteAll(t.Context(), refs); err != nil {
		t.Fatal(err)
	}
	want := []string{
		fmt.Sprintf("delete %d/%d", chanA, old.msg.ID),
		fmt.Sprintf("bulk %d/%v", chanA, []snowflake.ID{messageID(1), messageID(2), messageID(6)}),
		fmt.Sprintf("delete %d/%d", chanB, messageID(3)),
		fmt.Sprintf("bulk %d/%v", chanA, []snowflake.ID{messageID(4), messageID(5)}),
	}
	if got := deleteCalls(h.rest); !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}

	h.live.set(func(s *Settings) { s.Shadow = true })
	before := len(h.rest.Calls())
	if err := h.svc.m.deleteAll(t.Context(), refs); err != nil || len(h.rest.Calls()) != before {
		t.Errorf("shadow deleteAll = %v with %d calls, want none", err, len(h.rest.Calls())-before)
	}
}

// TestDeleteAllChunks: 101 messages in one channel take a bulk delete of 100 and a single one.
func TestDeleteAllChunks(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	refs := make([]pendingDelete, 101)
	ids := make([]snowflake.ID, 100)
	for i := range refs {
		refs[i] = testDelete(i+1, chanA, spamReason)
		if i < 100 {
			ids[i] = messageID(i + 1)
		}
	}
	if err := h.svc.m.deleteAll(t.Context(), refs); err != nil {
		t.Fatal(err)
	}
	want := []string{
		fmt.Sprintf("bulk %d/%v", chanA, ids),
		fmt.Sprintf("delete %d/%d", chanA, messageID(101)),
	}
	if got := deleteCalls(h.rest); !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

// TestBulkDeleteFails: a bulk delete Discord refuses with a 4xx falls back to single deletes;
// one cut short otherwise is an error and not retried.
func TestBulkDeleteFails(t *testing.T) {
	t.Parallel()
	refs := []pendingDelete{testDelete(1, chanA, spamReason), testDelete(2, chanA, spamReason)}
	bulk := fmt.Sprintf("bulk %d/%v", chanA, []snowflake.ID{messageID(1), messageID(2)})
	tests := []struct {
		name    string
		err     error
		wantErr bool
		want    []string
	}{
		{"refused", restErr(http.StatusBadRequest), false, []string{
			bulk, fmt.Sprintf("delete %d/%d", chanA, messageID(1)), fmt.Sprintf("delete %d/%d", chanA, messageID(2)),
		}},
		{"rate limited", restErr(http.StatusTooManyRequests), true, []string{bulk}},
		{"server error", restErr(http.StatusServiceUnavailable), true, []string{bulk}},
		{"timed out", context.DeadlineExceeded, true, []string{bulk}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			h.rest.Fail(discordtest.MethodBulkDeleteMessages, tt.err)
			err := h.svc.m.deleteAll(t.Context(), refs)
			if (err != nil) != tt.wantErr {
				t.Errorf("deleteAll = %v, want error %v", err, tt.wantErr)
			}
			if got := deleteCalls(h.rest); !slices.Equal(got, tt.want) {
				t.Errorf("calls = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestDeleteAllRechecks: a batch deletes nothing of a member made exempt since (by the cache's
// roles over the message's), nor honeypot repeats once the channel is no longer the honeypot.
func TestDeleteAllRechecks(t *testing.T) {
	t.Parallel()
	refs := []pendingDelete{testDelete(1, honeypotCh, honeypotReason), testDelete(2, honeypotCh, honeypotReason)}
	tests := []struct {
		name   string
		change func(*harness)
		want   int // bulk deletes
	}{
		{"unchanged", func(*harness) {}, 1},
		{"member now exempt", func(h *harness) {
			h.client.Caches.AddMember(discord.Member{
				GuildID: guildID, User: discord.User{ID: userID, Username: username}, RoleIDs: []snowflake.ID{exemptRole},
			})
		}, 0},
		{"exempt roles changed", func(h *harness) {
			h.live.set(func(s *Settings) { s.ExemptRoles = []snowflake.ID{plainRole} })
		}, 0},
		{"honeypot moved", func(h *harness) { h.live.set(func(s *Settings) { s.HoneypotChannel = chanC }) }, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			tt.change(h)
			if err := h.svc.m.deleteAll(t.Context(), refs); err != nil {
				t.Fatal(err)
			}
			if got := deleteCalls(h.rest); len(got) != tt.want {
				t.Errorf("calls = %q, want %d", got, tt.want)
			}
		})
	}
}

// TestNoOpReleasesClaim: an action that finds, when it runs, that the settings no longer call
// for it gives its claim back, so the member's next trigger acts again.
func TestNoOpReleasesClaim(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(*Settings)
		undo   func(*Settings)
	}{
		{
			"honeypot moved",
			func(s *Settings) { s.HoneypotChannel = chanC },
			func(s *Settings) { s.HoneypotChannel = honeypotCh },
		},
		{
			"member's role made exempt",
			func(s *Settings) { s.ExemptRoles = []snowflake.ID{plainRole} },
			func(s *Settings) { s.ExemptRoles = []snowflake.ID{exemptRole} },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, baseConfig())
			// Raiders' bans fill the ban workers, so ours waits in the queue meanwhile.
			waiting, open := h.gates.hold(discordtest.MethodAddBan)
			defer open()
			for i := range maxBanActions {
				raider := snowflake.ID(1215000000000001000 + i)
				h.svc.host.OnEvent(discordtest.GuildMessage(h.client, messageFrom(i+1, raider, honeypotCh, spamText)))
				waitFor(t, waiting, "a raider's ban at the gate")
			}
			h.svc.host.OnEvent(discordtest.GuildMessage(h.client, message(10, honeypotCh, spamText)))
			h.live.set(tt.change)
			open()
			h.svc.flush()
			if got := banned(h.rest); slices.Contains(got, userID) || len(got) != maxBanActions {
				t.Fatalf("banned = %v, want only the raiders", got)
			}

			h.live.set(tt.undo)
			h.send(message(11, honeypotCh, spamText))
			if got := banned(h.rest); len(got) != maxBanActions+1 || got[maxBanActions] != userID {
				t.Errorf("banned = %v, want ours after the settings came back", got)
			}
		})
	}
}
