package extrepos

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The catalog scale test's bounds: what Extensions may keep (the extensions it returns) and how
// long a read may take. docs/architecture.md's catalog row counts the kept part.
const (
	scaleCatalogHeld   = 16 << 20
	scaleCatalogBudget = 10 * time.Second
	scaleCatalogRepos  = 10
)

func scaleHeap() (heap, total uint64) {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapAlloc, ms.TotalAlloc
}

// seedScaleCatalog stores, in each of 10 repositories, n packages of sources sources each,
// source s of package p named by name(r, p, s), through COPY.
func seedScaleCatalog(t *testing.T, n, sources int, name func(r, p, s int) string) *Catalog {
	t.Helper()
	pool := testdb.Pool(t)
	urls := make([]string, scaleCatalogRepos)
	for r := range urls {
		urls[r] = fmt.Sprintf("https://repo-%d.example.org/index.json", r)
	}
	if _, err := syncFeeds(t.Context(), pool, testGuild, urls); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cols := []string{"guild_id", "url", "pkg", "name", "code", "version", "langs", "content", "apk", "sources", "source_ids", "updated_at"}
	testdb.Seed(t, pool, "extrepo_packages", cols, scaleCatalogRepos*n, func(i int) []any {
		r, p := i/n, i%n
		src := make([]storedSource, sources)
		ids := make([]int64, sources)
		for s := range src {
			ids[s] = int64(p*sources + s + 1)
			src[s] = storedSource{ID: ids[s], Name: name(r, p, s), Lang: "en"}
		}
		raw, err := json.Marshal(src)
		if err != nil {
			t.Fatal(err)
		}
		return []any{
			int64(testGuild), urls[r], fmt.Sprintf("eu.example.p%06d", p), name(r, p, 0), int64(1), "1.4.1",
			[]string{"en"},
			"safe", "", raw, ids, now,
		}
	})
	return NewCatalog(pool, testGuild)
}

// TestScaleCatalog reads the catalog through NewCatalog at ADR 0010's scale: 10 repositories of
// 20 000 packages each listing the same packages (every row read, nothing cut), and 10
// repositories of name-heavy packages (100 distinct source names each, cut at the word bound).
// Each read's time, the heap the result holds and what it allocated are logged; the time and
// the held heap are checked.
func TestScaleCatalog(t *testing.T) { //nolint:paralleltest // measures the heap: a parallel test's allocations would count
	testdb.Scale(t)
	cases := []struct {
		name       string
		n, sources int
		of         func(r, p, s int) string
	}{
		// Every repository lists the same 20 000 packages under the same name: 200 000 rows read
		// for 20 000 one-word extensions, at MaxCatalog and not cut.
		{"mirrors", 20_000, 5, func(_, p, _ int) string { return fmt.Sprintf("Source%05d", p) }},
		{"name-heavy", 500, 100, func(r, p, s int) string {
			return fmt.Sprintf("Example Scans Mirror R%dP%dS%d Translations", r, p, s)
		}},
	}
	for _, c := range cases {
		cat := seedScaleCatalog(t, c.n, c.sources, c.of)
		heap, total := scaleHeap()
		start := time.Now()
		exts, cut, err := cat.Extensions(t.Context())
		took := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		heap2, total2 := scaleHeap()
		names := 0
		for i := range exts {
			names += len(exts[i].Names)
		}
		held := int64(heap2) - int64(heap)
		t.Logf("%s: %d extensions, %d names, cut %v: %v, holds %.1f MiB, allocated %.1f MiB", c.name, len(exts), names, cut,
			took, float64(held)/(1<<20), float64(total2-total)/(1<<20))
		runtime.KeepAlive(exts)
		if took > scaleCatalogBudget {
			t.Errorf("%s: read took %v, budget %v", c.name, took, scaleCatalogBudget)
		}
		if held > scaleCatalogHeld {
			t.Errorf("%s: result holds %.1f MiB, more than %d MiB", c.name, float64(held)/(1<<20), scaleCatalogHeld>>20)
		}
	}
}

// The /ext scale test's bounds (ADR 0010's lookup amendment): 10 repositories of 20 000
// packages, autocomplete under 2 s and an answer under 1 s, each the slowest of scaleExtRuns.
const (
	scaleExtRepos      = 10
	scaleExtPackages   = 20_000
	scaleExtRuns       = 6
	scaleExtComplete   = 2 * time.Second
	scaleExtAnswer     = time.Second
	scaleExtCommonName = "Example Common"
	scaleExtClients    = 8 // concurrent autocompletes, members typing at once
)

// scaleConcurrent is the slowest of scaleExtClients autocompletes of q run at once.
func scaleConcurrent(t *testing.T, pool *pgxpool.Pool, s *scope, q string) time.Duration {
	t.Helper()
	took := make(chan time.Duration, scaleExtClients)
	errs := make(chan error, scaleExtClients)
	for range scaleExtClients {
		go func() {
			start := time.Now()
			ctx, cancel := db.Bound(t.Context())
			defer cancel()
			errs <- db.Read(ctx, pool, func(tx db.DBTX) error {
				_, err := searchPackages(ctx, tx, testGuild, s, q, maxChoices)
				return err
			})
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

// scaleWord is the i-th made-up word of a 4 000-word vocabulary: a consonant-vowel syllable
// pattern, so words share prefixes as real names do.
func scaleWord(i int) string {
	const cons, vows = "bdfgklmnprstvz", "aeiou"
	i %= 4000
	w := []byte{cons[i%14] - 32, vows[(i/14)%5], cons[(i/70)%14], vows[(i/980)%5]}
	if i%3 == 0 {
		w = append(w, 'n')
	}
	return string(w)
}

// seedScaleExt stores 10 repositories of 20 000 packages through COPY, each with a one- to
// three-word name from the vocabulary, one to four sources (one named as the package, one per
// language, a mirror with a word of its own), a pkg built from the name, a language and a
// content warning; every 10th package of each repository is named scaleExtCommonName, so a
// free-text answer finds 20 000 exact matches.
func seedScaleExt(t *testing.T) (*pgxpool.Pool, *scope) {
	t.Helper()
	pool := testdb.Pool(t)
	s := DefaultSettings()
	s.Channel = 1
	urls := make([]string, scaleExtRepos)
	for r := range urls {
		urls[r] = fmt.Sprintf("https://repo-%d.example.org/index.json", r)
		s.Repositories = append(s.Repositories, Repository{URL: urls[r], Link: LinkAPK})
	}
	if _, err := syncFeeds(t.Context(), pool, testGuild, urls); err != nil {
		t.Fatal(err)
	}
	langs := []string{"en", "es", "pt-br", "fr", "id", "ru", "all", "ja", "de", "it"}
	contents := []Content{
		ContentSafe, ContentSafe, ContentSafe, ContentSafe, ContentSafe, ContentSafe, ContentSafe, ContentSafe,
		ContentMixed, ContentNSFW,
	}
	now := time.Now()
	cols := []string{
		"guild_id", "url", "pkg", "name", "code", "version", "langs", "content", "apk", "sources", "source_ids",
		"updated_at", "removed_at", "name_key", "keys", "search",
	}
	testdb.Seed(t, pool, "extrepo_packages", cols, scaleExtRepos*scaleExtPackages, func(i int) []any {
		r, p := i/scaleExtPackages, i%scaleExtPackages
		h := p*7919 + r*104729
		words := make([]string, 1, 3)
		words[0] = scaleWord(h)
		for k := range h % 3 {
			words = append(words, scaleWord(h/(k+2)+k*977))
		}
		name := strings.Join(words, " ")
		if p%10 == 0 {
			name = scaleExtCommonName
		}
		lang := langs[h%len(langs)]
		pkg := fmt.Sprintf("eu.kanade.tachiyomi.extension.%s.%s%d", strings.ReplaceAll(lang, "-", ""),
			strings.ToLower(strings.Join(words, "")), p)
		src := make([]storedSource, 1, 4)
		src[0] = storedSource{ID: int64(i*4 + 1), Name: name, Lang: lang, URL: "https://site.example.org"}
		for k := range h % 4 {
			src = append(src, storedSource{ID: int64(i*4 + 2 + k), Name: name + " " + scaleWord(h+k), Lang: langs[k]})
		}
		ids := make([]int64, len(src))
		names := make([]string, len(src))
		for k := range src {
			ids[k], names[k] = src[k].ID, src[k].Name
		}
		raw, err := json.Marshal(src)
		if err != nil {
			t.Fatal(err)
		}
		var removed *time.Time
		if p%50 == 1 {
			removed = &now
		}
		c := newSearchCols(name, pkg, names)
		return []any{
			int64(testGuild), urls[r], pkg, name, int64(h % 100), "1.4." + strconv.Itoa(h%100),
			[]string{lang},
			string(contents[h%len(contents)]), "https://repo.example.org/apk/" + pkg + ".apk", raw, ids, now, removed,
			c.NameKey, c.Keys, c.Search,
		}
	})
	if _, err := pool.Exec(t.Context(), "VACUUM ANALYZE extrepo_packages"); err != nil {
		t.Fatal(err)
	}
	sc := newScope(&s)
	return pool, &sc
}

// TestScaleExtLookup times /ext's autocomplete and answer at ADR 0010's scale, through the code
// the interactions run (db.Bound, db.Read), with and without display filters. Every timing is
// logged.
func TestScaleExtLookup(t *testing.T) { //nolint:paralleltest // timings: a parallel test's load would count
	testdb.Scale(t)
	pool, sc := seedScaleExt(t)
	queries := []string{
		"", "a", "k", "ka", "kab", scaleWord(1234), scaleWord(42) + " " + scaleWord(43)[:2], "example common", "exa",
		"eu.kanade.tachiyomi.extension.en", "qqqqqq", strings.Repeat("ba ", 20), "kabin mo", "tachiyomi", "e", "e k",
		"eu", "kabin mosa",
	}
	answers := []string{scaleExtCommonName, scaleWord(1234), "eu.kanade.tachiyomi.extension.en.zzz1", "qqqqqq", "7", "12345"}
	filtered := *sc
	filtered.filter = Filter{Content: ContentSafeOnly, Languages: []string{"pt-br", "ja"}}
	for _, s := range []*scope{sc, &filtered} {
		for _, q := range queries {
			var slowest time.Duration
			var n int
			for range scaleExtRuns {
				start := time.Now()
				ctx, cancel := db.Bound(t.Context())
				err := db.Read(ctx, pool, func(tx db.DBTX) error {
					rows, err := searchPackages(ctx, tx, testGuild, s, q, maxChoices)
					n = len(rows)
					return err
				})
				cancel()
				if err != nil {
					t.Fatalf("autocomplete %q: %v", q, err)
				}
				slowest = max(slowest, time.Since(start))
			}
			conc := scaleConcurrent(t, pool, s, q)
			t.Logf("filter %v: autocomplete %q: %d choices, slowest %v alone, %v with %d at once", s.filter, q, n, slowest,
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
				err := db.Read(ctx, pool, func(tx db.DBTX) error {
					a, err := lookup(ctx, tx, testGuild, s, q)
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
			t.Logf("filter %v: answer %q: %q, slowest %v", s.filter, q, discordfmt.Truncate(got, 60), slowest)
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
	f := &fakeFinder{issues: make(map[string]extmatch.Issues, len(exts))}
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
			f.issues[x.Pkg] = extmatch.Issues{}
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
	pool, sc := seedScaleExt(t)
	// The map at its bound: extmatch.MaxCatalog listed packages (the catalog's own read cuts
	// earlier on these names, at its word bound).
	rows, err := pool.Query(t.Context(), `SELECT DISTINCT pkg FROM extrepo_packages WHERE removed_at IS NULL ORDER BY pkg LIMIT $1`,
		extmatch.MaxCatalog)
	if err != nil {
		t.Fatal(err)
	}
	pkgs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(pkgs) != extmatch.MaxCatalog {
		t.Fatalf("%d extensions: %v", len(pkgs), err)
	}
	exts := make([]extmatch.Extension, len(pkgs))
	for i, p := range pkgs {
		exts[i] = extmatch.Extension{Pkg: p}
	}
	f := scaleIssueFinder(exts)
	m := New(nil, pool, testGuild, nil, nil, nil, f, time.Now, slog.New(slog.DiscardHandler))
	// Choices of the extension with scaleIssuesOne issues, of two others, and of a package the
	// map doesn't hold (past the catalog's cut): no field.
	type query struct {
		id   string
		held bool
	}
	var queries []query
	for _, c := range []struct {
		sql  string
		held bool
	}{
		{`SELECT min(id) FROM extrepo_packages WHERE removed_at IS NULL AND pkg = ANY($1) GROUP BY pkg`, true},
		{`SELECT min(id) FROM extrepo_packages WHERE removed_at IS NULL AND pkg <> ALL($1)`, false},
	} {
		rows, err := pool.Query(t.Context(), c.sql, []string{pkgs[0], pkgs[1], pkgs[len(pkgs)-1]})
		if err != nil {
			t.Fatal(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			queries = append(queries, query{choicePrefix + strconv.FormatInt(id, 10), c.held})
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
			a, err = lookup(ctx, tx, testGuild, sc, q)
			return err
		}); err != nil {
			return "", false, err
		}
		m.addIssues(ctx, &a)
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
