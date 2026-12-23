package extannounce

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// pollIndex serves testURL listing Alpha at code and polls the index once it is due, without
// running the module: a change logged while the module doesn't run.
func (h *harness) pollIndex(code int64) {
	h.t.Helper()
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: code}))
	h.clock.t = h.clock.t.Add(h.untilDue())
	if err := h.idx.Poll(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

// TestShadowWouldAnnounce: in Shadow (ADR 0020 §1) the handoff runs and each post is rendered,
// logged as would announce and deleted unsent: no Discord call, the cursor past the change, the
// count in health. With posts off it logs nothing and deletes the rows, as On does.
func TestShadowWouldAnnounce(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.m.EnterShadow()
	h.publish(6)
	if n := len(h.dc.calls); n != 0 {
		t.Fatalf("%d Discord calls in Shadow", n)
	}
	if h.outbox() != 0 || h.cursor() == 0 || !h.logs.has("INFO would announce") {
		t.Errorf("outbox %d, cursor %d, logged %v; want empty, moved, would announce", h.outbox(), h.cursor(),
			h.logs.has("INFO would announce"))
	}
	if got := h.m.Health(h.ctx); healthtest.Figure(&got, "Would announce") != "1" {
		t.Errorf("health %+v, want Would announce 1", got)
	}
	if got := h.would.Take(); len(got) != 1 || got[0].Kind != shadowlog.KindAnnouncement || got[0].Channel != 7 || got[0].Detail.Text == "" || got[0].Detail.Name == "" {
		t.Errorf("shadow log %+v", got)
	}
	// A post that would need its button or file says so.
	var logged strings.Builder
	h.m.log = slog.New(slog.NewTextHandler(&logged, nil))
	h.queue(testURL, updates(26, "en")...)
	h.poll(runEvery)
	if got := logged.String(); !strings.Contains(got, "embeds=1 partial=true") {
		t.Errorf("logged %q", got)
	}
	h.set.set(Settings{Channel: 7})
	h.publish(7)
	if len(h.dc.calls) != 0 || h.outbox() != 0 || h.m.wouldAnnounce.Load() != 2 {
		t.Errorf("posts off: %d calls, %d rows, %d would", len(h.dc.calls), h.outbox(), h.m.wouldAnnounce.Load())
	}
}

// TestResume: after a time the module didn't run, Resume deletes the unsent posts and moves the
// cursor to the change log's head, so nothing from that time is posted (ADR 0020 §4); the next
// change is.
func TestResume(t *testing.T) {
	t.Parallel()
	h := seeded(t)
	h.publish(6) // sent while On
	if len(h.dc.sent()) != 1 {
		t.Fatalf("sent %d", len(h.dc.sent()))
	}
	// A row handed off and never sent, then the module goes Off and the index moves on.
	h.pollIndex(7)
	s := h.set.Current()
	if err := h.m.handoff(h.ctx, &s); err != nil {
		t.Fatal(err)
	}
	if h.outbox() != 2 {
		t.Fatalf("outbox %d, want the sent row and the unsent one", h.outbox())
	}
	h.pollIndex(8)
	h.pollIndex(9)
	changes := h.changes()

	h.restart()
	if err := h.m.Resume(h.ctx); err != nil {
		t.Fatal(err)
	}
	if unsent := h.count(`SELECT count(*) FROM extannounce_posts WHERE sent_at IS NULL`); unsent != 0 {
		t.Errorf("%d unsent rows after Resume", unsent)
	}
	head := h.count(`SELECT max(id) FROM extindex_changes`)
	if h.cursor() != int64(head) || changes != 4 {
		t.Errorf("cursor %d, want the head %d (of %d changes)", h.cursor(), head, changes)
	}
	h.poll(runEvery)
	if len(h.dc.sent()) != 1 {
		t.Errorf("sent %d after Resume, want no old post", len(h.dc.sent()))
	}
	h.publish(10)
	if got := h.posted(); len(got) != 2 {
		t.Errorf("posted %q, want the change after Resume", got)
	}
}

// TestResumeEmpty: Resume before any change keeps the cursor at 0 and deletes nothing.
func TestResumeEmpty(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if err := h.m.Resume(h.ctx); err != nil {
		t.Fatal(err)
	}
	if h.cursor() != 0 || h.outbox() != 0 {
		t.Errorf("cursor %d, outbox %d", h.cursor(), h.outbox())
	}
}
