package github

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The scale test's index (ADR 0011 §7): 10 repositories of 50 000 items each, the backfill's
// cap times the most repositories the settings allow.
const (
	scaleRepos    = 10
	scaleItems    = 50_000
	scaleOpenEach = 7 // one item in 7 is open
	scaleRareWord = "zyxwvut"
	scaleRareEach = 10_000 // one title in this many has the rare word
	// The budgets: autocomplete answers within Discord's 3 s, of which the host gives it 2 s;
	// a search answers within 1 s.
	scaleAutocompleteBudget = 2 * time.Second
	scaleSearchBudget       = time.Second
	// scaleRuns is how often each query runs, the slowest counting: past the 5 runs after which pgx's
	// prepared statements may switch to a generic plan.
	scaleRuns = 6
	// scaleShortWords are one-letter words every scaleShortEach-th title ends with: the worst shape
	// for prefix matching, each word's prefix matching a quarter of the index.
	scaleShortWords = "a e i o t c s w"
	scaleShortEach  = 4
	// scaleCatalogHeap bounds what the catalog map, or its matcher at its bounds, holds:
	// docs/architecture.md's Memory budget row, which counts it twice while a rebuild runs.
	scaleCatalogHeap = 60 << 20
)

// scaleWords are common words of issue titles; scaleSyllables make up the rest, about 8 000
// words with varied first letters.
func scaleWords() []string {
	return []string{
		"error", "crash", "not", "working", "loading", "images", "chapter", "chapters", "missing", "broken",
		"login", "search", "update", "request", "add", "source", "fix", "page", "pages", "cloudflare",
		"timeout", "blank", "wrong", "order", "title", "cover", "slow", "fails", "after", "the", "a", "on",
		"in", "to", "of", "is", "http", "403", "404", "500", "webview", "app", "extension", "new", "domain",
	}
}

func scaleSyllables() []string {
	return []string{
		"ka", "to", "ri", "mu", "sen", "lo", "va", "pi", "de", "no", "gar", "bel", "shi", "qu", "ex", "yo",
		"zu", "ha", "wen", "fi",
	}
}

// scaleTitle is item i's title: 3 to 10 words, about half common, half made of syllables.
func scaleTitle(i int) string {
	words, syl := scaleWords(), scaleSyllables()
	n := 3 + i%8
	parts := make([]string, 0, n+1)
	for w := range n {
		h := i*2654435761 + w*40503
		h ^= h >> 13
		if h%2 == 0 {
			parts = append(parts, words[(h/2)%len(words)])
			continue
		}
		k := h / 2
		parts = append(parts, syl[k%20]+syl[(k/20)%20]+syl[(k/400)%20])
	}
	if i%scaleRareEach == 3 {
		parts = append(parts, scaleRareWord)
	}
	if i%scaleShortEach == 0 {
		parts = append(parts, scaleShortWords)
	}
	return strings.Join(parts, " ")
}

// scaleManyWords is a query of 44 short words: every letter and digit and 8 syllables, 96
// characters, within the option's 100.
func scaleManyWords() string {
	var words []string
	for c := 'a'; c <= 'z'; c++ {
		words = append(words, string(c))
	}
	for c := '0'; c <= '9'; c++ {
		words = append(words, string(c))
	}
	words = append(words, scaleSyllables()[:8]...)
	return strings.Join(words, " ")
}

func scaleRepo(r int) string { return fmt.Sprintf("example-org/repo-%d", r) }

// seedScale is a test database with the scale test's index: 10 repositories of 50 000 items,
// titles from scaleTitle; one in 7 open and one in 3 a pull request, or with allOpen every one
// an open issue.
func seedScale(t *testing.T, allOpen bool) *pgxpool.Pool {
	t.Helper()
	pool := testdb.Pool(t)
	newest := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	testdb.Seed(t, pool, "github_repos", []string{"guild_id", "repo", "repo_id", "full_name", "state", "checked_at", "since"},
		scaleRepos, func(i int) []any {
			return []any{int64(testGuild), scaleRepo(i), int64(1000 + i), scaleRepo(i), "ok", newest, newest}
		})
	cols := []string{
		"guild_id", "repo", "number", "is_pr", "title", "state", "state_reason", "merged", "author", "labels",
		"comments", "created_at", "updated_at",
	}
	testdb.Seed(t, pool, "github_items", cols, scaleRepos*scaleItems, func(i int) []any {
		r, n := i/scaleItems, i%scaleItems+1
		st, reason := "closed", "completed"
		if allOpen || n%scaleOpenEach == 0 {
			st, reason = "open", ""
		}
		created := newest.Add(-time.Duration(scaleItems-n) * 30 * time.Minute)
		updated := created.Add(time.Duration(i*7919%(90*24)) * time.Hour)
		return []any{
			int64(testGuild), scaleRepo(r), int32(n), !allOpen && n%3 == 0, scaleTitle(i), st, reason, n%6 == 0, "someone",
			[]string{"bug"},
			int32(n % 40), created, updated,
		}
	})
	// The GIN index's pending entries go into the index proper, as autovacuum does over time.
	if _, err := pool.Exec(t.Context(), "VACUUM ANALYZE github_items"); err != nil {
		t.Fatal(err)
	}
	return pool
}

// TestScaleIssueSearch times /issue search's autocomplete and its answer on 10 repositories of
// 50 000 items: each query through the code the interaction runs (db.Bound, db.Read), its slowest
// of 6 runs within 2 s for autocomplete and 1 s for a search. Every timing is logged.
func TestScaleIssueSearch(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	pool := seedScale(t, false)
	s := DefaultSettings()
	for i := range scaleRepos {
		s.Repositories = append(s.Repositories, Repository{Repo: scaleRepo(i), Alias: fmt.Sprintf("r%d", i), Match: MatchOn})
	}
	m := New(Deps{
		Settings: core.Fixed(s), Pool: pool, GuildID: testGuild, Token: "tok", Issues: extissues.New(),
		Would: &shadowlogtest.Log{}, Now: newClock().Now, Log: slog.New(slog.DiscardHandler),
	})
	queries := []struct{ name, query, repo, state string }{
		{"one letter", "a", "", ""},
		{"one letter, all", "e", "r9", "all"},
		{"common word", "error", "r3", "all"},
		{"common words", "not working", "", "closed"},
		{"common prefix", "chap", "r5", "all"},
		{"made-up word prefix", "kato", "r1", "all"},
		{"rare word", scaleRareWord, "r7", "all"},
		{"rare word, open", scaleRareWord, "", ""},
		{"no match", "qqqqqq", "r2", "all"},
		{"number", "#43210", "r4", ""},
		{"number as word", "403", "r6", "all"},
		{"no words", "??", "r8", "all"},
		{"choice", "1004#777", "", ""},
		{"one-letter words", scaleShortWords, "", ""},
		{"one-letter words, all", scaleShortWords, "r9", "all"},
		{"44 short words", scaleManyWords(), "r3", "all"},
	}
	c := discordtest.Client(&discordtest.Rest{})
	// One query at a time, no subtests in parallel: each timing is the query's alone.
	for _, q := range queries {
		func() {
			data := autocompleteData(t, c, opts{query: q.query, repo: q.repo, state: q.state}, optQuery)
			var slowest time.Duration
			var choices int
			for range scaleRuns {
				start := time.Now()
				got, err := m.itemChoices(t.Context(), &s, data)
				if err != nil {
					t.Fatal(err)
				}
				slowest, choices = max(slowest, time.Since(start)), len(got)
			}
			t.Logf("%s: autocomplete %q: %d choices, slowest %v", q.name, q.query, choices, slowest)
			if slowest >= scaleAutocompleteBudget {
				t.Errorf("autocomplete %q took %v, budget %v", q.query, slowest, scaleAutocompleteBudget)
			}
			conf, ok := pickRepo(s.Repositories, q.repo)
			if !ok {
				t.Fatalf("%s: repo %q", q.name, q.repo)
			}
			slowest = 0
			var desc string
			for range scaleRuns {
				start := time.Now()
				ctx, cancel := db.Bound(t.Context())
				err := db.Read(ctx, pool, func(tx db.DBTX) error {
					mc, _, err := m.answer(ctx, tx, &s, conf, q.query, searchStates(q.state))
					if len(mc.Embeds) > 0 {
						desc = mc.Embeds[0].Title
					}
					return err
				})
				cancel()
				if err != nil {
					t.Fatal(err)
				}
				slowest = max(slowest, time.Since(start))
			}
			t.Logf("%s: search %q: %q, slowest %v", q.name, q.query, desc, slowest)
			if slowest >= scaleSearchBudget {
				t.Errorf("search %q took %v, budget %v", q.query, slowest, scaleSearchBudget)
			}
		}()
	}
}

// heapAfterGC is the live heap.
func heapAfterGC() uint64 {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapAlloc
}

func mib(b int64) float64 { return float64(b) / (1 << 20) }

// scaleCatalog are extmatch.MaxCatalog extensions named as the titles' made-up words are: 8 000 one-word
// names, every made-up word, and two-word names of them for the rest, so most titles name a few.
func scaleCatalog() []extmatch.Extension {
	syl := scaleSyllables()
	word := func(k int) string { return syl[k%20] + syl[(k/20)%20] + syl[(k/400)%20] }
	out := make([]extmatch.Extension, extmatch.MaxCatalog)
	for i := range out {
		name := word(i)
		if i >= 8000 {
			name = word(i) + " " + word(i*7+3)
		}
		out[i] = extmatch.Extension{Pkg: fmt.Sprintf("example.p%05d", i), Names: []string{name, name + " Source"}}
	}
	return out
}

// scaleOpenIssuesBudget bounds one OpenIssues call on the map at its bounds: a lookup in
// memory, a small part of /ext's 2 s.
const scaleOpenIssuesBudget = 10 * time.Millisecond

// TestScaleCatalog builds the catalog map over 10 repositories of 50 000 open issues with a
// catalog of extmatch.MaxCatalog extensions most titles name, and the matcher alone at its bounds in the
// shapes that cost it most: the rebuild's time and the heap each holds are logged, the heap
// checked against architecture.md's row (scaleCatalogHeap); then OpenIssues is timed for every
// extension the map holds.
func TestScaleCatalog(t *testing.T) { //nolint:paralleltest // measures the heap: a parallel test's allocations would count
	testdb.Scale(t)
	pool := seedScale(t, true)
	s := DefaultSettings()
	for i := range scaleRepos {
		s.Repositories = append(s.Repositories, Repository{Repo: scaleRepo(i), Match: MatchOn})
	}
	exts, cut := boundExts(scaleCatalog())
	m := New(Deps{
		Settings: core.Fixed(s), Pool: pool, GuildID: testGuild, Token: "tok", Catalog: &fakeCatalog{exts: exts, cut: cut},
		Issues: extissues.New(), Would: &shadowlogtest.Log{}, Now: time.Now, Log: slog.New(slog.DiscardHandler),
	})
	before := heapAfterGC()
	start := time.Now()
	if err := m.catalogRun(t.Context()); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	c := m.issues.Current()
	held := int64(heapAfterGC()) - int64(before)
	issues := 0
	for i := range exts {
		e, _ := c.Extension(exts[i].Pkg)
		issues += e.Issues.Count
	}
	t.Logf("map: %d extensions, %d listings: built in %v, %.1f MiB", c.Len(), issues,
		took, mib(held))
	if held > scaleCatalogHeap {
		t.Errorf("map holds %.1f MiB, more than %.0f MiB", mib(held), mib(scaleCatalogHeap))
	}
	if took > catalogEvery/2 {
		t.Errorf("rebuild took %v", took)
	}
	// OpenIssues, /ext's read of the map, for every extension it holds.
	var slowest, all time.Duration
	for i := range exts {
		p := exts[i].Pkg
		start := time.Now()
		is, ok := m.issues.OpenIssues(p)
		took := time.Since(start)
		if !ok || len(is.Top) > extissues.MaxTop {
			t.Fatalf("OpenIssues(%s) = %d issues, %v", p, len(is.Top), ok)
		}
		slowest, all = max(slowest, took), all+took
	}
	t.Logf("OpenIssues: %d extensions, slowest %v, %v in all", c.Len(), slowest, all)
	if slowest > scaleOpenIssuesBudget {
		t.Errorf("OpenIssues took %v, budget %v", slowest, scaleOpenIssuesBudget)
	}
	runtime.KeepAlive(c)
	m.catalog.Store(nil)
	m.issues.Publish(&extissues.Snapshot{})

	shapes := map[string]func(i int) string{
		// A name of 9 one-letter words after a distinct one: a chain of nodes each with a map.
		"words": func(i int) string { return fmt.Sprintf("w%d a b c d e f g h", i) },
		// One long word: the bytes bound.
		"bytes": func(i int) string { return fmt.Sprintf("%06d", i) + strings.Repeat("x", 94) },
	}
	for name, shape := range shapes {
		exts := make([]extmatch.Extension, extmatch.MaxCatalog)
		for i := range exts {
			exts[i] = extmatch.Extension{Pkg: fmt.Sprintf("p%06d", i), Names: []string{shape(i), shape(i + extmatch.MaxCatalog)}}
		}
		before := heapAfterGC()
		kept, _ := boundExts(exts)
		mt := extmatch.New(kept, nil)
		held := int64(heapAfterGC()) - int64(before)
		runtime.KeepAlive(mt)
		runtime.KeepAlive(exts)
		t.Logf("matcher, %s: %.1f MiB", name, mib(held))
		if held > scaleCatalogHeap {
			t.Errorf("matcher, %s, holds %.1f MiB, more than %.0f MiB", name, mib(held), mib(scaleCatalogHeap))
		}
	}
}

// scaleFixedHeap bounds what the fixed issues add to the map on one repository of 22 000 items with 20
// closings a day, and scaleFixedBudget their build.
const (
	scaleFixedHeap   = 1 << 20
	scaleFixedBudget = time.Second
)

// TestScaleCatalogFixed: the heap the fixed issues of 30 days add to the map, every one naming an extension
// of its own that came out since, its title at GitHub's longest; and the time their build takes.
func TestScaleCatalogFixed(t *testing.T) { //nolint:paralleltest // measures the heap: a parallel test's allocations would count
	testdb.Scale(t)
	const items, perDay = 22_000, 20
	pool := testdb.Pool(t)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	testdb.Seed(t, pool, "github_repos", []string{"guild_id", "repo", "repo_id", "full_name", "state", "checked_at", "since"},
		1, func(int) []any { return []any{int64(testGuild), appRepo, int64(1), appRepo, "ok", now, now} })
	cat := &fakeCatalog{exts: scaleCatalog()[:8000], listed: map[string][]extindex.Listing{}} // one-word names
	for _, e := range cat.exts {
		cat.listed[e.Pkg] = []extindex.Listing{{URL: extRepo, Version: strings.Repeat("9", 100), At: now}}
	}
	cols := []string{"guild_id", "repo", "number", "is_pr", "title", "state", "state_reason", "created_at", "updated_at", "closed_at"}
	testdb.Seed(t, pool, "github_items", cols, items, func(i int) []any {
		closed := now.Add(-time.Hour - time.Duration(i)*24*time.Hour/perDay)
		title := cat.exts[i%8000].Names[0] + " " + strings.Repeat("😀", 240)
		return []any{int64(testGuild), appRepo, int32(items - i), false, title, "closed", "completed", closed, closed, closed}
	})
	if _, err := pool.Exec(t.Context(), "VACUUM ANALYZE github_items"); err != nil {
		t.Fatal(err)
	}
	s := DefaultSettings()
	s.Repositories = []Repository{{Repo: appRepo, Match: MatchOn}}
	s.Hints, s.HintFixedDays = HintsOn, 0
	set := &settingstest.Live[Settings]{}
	set.Set(s)
	m := New(Deps{
		Settings: set, Pool: pool, GuildID: testGuild, Token: "tok", Catalog: cat, Issues: extissues.New(),
		Would: &shadowlogtest.Log{}, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler),
	})
	build := func(days int) (uint64, time.Duration) {
		s.HintFixedDays = days
		set.Set(s)
		start := time.Now()
		if err := m.catalogRun(t.Context()); err != nil {
			t.Fatal(err)
		}
		took := time.Since(start)
		return heapAfterGC(), took
	}
	without, _ := build(0)
	with, took := build(maxHintFixedDays)
	held, n := int64(with)-int64(without), 0
	for _, e := range cat.exts {
		x, _ := m.issues.Current().Extension(e.Pkg)
		n += len(x.Fixed)
	}
	t.Logf("%d fixed issues: built in %v, %.2f MiB", n, took, mib(held))
	if n < maxHintFixedDays*perDay-1 {
		t.Errorf("%d fixed issues, want %d", n, maxHintFixedDays*perDay-1)
	}
	if held > scaleFixedHeap || took > scaleFixedBudget {
		t.Errorf("held %.2f MiB in %v; budgets %.0f MiB, %v", mib(held), took, mib(scaleFixedHeap), scaleFixedBudget)
	}
}

// scaleSiteHeap bounds what 600 removed extensions and the site problems of 90 days add to the map, and
// scaleSiteBudget their build; the label list is within scaleLabelsBudget.
const (
	scaleSiteHeap     = 2 << 20
	scaleSiteBudget   = time.Second
	scaleLabelsBudget = 500 * time.Millisecond
)

// TestScaleCatalogSite: the heap and time that site_labels add to the map, over 22 000 items of three labels
// each, one in ten a site problem, and 600 extensions removed lately; then the label list's time.
func TestScaleCatalogSite(t *testing.T) { //nolint:paralleltest // measures the heap: a parallel test's allocations would count
	testdb.Scale(t)
	const items, removed = 22_000, 600
	pool := testdb.Pool(t)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	testdb.Seed(t, pool, "github_repos", []string{"guild_id", "repo", "repo_id", "full_name", "state", "checked_at", "since"},
		1, func(int) []any { return []any{int64(testGuild), appRepo, int64(1), appRepo, "ok", now, now} })
	all := scaleCatalog()
	cat := &fakeCatalog{exts: all[:7400], listed: map[string][]extindex.Listing{}, gone: all[7400 : 7400+removed], goneAt: map[string]time.Time{}}
	for _, e := range cat.exts {
		cat.listed[e.Pkg] = []extindex.Listing{{URL: extRepo, Version: "1", At: now.Add(-365 * 24 * time.Hour)}}
	}
	closing := func(item int) time.Time { return now.Add(-time.Hour - time.Duration(item)*5*time.Minute) }
	for i, e := range cat.gone {
		cat.goneAt[e.Pkg] = closing(20*i + 10) // each with the item about it, below
	}
	cols := []string{"guild_id", "repo", "number", "is_pr", "title", "state", "state_reason", "labels", "created_at", "updated_at", "closed_at"}
	testdb.Seed(t, pool, "github_items", cols, items, func(i int) []any {
		closed, labels := closing(i), []string{"Bug", fmt.Sprintf("Label %d", i%500), "Other"}
		if i%10 == 0 {
			labels[0] = "Site down"
		}
		ext := i / 10
		if ext%2 == 1 {
			ext = 7400 + ext/2%removed
		}
		title := all[ext].Names[0] + " " + strings.Repeat("😀", 240)
		return []any{int64(testGuild), appRepo, int32(items - i), false, title, "closed", "not_planned", labels, closed.Add(-90 * 24 * time.Hour), closed, closed}
	})
	if _, err := pool.Exec(t.Context(), "VACUUM ANALYZE github_items"); err != nil {
		t.Fatal(err)
	}
	s := DefaultSettings()
	s.Repositories = []Repository{{Repo: appRepo, Match: MatchOn}}
	s.Hints, s.HintFixedDays = HintsOn, 0
	set := &settingstest.Live[Settings]{}
	set.Set(s)
	m := New(Deps{
		Settings: set, Pool: pool, GuildID: testGuild, Token: "tok", Catalog: cat, Issues: extissues.New(),
		Would: &shadowlogtest.Log{}, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler),
	})
	build := func(labels string) (uint64, time.Duration) {
		s.Repositories = []Repository{{Repo: appRepo, Match: MatchOn, SiteLabels: labels}}
		set.Set(s)
		start := time.Now()
		if err := m.catalogRun(t.Context()); err != nil {
			t.Fatal(err)
		}
		took := time.Since(start)
		return heapAfterGC(), took
	}
	without, plain := build("")
	with, took := build("site down")
	held, n, gone := int64(with)-int64(without), 0, 0
	for _, e := range cat.exts {
		x, _ := m.issues.Current().Extension(e.Pkg)
		n += len(x.Site)
	}
	for _, e := range cat.gone {
		gone += min(1, len(m.issues.RemovedWith(e.Pkg)))
	}
	start := time.Now()
	offered, err := m.listLabels(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/labels", http.NoBody))
	labels := time.Since(start)
	if err != nil || len(offered.Repositories) != 1 || len(offered.Repositories[0].Labels) != maxOfferedLabels {
		t.Fatalf("labels %+v, %v", offered, err)
	}
	t.Logf("%d site problems, %d of %d removed explained: built in %v (%v without), %.2f MiB; labels in %v", n, gone, removed, took, plain, mib(held), labels)
	if n == 0 || gone < maxSiteIssues/2 {
		t.Error("too few listed")
	}
	if held > scaleSiteHeap || took > plain+scaleSiteBudget || labels > scaleLabelsBudget {
		t.Errorf("held %.2f MiB in %v, labels in %v; budgets %.0f MiB, %v, %v", mib(held), took, labels, mib(scaleSiteHeap), scaleSiteBudget, scaleLabelsBudget)
	}
}

// boundExts is exts bounded as extindex's catalog bounds what it reads: names charged to an
// extmatch.Budget in order, the extension whose name passes a bound left out with every later
// one.
func boundExts(exts []extmatch.Extension) ([]extmatch.Extension, bool) {
	b := extmatch.NewBudget()
	for i, e := range exts {
		if i == extmatch.MaxCatalog {
			return exts[:i], true
		}
		for _, n := range e.Names {
			if _, w, size := b.Cost(n); !b.Charge(w, size) {
				return exts[:i], true
			}
		}
	}
	return exts, false
}
