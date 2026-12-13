package github

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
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
		m := New(core.Fixed(s), nil, testGuild, nil, "tok", nil,
			Discord{Shared: core.Fixed(core.Shared{}), REST: rest, Caches: c.Caches, Global: g}, time.Now,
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
