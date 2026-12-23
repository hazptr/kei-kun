package extindex

import (
	"errors"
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

// TestListedCodes: the code each listed package has; a tombstone, an unknown package and one of
// another repository are missing.
func TestListedCodes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), tpkg{id: "beta", name: "Beta", code: 2}))
	h.poll(0)
	h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: 6}))
	h.due()
	alpha := PackageKey{URL: testURL, Pkg: "org.example.alpha"}
	got, err := h.m.ListedCodes(h.ctx, h.m.pool, []PackageKey{
		{URL: testURL, Pkg: "org.example.beta"},
		alpha,
		{URL: testURL, Pkg: "org.example.none"},
		{URL: "https://other.example.org/index.json", Pkg: "org.example.alpha"},
	})
	if err != nil || len(got) != 1 || got[alpha] != 6 {
		t.Errorf("ListedCodes = %v, %v; want alpha at 6 alone", got, err)
	}
	if got, err = h.m.ListedCodes(h.ctx, h.m.pool, nil); err != nil || len(got) != 0 {
		t.Errorf("ListedCodes of none = %v, %v", got, err)
	}
}
