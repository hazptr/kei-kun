package extindex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	in := make([]string, 0, 2)
	for _, l := range got["org.example.alpha"] {
		in = append(in, fmt.Sprintf("%s %d %s", l.URL, l.Code, l.Version))
	}
	slices.Sort(in)
	version := h.packages(testURL)["org.example.alpha"].Version // the copied row's too
	if want := []string{other + " 3 " + version, testURL + " 6 " + version}; err != nil || len(got) != 1 || version == "" || !slices.Equal(in, want) {
		t.Errorf("Listed = %v, %v; want alpha at 6 and 3", got, err)
	}
	if got, err = h.m.Listed(h.ctx, h.m.pool, nil); err != nil || len(got) != 0 {
		t.Errorf("Listed of none = %v, %v", got, err)
	}
}

// TestListedAt: a listing says when its version came out: between the check before it and the one that
// found it. Nothing for one listed since the seed, and only a version never listed before counts: not a
// rollback, its undoing, a package listed again as it was, or a change of anything else.
func TestListedAt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	current := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	alpha := func(code int64, name string) []byte {
		return v2Body("Repo", tpkg{id: "alpha", name: name, code: code}, tpkg{id: "beta", name: "Beta", code: 1})
	}
	none := v2Body("Repo", tpkg{id: "beta", name: "Beta", code: 1})
	listing := func(pkg string) Listing {
		t.Helper()
		got, err := h.m.Listed(h.ctx, h.m.pool, []string{pkg})
		if err != nil || len(got[pkg]) != 1 {
			t.Fatalf("Listed(%s) = %v, %v", pkg, got, err)
		}
		return got[pkg][0]
	}
	// serve publishes body, the index last known to be current at current.
	serve := func(body []byte) {
		t.Helper()
		current = current.Add(time.Hour)
		h.exec(`UPDATE extindex_feeds SET current_at = $1`, current)
		h.serve(testURL, body)
		h.due()
		h.due() // a downgrade is held for one poll
	}
	h.serve(testURL, alpha(5, "Alpha"))
	h.poll(0)
	seeded := listing("org.example.alpha")
	if l := seeded; !l.At.IsZero() || l.Added.IsZero() {
		t.Errorf("since the seed = %+v, want no version time and a listed one", l)
	}
	serve(alpha(6, "Alpha"))
	out := listing("org.example.alpha")
	if !out.Since.Equal(current) || !out.At.After(out.Since) || !out.Added.Equal(seeded.Added) {
		t.Errorf("updated = %+v, want since %v", out, current)
	}
	serve(alpha(6, "Alpha Two"))
	if l := listing("org.example.alpha"); l != out {
		t.Errorf("renamed = %+v, want %+v", l, out)
	}
	serve(alpha(5, "Alpha"))
	if l := listing("org.example.alpha"); l.Code != 5 || !l.At.IsZero() || !l.Since.IsZero() {
		t.Errorf("rolled back = %+v, want no time", l)
	}
	serve(alpha(6, "Alpha"))
	if l := listing("org.example.alpha"); l != out {
		t.Errorf("restored = %+v, want %+v", l, out)
	}
	serve(none)
	serve(alpha(6, "Alpha"))
	if l := listing("org.example.alpha"); l != out {
		t.Errorf("listed again = %+v, want %+v", l, out)
	}
	serve(alpha(7, "Alpha"))
	if l := listing("org.example.alpha"); !l.Since.Equal(current) || !l.At.After(out.At) {
		t.Errorf("updated again = %+v, want since %v", l, current)
	}
	serve(v2Body("Repo", tpkg{id: "beta", name: "Beta", code: 1}, tpkg{id: "gamma", name: "Gamma", code: 1}))
	gamma := func(code int64) []byte {
		return v2Body("Repo", tpkg{id: "beta", name: "Beta", code: 1}, tpkg{id: "gamma", name: "Gamma", code: code})
	}
	added := listing("org.example.gamma")
	if !added.Since.Equal(current) || added.At.IsZero() || !added.Added.Equal(added.At) {
		t.Errorf("new = %+v, want since %v and first listed then", added, current)
	}
	for _, body := range [][]byte{gamma(2), v2Body("Repo", tpkg{id: "beta", name: "Beta", code: 1}), gamma(3)} {
		serve(body)
	}
	if l := listing("org.example.gamma"); !l.At.After(added.At) || !l.Added.Equal(added.Added) {
		t.Errorf("new, updated and listed again = %+v, want first listed at %v", l, added.Added)
	}
	serve(v2Body("Repo", tpkg{id: "beta", name: "Beta", code: 1}, tpkg{id: "delta", name: "Gamma", code: 4}))
	if l := listing("org.example.delta"); !l.Added.After(added.Added) {
		t.Errorf("under a new package name = %+v, want a new one", l)
	}
}

// TestTopAtMigration: what is stored gets its time from version_at and its span from the change set of
// that poll, when it is still logged; a seeded or rolled back package gets none, nor one listed again as it
// was. A package's own time is that of the set that added it or gave it its package name.
func TestTopAtMigration(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("../db/migrations/*_extindex_top_at.sql")
	if err != nil || len(files) != 1 {
		t.Fatalf("migration files = %v, %v", files, err)
	}
	src, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(src), "-- +goose Down")
	if !ok {
		t.Fatal("no Down")
	}
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), tpkg{id: "beta", name: "Beta", code: 2}, tpkg{id: "delta", name: "Delta", code: 2}, tpkg{id: "gamma", name: "Gamma", code: 2},
		tpkg{id: "epsilon", name: "Epsilon", code: 2}))
	h.poll(0)
	h.exec(down)
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	h.exec(`UPDATE extindex_packages SET version_at = $1 WHERE pkg = 'org.example.alpha'`, at)
	h.exec(`UPDATE extindex_packages SET version_at = $1 WHERE pkg = 'org.example.beta'`, at.Add(-time.Hour))
	h.exec(`UPDATE extindex_packages SET version_at = $1, top_code = 9 WHERE pkg = 'org.example.gamma'`, at)
	h.exec(`UPDATE extindex_packages SET version_at = $1 WHERE pkg = 'org.example.epsilon'`, at)
	for _, c := range []struct {
		after time.Duration
		diff  string
	}{
		{-5 * time.Hour, `{"changes": [{"kind": "added", "new": {"pkg": "org.example.alpha"}}, {"kind": "removed", "old": {"pkg": "org.example.beta"}}]}`},
		{-4 * time.Hour, `{"changes": [{"kind": "renamed", "old": {"pkg": "org.example.old"}, "new": {"pkg": "org.example.beta"}},
			{"kind": "renamed", "seen": true, "old": {"pkg": "org.example.old"}, "new": {"pkg": "org.example.gamma"}}]}`},
		{2 * time.Second, `{"changes": [{"kind": "updated", "new": {"pkg": "org.example.alpha"}}, {"kind": "readded", "seen": true, "new": {"pkg": "org.example.epsilon"}}]}`},
		{time.Hour, `{"changes": null}`},
	} {
		h.exec(`INSERT INTO extindex_changes (guild_id, url, created_at, since, diff) VALUES ($1, $2, $3, $4, $5::text::jsonb)`,
			testGuild, testURL, at.Add(c.after), at.Add(c.after-5*time.Minute), c.diff)
	}
	h.exec(`UPDATE extindex_feeds SET seeded_at = now() - interval '60 days'`)
	h.exec(up)
	var week time.Time // before the change log's first
	if err = h.m.pool.QueryRow(h.ctx, `SELECT first_at FROM extindex_packages WHERE pkg = 'org.example.delta'`).Scan(&week); err != nil {
		t.Fatal(err)
	}
	if ago := time.Since(week); ago < 7*24*time.Hour || ago > 7*24*time.Hour+time.Hour {
		t.Errorf("read 60 days ago: first_at %v ago, want 7 days", ago)
	}
	got, err := h.m.Listed(h.ctx, h.m.pool, []string{"org.example.alpha", "org.example.beta", "org.example.gamma", "org.example.delta", "org.example.epsilon"})
	if err != nil {
		t.Fatal(err)
	}
	for pkg, want := range map[string][3]time.Time{
		"org.example.alpha": {at, at.Add(2*time.Second - 5*time.Minute), at.Add(-5 * time.Hour)},
		"org.example.beta":  {at.Add(-time.Hour), {}, at.Add(-4 * time.Hour)},
		"org.example.gamma": {2: week}, "org.example.delta": {2: week}, "org.example.epsilon": {2: week},
	} {
		if l := got[pkg]; len(l) != 1 || !l[0].At.Equal(want[0]) || !l[0].Since.Equal(want[1]) || !l[0].Added.Equal(want[2]) {
			t.Errorf("%s = %+v, want %v", pkg, l, want)
		}
	}

	// A repository read since: nothing is known from before.
	h.exec(down)
	h.exec(`UPDATE extindex_feeds SET seeded_at = now() - interval '2 days'`)
	h.exec(up)
	var fresh bool
	if err = h.m.pool.QueryRow(h.ctx, `SELECT p.first_at = f.seeded_at FROM extindex_packages p JOIN extindex_feeds f USING (guild_id, url)
		WHERE p.pkg = 'org.example.delta'`).Scan(&fresh); err != nil || !fresh {
		t.Errorf("read 2 days ago: first_at = seeded_at is %v, %v", fresh, err)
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
