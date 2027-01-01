package extlookup

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The /ext scale test's bounds (ADR 0010 §13): 10 repositories of 20 000
// packages, autocomplete under 2 s and an answer under 1 s, each the slowest of scaleExtRuns.
const (
	scaleExtRuns     = 6
	scaleExtComplete = 2 * time.Second
	scaleExtAnswer   = time.Second
	scaleExtClients  = 8 // concurrent autocompletes, members typing at once
)

// scaleConcurrent is the slowest of scaleExtClients autocompletes of q run at once.
func scaleConcurrent(t *testing.T, e *scaleEnv, filter extindex.Filter, q string) time.Duration {
	t.Helper()
	took := make(chan time.Duration, scaleExtClients)
	errs := make(chan error, scaleExtClients)
	for range scaleExtClients {
		go func() {
			start := time.Now()
			ctx, cancel := db.Bound(t.Context())
			defer cancel()
			_, err := e.search(ctx, filter, q)
			errs <- err
			took <- time.Since(start)
		}()
	}
	var slowest time.Duration
	for range scaleExtClients {
		if err := <-errs; err != nil {
			t.Fatalf("autocomplete %q at once: %v", q, err)
		}
		slowest = max(slowest, <-took)
	}
	return slowest
}

// scaleEnv is /ext over ADR 0010's scale (extindextest.SeedExt): the index with every
// repository configured, APK links, and the module answering through it with finder f.
type scaleEnv struct {
	pool *pgxpool.Pool
	idx  *extindex.Service
	m    *Module
}

func newScaleEnv(t *testing.T, f IssueFinder) *scaleEnv {
	t.Helper()
	pool := testdb.Pool(t)
	urls := extindextest.SeedExt(t, pool, testGuild)
	s := extindex.DefaultSettings()
	for _, u := range urls {
		s.Repositories = append(s.Repositories, extindex.Repository{URL: u, Link: extindex.LinkAPK})
	}
	log := slog.New(slog.DiscardHandler)
	idx := extindex.New(core.Fixed(s), nil, pool, testGuild, nil, time.Now, log)
	return &scaleEnv{pool: pool, idx: idx, m: New(Deps{Settings: core.Fixed(DefaultSettings()), Index: idx, Pool: pool, Issues: f})}
}

// search is autocomplete's read of q under filter, as the interaction runs it.
func (e *scaleEnv) search(ctx context.Context, filter extindex.Filter, q string) (int, error) {
	var n int
	err := db.Read(ctx, e.pool, func(tx db.DBTX) error {
		found, err := e.idx.Search(ctx, tx, extindex.SearchQuery{Text: typed(q), Filter: filter, Limit: maxChoices})
		n = len(found)
		return err
	})
	return n, err
}

// TestScaleExtLookup times /ext's autocomplete and answer at ADR 0010's scale, through the code
// the interactions run (db.Bound, db.Read), with and without display filters. Every timing is
// logged.
func TestScaleExtLookup(t *testing.T) { //nolint:paralleltest // timings: a parallel test's load would count
	testdb.Scale(t)
	e := newScaleEnv(t, extissues.New())
	queries := []string{
		"", "a", "k", "ka", "kab", extindextest.ScaleWord(1234), extindextest.ScaleWord(42) + " " + extindextest.ScaleWord(43)[:2], "example common", "exa",
		"eu.kanade.tachiyomi.extension.en", "qqqqqq", strings.Repeat("ba ", 20), "kabin mo", "tachiyomi", "e", "e k",
		"eu", "kabin mosa",
	}
	answers := []string{extindextest.ScaleCommonName, extindextest.ScaleWord(1234), "eu.kanade.tachiyomi.extension.en.zzz1", "qqqqqq", "7", "12345"}
	filters := []extindex.Filter{{}, {Content: extindex.ContentSafeOnly, Languages: []string{"pt-br", "ja"}}}
	for _, filter := range filters {
		for _, q := range queries {
			var slowest time.Duration
			var n int
			for range scaleExtRuns {
				start := time.Now()
				ctx, cancel := db.Bound(t.Context())
				var err error
				n, err = e.search(ctx, filter, q)
				cancel()
				if err != nil {
					t.Fatalf("autocomplete %q: %v", q, err)
				}
				slowest = max(slowest, time.Since(start))
			}
			conc := scaleConcurrent(t, e, filter, q)
			t.Logf("filter %v: autocomplete %q: %d choices, slowest %v alone, %v with %d at once", filter, q, n, slowest,
				conc, scaleExtClients)
			if slowest >= scaleExtComplete || conc >= scaleExtComplete {
				t.Errorf("autocomplete %q took %v (%v with %d at once), budget %v", q, slowest, conc, scaleExtClients, scaleExtComplete)
			}
		}
		for _, q := range answers {
			var slowest time.Duration
			var got string
			for range scaleExtRuns {
				start := time.Now()
				ctx, cancel := db.Bound(t.Context())
				err := db.Read(ctx, e.pool, func(tx db.DBTX) error {
					a, err := lookup(ctx, tx, e.idx, filter, q)
					mc := answerMessage(core.Msg.English, &a)
					got = mc.Content
					if len(mc.Embeds) > 0 {
						got = mc.Embeds[0].Title + mc.Embeds[0].Description
					}
					return err
				})
				cancel()
				if err != nil {
					t.Fatalf("answer %q: %v", q, err)
				}
				slowest = max(slowest, time.Since(start))
			}
			t.Logf("filter %v: answer %q: %q, slowest %v", filter, q, discordfmt.Truncate(got, 60), slowest)
			if slowest >= scaleExtAnswer {
				t.Errorf("answer %q took %v, budget %v", q, slowest, scaleExtAnswer)
			}
		}
	}
}

// The /ext issue field's scale (ADR 0011 §8's bounds): the GitHub module's map holds at most
// extmatch.MaxCatalog extensions, here with scaleIssues open issues among them, one extension
// named by scaleIssuesOne of them.
const (
	scaleIssues    = 100_000
	scaleIssuesOne = 50_000
)

// scaleIssueFinder is the map at its bounds over the catalog's extensions: scaleIssues issues
// with 256-rune titles the escapes double, scaleIssuesOne of them under the first extension and
// the rest spread over every extension, each keeping the count and its newest 3.
func scaleIssueFinder(exts []extmatch.Extension) *fakeFinder {
	f := &fakeFinder{issues: make(map[string]extissues.Issues, len(exts))}
	title := strings.Repeat("*", 128) + strings.Repeat("<@1>", 32)
	for i := range scaleIssues {
		p := exts[0].Pkg
		if i >= scaleIssuesOne {
			p = exts[i*7919%len(exts)].Pkg
		}
		e := f.issues[p]
		e.Count++
		if len(e.Top) < maxIssues {
			e.Top = append(e.Top, issue(scaleIssues-i, title))
		}
		f.issues[p] = e
	}
	for _, x := range exts {
		if _, ok := f.issues[x.Pkg]; !ok {
			f.issues[x.Pkg] = extissues.Issues{}
		}
	}
	return f
}

// TestScaleExtIssues times /ext's answers with the open issues field at ADR 0010's scale (10
// repositories of 20 000 packages) and the GitHub bounds (a map of extmatch.MaxCatalog
// extensions, scaleIssues open issues): the read, the finder and the rendering together, as
// slashExt runs them, the slowest of scaleExtRuns alone and of scaleExtClients at once within
// db.HandlerTimeout; every field within a field's limit. Every timing is logged.
func TestScaleExtIssues(t *testing.T) { //nolint:paralleltest // timings: a parallel test's load would count
	testdb.Scale(t)
	f := &fakeFinder{}
	e := newScaleEnv(t, f)
	pool := e.pool
	// The map at its bound: extmatch.MaxCatalog listed packages (the catalog's own read cuts
	// earlier on these names, at its word bound).
	pkgs := extindextest.ListedPkgs(t, pool, testGuild, extmatch.MaxCatalog)
	if len(pkgs) != extmatch.MaxCatalog {
		t.Fatalf("%d extensions", len(pkgs))
	}
	exts := make([]extmatch.Extension, len(pkgs))
	for i, p := range pkgs {
		exts[i] = extmatch.Extension{Pkg: p}
	}
	f.issues = scaleIssueFinder(exts).issues
	// Choices of the extension with scaleIssuesOne issues, of two others, and of a package the
	// map doesn't hold (past the catalog's cut): no field.
	type query struct {
		id   string
		held bool
	}
	var queries []query
	for _, held := range []bool{true, false} {
		for _, id := range extindextest.FirstIDs(t, pool, testGuild, []string{pkgs[0], pkgs[1], pkgs[len(pkgs)-1]}, held) {
			queries = append(queries, query{choicePrefix + strconv.FormatInt(id, 10), held})
		}
	}
	if len(queries) != 4 {
		t.Fatalf("queries %v", queries)
	}
	answer := func(q string) (field string, shown bool, err error) {
		ctx, cancel := db.Bound(t.Context())
		defer cancel()
		var a answer
		if err := db.Read(ctx, pool, func(tx db.DBTX) error {
			var err error
			a, err = lookup(ctx, tx, e.idx, extindex.Filter{}, q)
			return err
		}); err != nil {
			return "", false, err
		}
		e.m.addIssues(&a)
		mc := answerMessage(core.Msg.English, &a)
		if len(mc.Embeds) != 1 {
			return "", false, fmt.Errorf("answer %q: %+v", q, mc)
		}
		field, shown = fieldMap(mc.Embeds[0])[msgField(fieldIssues).English()]
		return field, shown, nil
	}
	for _, q := range queries {
		var slowest time.Duration
		var field string
		for range scaleExtRuns {
			start := time.Now()
			got, shown, err := answer(q.id)
			if err != nil {
				t.Fatal(err)
			}
			if shown != q.held {
				t.Errorf("answer %q: field shown %v, want %v", q.id, shown, q.held)
			}
			slowest, field = max(slowest, time.Since(start)), got
		}
		took := make(chan time.Duration, scaleExtClients)
		for range scaleExtClients {
			go func() {
				start := time.Now()
				_, _, _ = answer(q.id) // the timing counts; the answer was checked alone
				took <- time.Since(start)
			}()
		}
		var conc time.Duration
		for range scaleExtClients {
			conc = max(conc, <-took)
		}
		count, _, _ := strings.Cut(field, "\n")
		t.Logf("answer %s: %q open issues, %d units, slowest %v alone, %v with %d at once", q.id, count,
			discordfmt.Units(field), slowest, conc, scaleExtClients)
		if discordfmt.Units(field) > maxField {
			t.Errorf("answer %s: field of %d units", q.id, discordfmt.Units(field))
		}
		if slowest >= db.HandlerTimeout || conc >= db.HandlerTimeout {
			t.Errorf("answer %s took %v (%v with %d at once), budget %v", q.id, slowest, conc, scaleExtClients, db.HandlerTimeout)
		}
	}
}
