package github

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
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
// back, and a fresh one is sent.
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
