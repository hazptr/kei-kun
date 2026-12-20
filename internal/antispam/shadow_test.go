package antispam

import (
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// TestShadowNoDiscordWrite: in Shadow (ADR 0020 §1) a honeypot hit and a duplicate run make no
// change on Discord: the only calls are reads (the honeypot action's member fetch) and the
// "skipped (shadow mode)" alerts to the mod log; both hits are recorded as shadow, no case is
// opened, and the chain step passes every message.
func TestShadowNoDiscordWrite(t *testing.T) {
	t.Parallel()
	cfg := baseConfig()
	cfg.Shadow = true
	h := newHarness(t, cfg)
	const raider = 1215000000000001001
	if v, err := h.svc.m.OnMessage(t.Context(), &core.Message{
		Event: discordtest.GuildMessage(h.client, messageFrom(1, raider, honeypotCh, spamText)),
	}); err != nil || v != core.Pass {
		t.Fatalf("honeypot verdict = %v, %v; want pass", v, err)
	}
	h.send(message(2, chanA, dupText))
	h.send(message(3, chanB, dupText))
	h.send(message(4, chanC, dupText))
	h.svc.flush()

	alerts := 0
	for _, c := range h.rest.Calls() {
		switch {
		case strings.HasPrefix(c.Method, "Get"):
		case c.Method == discordtest.MethodCreateMessage && c.ChannelID == alertCh:
			alerts++
		default:
			t.Errorf("Discord write in shadow mode: %s (channel %d, user %d)", c.Method, c.ChannelID, c.UserID)
		}
	}
	if alerts != 2 {
		t.Errorf("%d mod log alerts, want 2 (honeypot, duplicates)", alerts)
	}
	hits := h.hits(t)
	for _, hit := range hits {
		if !hit.Shadow || hit.CaseID != nil {
			t.Errorf("hit %+v, want shadow without a case", hit)
		}
	}
	if len(hits) == 0 {
		t.Error("no hits recorded")
	}
}
