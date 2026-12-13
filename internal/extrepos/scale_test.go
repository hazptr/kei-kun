package extrepos

import (
	"encoding/json"
	"fmt"
	"runtime"
	"testing"
	"time"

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
