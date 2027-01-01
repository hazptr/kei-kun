package extindex

import (
	"bytes"
	"context"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

func (h *harness) repository(url string) (Repo, time.Time, RepoState) {
	h.t.Helper()
	r, at, state, err := h.m.Repository(h.ctx, h.m.pool, url)
	if err != nil {
		h.t.Fatal(err)
	}
	return r, at, state
}

// Repository's three states (ADR 0017 §3): Unknown while the group is invalid, before the seed
// and before the poll that sees a removal; Present once configured and seeded; Removed once no
// longer configured and its feed deleted.
func TestRepositoryStates(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.set.Current()
	s.Repositories[0].Link, s.Repositories[0].PageURL = LinkPage, "https://x.example/{pkg}"
	h.set.Set(s)
	if _, _, st := h.repository(testURL); st != RepoUnknown {
		t.Errorf("configured, no feed yet: %v", st)
	}
	h.srv.err[testURL] = &StatusError{Code: 503}
	h.poll(0)
	if _, _, st := h.repository(testURL); st != RepoUnknown {
		t.Errorf("before the seed: %v", st)
	}
	delete(h.srv.err, testURL)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.due()
	r, seeded, st := h.repository("HTTPS://Repo.Example.org/index.json")
	want := Repo{Name: "Repo", URL: testURL, Link: LinkPage, PageURL: "https://x.example/{pkg}"}
	if st != RepoPresent || r != want || seeded.IsZero() || !seeded.Equal(*h.feed(testURL).SeededAt) {
		t.Errorf("seeded: %+v, %v, %v", r, seeded, st)
	}
	h.invalid()
	if _, _, st := h.repository(testURL); st != RepoUnknown {
		t.Errorf("while invalid: %v", st)
	}
	h.restart()
	s.Repositories = nil
	h.set.Set(s)
	if _, _, st := h.repository(testURL); st != RepoUnknown {
		t.Errorf("before the poll that sees the removal: %v", st)
	}
	h.poll(time.Second)
	if _, _, st := h.repository(testURL); st != RepoRemoved {
		t.Errorf("after it: %v", st)
	}
	if _, _, st := h.repository("http://repo.example.org/index.json"); st != RepoUnknown {
		t.Errorf("an invalid URL: %v", st)
	}
}

// seeded_at and the change log's created_at come from the database's clock, not the service's
// (ADR 0017 §5): the harness's clock is days behind the database's.
func TestOneClock(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3()))
	h.due()
	if n := h.count(`SELECT count(*) FROM extindex_feeds WHERE seeded_at > now() - interval '1 minute' AND seeded_at <= now()`); n != 1 {
		t.Errorf("seeded_at not from the database's clock: %v", h.feed(testURL).SeededAt)
	}
	if n := h.count(`SELECT count(*) FROM extindex_changes c JOIN extindex_feeds f USING (guild_id, url)
		WHERE c.created_at > now() - interval '1 minute' AND c.created_at >= f.seeded_at`); n != 1 {
		t.Errorf("created_at not from the database's clock")
	}
	// A later poll keeps it.
	before := *h.feed(testURL).SeededAt
	h.due()
	if got := *h.feed(testURL).SeededAt; !got.Equal(before) {
		t.Errorf("seeded_at moved from %v to %v", before, got)
	}
}

// Changes returns the change sets after a cursor in ID order, limited, with the change's time;
// purged past the cursor once a purge has deleted rows after it.
func TestChanges(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	for code := int64(6); code <= 8; code++ {
		h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: code}))
		h.due()
	}
	cs, purged, err := h.m.Changes(h.ctx, h.m.pool, 0, 2)
	if err != nil || purged != 0 || len(cs) != 2 || cs[0].ID >= cs[1].ID || cs[0].URL != testURL ||
		kinds(cs[0].Changes) != "updated alpha" || cs[0].Changes[0].New.Code != 6 || cs[0].At.IsZero() {
		t.Fatalf("Changes(0, 2) = %+v, %d, %v", cs, purged, err)
	}
	rest, _, err := h.m.Changes(h.ctx, h.m.pool, cs[1].ID, 5)
	if err != nil || len(rest) != 1 || rest[0].Changes[0].New.Code != 8 {
		t.Fatalf("Changes after %d = %+v, %v", cs[1].ID, rest, err)
	}
	// The first two pass the 7 days and the daily purge deletes them.
	h.exec(`UPDATE extindex_changes SET created_at = now() - interval '8 days' WHERE id <= $1`, cs[1].ID)
	h.poll(purgeEvery)
	for _, tc := range []struct {
		after int64
		n     int
	}{{0, 1}, {cs[0].ID, 1}, {cs[1].ID, 1}, {rest[0].ID, 0}} {
		got, purged, err := h.m.Changes(h.ctx, h.m.pool, tc.after, 5)
		if err != nil || purged != cs[1].ID || len(got) != tc.n {
			t.Errorf("Changes after %d = %d sets, purged %d, %v; want %d, %d", tc.after, len(got), purged, err, tc.n, cs[1].ID)
		}
	}
}

// purgeAfterFirst is a db.DBTX that runs purge once its first statement has been read to the
// end: a purge committed between Changes' two reads.
type purgeAfterFirst struct {
	db.DBTX
	purge func()
	done  bool
}

func (p *purgeAfterFirst) after() {
	if !p.done {
		p.done = true
		p.purge()
	}
}

func (p *purgeAfterFirst) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows, err := p.DBTX.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return &purgeRows{Rows: rows, p: p}, nil
}

func (p *purgeAfterFirst) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return purgeRow{row: p.DBTX.QueryRow(ctx, sql, args...), p: p}
}

type purgeRows struct {
	pgx.Rows
	p *purgeAfterFirst
}

func (r *purgeRows) Close() {
	r.Rows.Close()
	r.p.after()
}

type purgeRow struct {
	row pgx.Row
	p   *purgeAfterFirst
}

func (r purgeRow) Scan(dest ...any) error {
	err := r.row.Scan(dest...)
	r.p.after()
	return err
}

// A purge committed between Changes' reads of the rows and of the purged ID still shows: the
// rows read are the ones from before it, and purged covers the rows it deleted, so the consumer
// sees the expiry rather than a gap.
func TestChangesPurgeRace(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5()))
	h.poll(0)
	for code := int64(6); code <= 7; code++ {
		h.serve(testURL, v2Body("Repo", tpkg{id: "alpha", name: "Alpha", code: code}))
		h.due()
	}
	before, _, err := h.m.Changes(h.ctx, h.m.pool, 0, 5)
	if err != nil || len(before) != 2 {
		t.Fatalf("Changes = %+v, %v", before, err)
	}
	h.exec(`UPDATE extindex_changes SET created_at = now() - interval '8 days' WHERE id = $1`, before[0].ID)
	q := &purgeAfterFirst{DBTX: h.m.pool, purge: func() {
		if perr := purgeChanges(h.ctx, h.m.pool, testGuild, changeTTL); perr != nil {
			t.Error(perr)
		}
	}}
	cs, purged, err := h.m.Changes(h.ctx, q, 0, 5)
	if err != nil || !q.done {
		t.Fatalf("Changes = %v, purged during it %v", err, q.done)
	}
	if len(cs) != 2 || purged != before[0].ID {
		t.Errorf("Changes over a purge = %d sets, purged %d; want 2, %d", len(cs), purged, before[0].ID)
	}
}

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.m.pool.Exec(h.ctx, sql, args...); err != nil {
		h.t.Fatal(err)
	}
}

// While the group is invalid the poll deletes no feed and fetches nothing, and the reads serve
// every stored feed, without link settings, safe packages only.
func TestInvalidServesStored(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), tpkg{id: "night", name: "Night", code: 1, nsfw: true}))
	h.poll(0)
	h.invalid()
	fetches := len(h.srv.fetched)
	h.poll(time.Hour)
	if h.feedCount() != 1 || len(h.srv.fetched) != fetches {
		t.Fatalf("while invalid: %d feeds, %d fetches", h.feedCount(), len(h.srv.fetched)-fetches)
	}
	if n, valid := h.m.Configured(); n != 0 || valid {
		t.Errorf("Configured = %d, %v", n, valid)
	}
	filter := h.m.Filter()
	found, err := h.m.Search(h.ctx, h.m.pool, SearchQuery{Filter: filter, Limit: 25})
	if err != nil || len(found) != 1 || found[0].Package.Pkg != "org.example.alpha" ||
		found[0].Repo != (Repo{Name: "Repo", URL: testURL, Link: LinkNone}) {
		t.Errorf("Search = %+v, %v", found, err)
	}
	exact, err := h.m.Exact(h.ctx, h.m.pool, ExactQuery{Text: "alpha", Filter: filter, Limit: 10})
	if err != nil || len(exact) != 1 {
		t.Errorf("Exact = %+v, %v", exact, err)
	}
	exts, _, err := h.m.Extensions(h.ctx)
	if err != nil || len(exts) != 2 {
		t.Errorf("Extensions = %+v, %v", exts, err)
	}
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateDown || len(hl.Problems) != 1 {
		t.Errorf("health = %+v", hl)
	}
}

// Close finds listed names spelled nearly as what is typed, the closest first, and none the display filter hides.
func TestClose(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.serve(testURL, v2Body("Repo", tpkg{id: "soft", name: "Exemplaria", code: 1}, tpkg{id: "softer", name: "Exempla Rias", code: 1},
		tpkg{id: "gone", name: "Vanishing", code: 1}, tpkg{id: "night", name: "Nightfall", code: 1, nsfw: true}))
	h.poll(0)
	h.serve(testURL, v2Body("Repo", tpkg{id: "soft", name: "Exemplaria", code: 1}, tpkg{id: "softer", name: "Exempla Rias", code: 1},
		tpkg{id: "night", name: "Nightfall", code: 1, nsfw: true}))
	h.poll(time.Hour)
	safe := Filter{Content: ContentSafeOnly}
	for _, tt := range []struct {
		name   string
		texts  []string
		filter Filter
		limit  int
		want   []string
	}{
		{"a letter less", []string{"exemplria"}, safe, 9, []string{"soft"}},
		{"with a space", []string{"exempla ria"}, safe, 9, []string{"soft", "softer"}},
		{"the closest of them", []string{"exempla ria"}, safe, 1, []string{"soft"}},
		{"one of two", []string{"zzz", "exemplria"}, safe, 9, []string{"soft"}},
		{"another word", []string{"something"}, safe, 9, nil},
		{"removed", []string{"vanishng"}, safe, 9, nil},
		{"hidden", []string{"nightfal"}, safe, 9, nil},
		{"not hidden", []string{"nightfal"}, Filter{Content: ContentAll}, 9, []string{"night"}},
		{"no word", []string{"", "!!!"}, safe, 9, nil},
		{"nothing", nil, safe, 9, nil},
	} {
		found, err := h.m.Close(h.ctx, h.m.pool, CloseQuery{Texts: tt.texts, Filter: tt.filter, Limit: tt.limit})
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(found))
		for i := range found {
			got = append(got, strings.TrimPrefix(found[i].Package.Pkg, "org.example."))
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// A change set carries how many packages its repository lists once applied: through additions,
// removals, a re-add, a rename and an entry kept because its code doesn't parse, whatever the
// filters. A row logged before it was counted reads as 0.
func TestChangesListed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	s := h.set.Current()
	s.Content, s.Languages = ContentSafeOnly, "xx"
	h.set.Set(s)
	night := tpkg{id: "night", name: "Night", code: 1, nsfw: true}
	old := tpkg{id: "old", name: "Old", code: 1, source: 77}
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), pkgBeta3(), night, old))
	h.poll(0)
	h.serve(testURL, v2Body("Repo", pkgAlpha5(), night, old)) // Beta removed
	h.due()
	unparsed := tpkg{id: "alpha", name: "Alpha", code: 987654}
	body := v2Body("Repo", unparsed, pkgBeta3(), night, tpkg{id: "new", name: "New", code: 2, source: 77},
		tpkg{id: "gamma", name: "Gamma", code: 1}, tpkg{id: "delta", name: "Delta", code: 1})
	h.serve(testURL, bytes.ReplaceAll(body, []byte("\"987654\""), []byte(`"x"`)))
	h.due()
	cs, _, err := h.m.Changes(h.ctx, h.m.pool, 0, 5)
	if err != nil || len(cs) != 2 {
		t.Fatalf("Changes = %+v, %v", cs, err)
	}
	if got := kinds(cs[1].Changes); got != "added delta, added gamma, readded beta, renamed new" {
		t.Fatalf("changes = %s", got)
	}
	listed := h.count(`SELECT count(*) FROM extindex_packages WHERE removed_at IS NULL`)
	if cs[0].Listed != 3 || cs[1].Listed != 6 || listed != 6 {
		t.Errorf("listed %d then %d, %d stored; want 3, 6, 6", cs[0].Listed, cs[1].Listed, listed)
	}
	h.exec(`UPDATE extindex_changes SET diff = diff - 'listed'`)
	if cs, _, err = h.m.Changes(h.ctx, h.m.pool, 0, 5); err != nil || cs[1].Listed != 0 || len(cs[1].Changes) != 4 {
		t.Errorf("without listed: %+v, %v", cs, err)
	}
}

// Configured counts the configured repositories; no repositories is valid and empty.
func TestConfigured(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if n, valid := h.m.Configured(); n != 1 || !valid {
		t.Errorf("Configured = %d, %v", n, valid)
	}
	s := h.set.Current()
	s.Repositories = nil
	h.set.Set(s)
	if n, valid := h.m.Configured(); n != 0 || !valid {
		t.Errorf("Configured = %d, %v", n, valid)
	}
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateOK || healthtest.Figure(&hl, "Repositories") != "0" {
		t.Errorf("health = %+v", hl)
	}
}

// The change log has one writer (ADR 0017 §5): insertChange is reached only from Poll,
// which serialises polls. A second caller (a refresh command beside the poll) must take the same
// lock or the handoff must stop relying on ID order; this test names the chain so that change
// is deliberate.
func TestChangeLogSingleWriter(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string][]string{} // function → the package's functions it calls
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := goparser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					switch c := x.Fun.(type) {
					case *ast.Ident:
						calls[fn.Name.Name] = append(calls[fn.Name.Name], c.Name)
					case *ast.SelectorExpr:
						calls[fn.Name.Name] = append(calls[fn.Name.Name], c.Sel.Name)
					}
				case *ast.SelectorExpr: // a method value, as core.Every(…, s.Poll) passes one
					calls[fn.Name.Name] = append(calls[fn.Name.Name], x.Sel.Name)
				}
				return true
			})
		}
	}
	reaches := map[string]bool{"insertChange": true}
	for changed := true; changed; {
		changed = false
		for fn, callees := range calls {
			if !reaches[fn] && slices.ContainsFunc(callees, func(c string) bool { return reaches[c] }) {
				reaches[fn], changed = true, true
			}
		}
	}
	got := slices.Sorted(maps.Keys(reaches))
	want := []string{"Jobs", "Poll", "changed", "check", "fetchDue", "insertChange", "poll"}
	if !slices.Equal(got, want) {
		t.Errorf("functions reaching insertChange = %q, want %q", got, want)
	}
	// The InsertChange query itself is called only by insertChange.
	var callers []string
	for fn, callees := range calls {
		if slices.Contains(callees, "InsertChange") {
			callers = append(callers, fn)
		}
	}
	if !slices.Equal(callers, []string{"insertChange"}) {
		t.Errorf("InsertChange called by %q", callers)
	}
}
