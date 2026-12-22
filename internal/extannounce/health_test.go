package extannounce

import (
	"context"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

func healthNow() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }

// TestHealth: the channels whose next post waits after a failed attempt (a problem when it is the
// channel's own, or from the third), repositories without a channel, unused routes, and what
// was dropped or came too late within the hour.
func TestHealth(t *testing.T) {
	t.Parallel()
	waiting := func(attempts int, reason string) core.Health {
		var h core.Health
		waitingHealth(&h, []chanHead{{
			channel: 5, pending: 2, head: head{Attempts: attempts, LastError: reason, NextAt: healthNow().Add(2 * time.Minute)},
		}})
		return h
	}
	lost := func(ago time.Duration) core.Health {
		m := &Module{now: healthNow}
		at := healthNow().Add(-ago)
		m.dropped.Store(&dropMark{at: at, posts: 2})
		m.expired.Store(&at)
		var h core.Health
		m.lossHealth(&h)
		return h
	}
	e := sendHarness(t, 7)
	e.set.set(Settings{Enabled: true, Routes: []Route{{URL: "https://gone.example.org/index.json", Channel: 9}}})
	e.queue(testURL, update("Alpha"))
	noChannel := e.m.Health(e.ctx)
	e.m.EnterShadow()
	e.set.set(Settings{Enabled: true, Channel: 7})
	shadow := e.m.Health(e.ctx)
	e.set.set(Settings{})
	off := e.m.Health(e.ctx)
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	healthtest.Golden(t, []healthtest.Case{
		{Name: "no channel, a route not used", Health: noChannel},
		{Name: "shadow", Health: shadow},
		{Name: "posts off", Health: off},
		{Name: "database down", Health: e.m.Health(ctx)},
		{Name: "none waiting", Health: waiting(0, "")},
		{Name: "the channel's own problem", Health: waiting(1, reasonMissingAccess)},
		{Name: "a failure of Discord's", Health: waiting(2, "HTTP 502")},
		{Name: "its third", Health: waiting(3, "HTTP 502")},
		{Name: "posts lost", Health: lost(59 * time.Minute)},
		{Name: "posts lost an hour ago", Health: lost(time.Hour)},
	})
}

// TestHealthHeld: while the extensions group is invalid every repository is held: nothing to name.
func TestHealthHeld(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	h.set.set(Settings{Enabled: true, Routes: []Route{{URL: "https://gone.example.org/index.json", Channel: 9}}})
	h.queue(testURL, update("Alpha"))
	h.invalidIndex()
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateOK || healthtest.Figure(&hl, "Unused routes") != "" {
		t.Errorf("health while the index is invalid = %s", healthtest.Text(&hl))
	}
}
