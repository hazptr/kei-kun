package extindex

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// TestChangeSetSince: a set's Since is when a check last found the stored packages current or made
// them so (the seed, an applied index, an unchanged one), not a failure, an invalid body or a held
// downgrade: those leave the span growing (ADR 0027 §1).
func TestChangeSetSince(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// moved ages the feed's current_at, polls, and reports whether the poll moved it.
	moved := func() bool {
		t.Helper()
		h.exec(`UPDATE extindex_feeds SET current_at = $1`, old)
		h.due()
		return h.count(`SELECT count(*) FROM extindex_feeds WHERE current_at > $1`, old) == 1
	}
	alpha := func(code int64) []byte { return v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: code}) }

	h.serve(testURL, alpha(5))
	h.poll(0)
	if h.count(`SELECT count(*) FROM extindex_feeds WHERE current_at = seeded_at`) != 1 {
		t.Error("the seed didn't set current_at")
	}
	if !moved() {
		t.Error("an unchanged index (304) didn't move current_at")
	}
	h.srv.ignoreETag = true
	if !moved() {
		t.Error("an unchanged index (200) didn't move current_at")
	}
	h.srv.ignoreETag = false
	h.srv.err[testURL] = errors.New("connection failed")
	if moved() {
		t.Error("a failure moved current_at")
	}
	delete(h.srv.err, testURL)
	h.serve(testURL, []byte("not an index"))
	if moved() {
		t.Error("an invalid body moved current_at")
	}
	if moved() {
		t.Error("the same invalid body again moved current_at")
	}
	h.serve(testURL, alpha(4))
	if moved() {
		t.Error("a held downgrade moved current_at")
	}
	if !moved() {
		t.Error("an applied index didn't move current_at")
	}
	cs, _, err := h.m.Changes(h.ctx, h.m.pool, 0, 5)
	if err != nil || len(cs) != 1 || !cs[0].Since.Equal(old) || !cs[0].At.After(cs[0].Since) {
		t.Fatalf("Changes = %+v, %v; want one set since %v", cs, err, old)
	}
	// A row from before the column spans an unknown time.
	h.exec(`UPDATE extindex_changes SET since = NULL`)
	if cs, _, err = h.m.Changes(h.ctx, h.m.pool, 0, 5); err != nil || !cs[0].Since.IsZero() {
		t.Errorf("Since of an old row = %v, %v; want zero", cs[0].Since, err)
	}
}

// TestHeadAt: the log's head as it was at a time, never below what the purge deleted.
func TestHeadAt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	for code := int64(6); code <= 8; code++ {
		h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: code}))
		h.due()
	}
	cs, _, err := h.m.Changes(h.ctx, h.m.pool, 0, 5)
	if err != nil || len(cs) != 3 {
		t.Fatalf("Changes = %+v, %v", cs, err)
	}
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i, c := range cs {
		h.exec(`UPDATE extindex_changes SET created_at = $1 WHERE id = $2`, base.Add(time.Duration(i)*time.Hour), c.ID)
	}
	at := func(d time.Duration) int64 {
		t.Helper()
		id, err := h.m.HeadAt(h.ctx, h.m.pool, base.Add(d))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, tc := range []struct {
		at   time.Duration
		want int64
	}{{-time.Minute, 0}, {0, cs[0].ID}, {90 * time.Minute, cs[1].ID}, {24 * time.Hour, cs[2].ID}} {
		if got := at(tc.at); got != tc.want {
			t.Errorf("HeadAt(%v) = %d, want %d", tc.at, got, tc.want)
		}
	}
	h.exec(`INSERT INTO extindex_state (guild_id, purged_through) VALUES ($1, $2)`, testGuild, cs[0].ID)
	if got := at(-time.Minute); got != cs[0].ID {
		t.Errorf("HeadAt before the log = %d, want the purged %d", got, cs[0].ID)
	}
}

// TestListed: which repositories list a package, and at which code; a tombstone and an unknown package
// are missing.
func TestListed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), tpkg{id: "beta", name: "Beta", code: 2}))
	h.poll(0)
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 6}))
	h.due()
	const other = "https://other.example.org/index.json"
	h.exec(`INSERT INTO extindex_feeds (guild_id, url) VALUES ($1, $2)`, testGuild, other)
	h.exec(`INSERT INTO extindex_packages OVERRIDING SYSTEM VALUE SELECT (jsonb_populate_record(p, jsonb_build_object('id', 9999, 'url', $1::text, 'code', 3))).*
		FROM extindex_packages p WHERE pkg = 'org.example.alpha'`, other)
	pkgs := []string{"org.example.alpha", "org.example.beta", "org.example.none"}
	got, err := h.m.Listed(h.ctx, h.m.pool, pkgs)
	if err != nil || len(got) != 1 || !slices.Equal(got["org.example.alpha"], []Listing{{testURL, 6}, {other, 3}}) &&
		!slices.Equal(got["org.example.alpha"], []Listing{{other, 3}, {testURL, 6}}) {
		t.Errorf("Listed = %v, %v; want alpha at 6 and 3", got, err)
	}
	if got, err = h.m.Listed(h.ctx, h.m.pool, nil); err != nil || len(got) != 0 {
		t.Errorf("Listed of none = %v, %v", got, err)
	}
}

// TestChangeSeen: a version listed before, after a rollback or a removal, is told from a new one.
func TestChangeSeen(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	alpha := func(code int64) []byte {
		return v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: code}, tpkg{id: "beta", name: "Beta", code: 1})
	}
	none := v2Body("Repo", tpkg{id: "beta", name: "Beta", code: 1})
	h.serve(testURL, alpha(9))
	h.poll(0)
	for _, body := range [][]byte{alpha(8), alpha(9), alpha(10), none, alpha(10), none, alpha(11)} {
		h.serve(testURL, body)
		h.due()
		h.due() // a downgrade is held for one poll
	}
	cs, _, err := h.m.Changes(h.ctx, h.m.pool, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(cs))
	for i := range cs {
		c := &cs[i].Changes[0]
		got = append(got, fmt.Sprintf("%s %d %v", c.Kind, c.New.Code, c.Seen))
	}
	want := []string{"updated 8 true", "updated 9 true", "updated 10 false", "removed 0 false", "readded 10 true", "removed 0 false", "readded 11 false"}
	if !slices.Equal(got, want) {
		t.Errorf("changes = %q, want %q", got, want)
	}
}
