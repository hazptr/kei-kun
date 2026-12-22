package github

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extissues"
)

// clockGlobal is restlimit.Limiter's pending reset on the harness's clock.
type clockGlobal struct {
	clk   *clock
	until time.Time
}

func (g *clockGlobal) Until() time.Time {
	if !g.until.After(g.clk.now()) {
		return time.Time{}
	}
	return g.until
}

// TestReferencesGlobalPause: a pending global reset holds the replies queued (health paused);
// once it has passed, a reply queued longer than replyMaxAge is skipped with its limits given
// back, and a fresh one is sent. Since G3a the queue expires the stale reply (Expired 1; here
// when the next enqueue wakes the workers) rather than the reply skipping itself.
func TestReferencesGlobalPause(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	g := &clockGlobal{clk: h.clk, until: h.clk.now().Add(2 * time.Minute)}
	h.m.queue = actionq.New(replyConfig(g), h.clk.now, slog.New(slog.DiscardHandler))
	h.start()
	h.step(1, refsA, member, "#1")
	state, detail, fields := h.m.queue.Health(h.ctx)
	if state != core.StateDegraded || !strings.HasPrefix(detail, "paused: global rate limit until ") ||
		pauseField(fields, "Queued actions") != "1" {
		t.Fatalf("health = %v %q %v, want paused with the reply queued", state, detail, fields)
	}
	// The workers' timer runs on the real clock: the next reply's enqueue wakes them instead.
	h.clk.add(2*time.Minute + time.Second)
	h.step(2, refsB, member, "#2")
	h.settle()
	if got := h.replies(refsA); len(got) != 0 {
		t.Errorf("stale replies = %v, want none", got)
	}
	if got := h.replies(refsB); !slices.EqualFunc(got, [][]string{{"#2"}}, slices.Equal) {
		t.Errorf("fresh replies = %v, want #2", got)
	}
	if !h.m.replies.ready(refsA, h.clk.now()) {
		t.Error("the skipped reply kept its channel's slot")
	}
	if got := h.m.queue.Stats().Expired; got != 1 {
		t.Errorf("expired = %d, want the stale reply", got)
	}
}

// TestReferencesExpireWhilePaused: a reply held by a 10-minute global reset is expired at its
// minute, not when the reset passes: never sent, its limits given back through its Drop, its
// slot and bytes freed, health showing Expired actions.
func TestReferencesExpireWhilePaused(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := DefaultSettings()
		s.Repositories = []Repository{{Repo: appRepo, Match: MatchOn}}
		s.References, s.ReferenceChannels = true, []snowflake.ID{refsA}
		rest := &discordtest.Rest{}
		c := discordtest.Client(rest)
		g := &bubbleGlobal{until: time.Now().Add(10 * time.Minute)} // set before the workers read it
		m := New(core.Fixed(s), nil, testGuild, nil, "tok", nil, extissues.New(),
			Discord{Access: testAccess(t), REST: rest, Caches: c.Caches, Global: g}, nil, time.Now,
			slog.New(slog.DiscardHandler))
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { _ = m.queue.Job().Run(ctx); close(done) }()
		defer func() {
			cancel()
			<-done
			if err := m.Drain(context.WithoutCancel(t.Context())); err != nil {
				t.Error(err)
			}
		}()
		now := time.Now()
		refs, ok := m.limits.admit(refsA, member, []refKey{{appRepo, 1}}, false, now, &m.replies)
		if !ok {
			t.Fatal("limits refused the reply")
		}
		m.queueReply(ctx, &refJob{channel: refsA, message: 1, refs: refs, at: now})
		time.Sleep(replyMaxAge - time.Second)
		synctest.Wait()
		if !refHeld(m) || m.queue.Stats().Expired != 0 {
			t.Fatal("the reply was given back before its minute")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if st := m.queue.Stats(); st.Expired != 1 || st.Bytes != 0 || refHeld(m) {
			t.Errorf("stats %+v, reference held %v; want the reply expired, its limits given back", st, refHeld(m))
		}
		if _, _, fields := m.queue.Health(t.Context()); pauseField(fields, "Expired actions") != "1" ||
			pauseField(fields, "Queued actions") != "0" {
			t.Errorf("fields = %v, want 1 expired, nothing queued", fields)
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if got := rest.Created(); len(got) != 0 {
			t.Errorf("sent %+v after the reset, want nothing", got)
		}
	})
}

// refHeld reports whether the per-reference entry of appRepo#1 in refsA is counted (it lasts 10
// minutes, past the reply's).
func refHeld(m *Module) bool {
	m.limits.mu.Lock()
	defer m.limits.mu.Unlock()
	_, held := m.limits.refs[chanRef{refsA, refKey{appRepo, 1}}]
	return held
}

// bubbleGlobal is restlimit.Limiter's pending reset on a synctest bubble's clock.
type bubbleGlobal struct{ until time.Time }

func (g *bubbleGlobal) Until() time.Time {
	if !g.until.After(time.Now()) {
		return time.Time{}
	}
	return g.until
}

// btoi is 1 for true, 0 for false.
func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// pauseField is the value of the health field named name, "" if absent.
func pauseField(fields []core.Field, name string) string {
	for _, f := range fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// TestReferencesSendPause: 5 sends failing with a 5xx pause the send route; a reply queued then
// waits (health Degraded, Paused routes), makes no GitHub lookup and expires at its minute, its
// limits given back; the next reply probes, its send succeeds and the route resumes.
func TestReferencesSendPause(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	var failing atomic.Bool
	failing.Store(true)
	h.rest.FailWhere(discordtest.MethodCreateMessage, restErr(http.StatusInternalServerError, 0, ""),
		func(discordtest.Call) bool { return failing.Load() })
	for i := range snowflake.ID(replyPause().After) {
		h.post(i+1, refsA, member, "#1") // each failed send gives the limits back
	}
	if st := h.m.queue.Stats().Routes[routeSend]; st.State != "open" || st.Failures != int64(replyPause().After) {
		t.Fatalf("send route = %+v, want open after %d failures", st, replyPause().After)
	}
	lookups := len(h.gh.requests())
	h.step(10, refsB, member, "#9") // past the index: a live lookup if it ran
	state, detail, fields := h.m.queue.Health(h.ctx)
	if state != core.StateDegraded || !strings.HasPrefix(detail, "paused: send failing, 1 held, next try ") ||
		!strings.HasPrefix(pauseField(fields, "Paused routes"), "send until ") || pauseField(fields, "Queued actions") != "1" {
		t.Errorf("health = %v %q %v, want the reply held by send", state, detail, fields)
	}
	h.clk.add(replyMaxAge)
	failing.Store(false)
	h.step(11, refsC, member, "#2") // wakes the workers: the held reply expires, this one probes
	h.settle()
	if got := h.replies(refsB); len(got) != 0 {
		t.Errorf("held reply sent %v, want it expired", got)
	}
	if got := h.replies(refsC); !slices.EqualFunc(got, [][]string{{"#2"}}, slices.Equal) {
		t.Errorf("probe replies = %v, want #2", got)
	}
	if got := len(h.gh.requests()); got != lookups {
		t.Errorf("%d GitHub requests while the reply was held, want none", got-lookups)
	}
	if st := h.m.queue.Stats(); st.Expired != 1 || st.Routes[routeSend].State != "closed" {
		t.Errorf("stats = %+v, want the held reply expired and send closed", st)
	}
	if !h.m.replies.ready(refsB, h.clk.now()) {
		t.Error("the expired reply kept its channel's slot")
	}
}

// TestReferencesLookupFailuresDontPause: GitHub lookups failing, however many, observe nothing:
// the send route never pauses.
func TestReferencesLookupFailuresDontPause(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	before := len(h.gh.requests())
	for i := range 2 * replyPause().After {
		n := 20 + i // past the index: the live lookup, failing
		h.gh.setFail("/repositories/5/issues/"+strconv.Itoa(n), http.StatusInternalServerError)
		h.post(snowflake.ID(i+1), refsA, member, "#"+strconv.Itoa(n))
		h.clk.add(showEvery)
	}
	if got := h.rest.Created(); len(got) != 0 || len(h.gh.requests())-before < 2*replyPause().After {
		t.Fatalf("sent %d replies after %d lookups, want a failed lookup each and nothing sent", len(got),
			len(h.gh.requests())-before)
	}
	if st := h.m.queue.Stats().Routes; len(st) != 0 {
		t.Errorf("routes = %+v, want nothing observed", st)
	}
	if state, detail, fields := h.m.queue.Health(h.ctx); pauseField(fields, "Paused routes") != "none" ||
		strings.HasPrefix(detail, "paused") {
		t.Errorf("health = %v %q %v, want no route paused", state, detail, fields)
	}
}

// TestReplyPauseConfig: the send route pauses after 5 transient failures in a row within a
// minute of each other, for 5 s at first and a minute at most (ADR 0014 G3).
func TestReplyPauseConfig(t *testing.T) {
	t.Parallel()
	want := actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute}
	if got := replyConfig(nil).Pause; got != want {
		t.Errorf("pause = %+v, want %+v", got, want)
	}
}

// TestReferencesRetryObserved: both sends of a reply are observed under send: the first, which
// Discord refuses because the member's message is gone (an answer, resetting the run), and the
// retry without the reference, whose 5xx counts as a failure. Since each refusal resets the
// run, such replies never pause the route on their own.
func TestReferencesRetryObserved(t *testing.T) {
	t.Parallel()
	h := newRefsHarness(t)
	h.start()
	gone := restErr(http.StatusBadRequest, 50035, // invalid form body
		`{"message_reference":{"_errors":[{"code":"MESSAGE_REFERENCE_UNKNOWN_MESSAGE"}]}}`)
	h.rest.FailWhere(discordtest.MethodCreateMessage, gone, func(c discordtest.Call) bool { return c.Message.MessageReference != nil })
	h.rest.Fail(discordtest.MethodCreateMessage, restErr(http.StatusInternalServerError, 0, ""))
	for i := range snowflake.ID(replyPause().After) {
		h.post(i+1, refsA, member, "#1")
	}
	st := h.m.queue.Stats().Routes[routeSend]
	if n := int64(replyPause().After); st.Answers != n || st.Failures != n || st.State != "closed" || st.Run != 1 {
		t.Errorf("send route = %+v, want %d answers and %d failures, closed with run 1", st, n, n)
	}
}

// TestHintsHeldWhileSendPaused: a hint queued while the send route is open is held, not sent;
// a shutdown then drops it, giving back its limits.
func TestHintsHeldWhileSendPaused(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	ctx, cancel := context.WithCancel(h.ctx)
	go func() { _ = h.m.queue.Job().Run(ctx) }()
	defer cancel()
	h.m.queue.Enqueue(h.ctx, actionq.Item{Key: 1, Name: "fails", Run: func(ctx context.Context) error {
		for range replyPause().After {
			actionq.Observe(ctx, routeSend, restErr(http.StatusBadGateway, 0, ""))
		}
		return nil
	}})
	select {
	case <-h.m.queue.Settled():
	case <-time.After(30 * time.Second):
		t.Fatal("the queue never settled")
	}
	if got := h.m.queue.Stats().Routes[routeSend].State; got != "open" {
		t.Fatalf("send route %s, want open", got)
	}
	h.step(hintMsg(1, hintChan, member, "Example Scans is broken"))
	if _, _, fields := h.m.queue.Health(h.ctx); pauseField(fields, "Queued actions") != "1" {
		t.Errorf("fields = %v, want the hint queued", fields)
	}
	err := h.m.queue.Drain(context.WithoutCancel(h.ctx))
	if err == nil || err.Error() != "routes paused (send); 1 actions dropped" {
		t.Errorf("drain = %v, want the held hint dropped", err)
	}
	if got := h.rest.Created(); len(got) != 0 {
		t.Errorf("sent %d messages, want none", len(got))
	}
	if got := h.m.hintLimits.mayAdmit(hintChan, member, []string{scansPkg}, false, h.clk.now()); len(got) != 1 {
		t.Error("the dropped hint kept its limits")
	}
}
