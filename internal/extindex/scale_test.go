package extindex_test

import (
	"fmt"
	"log/slog"
	"runtime"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const scaleGuild = 42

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

// TestScaleCatalog reads the catalog through Service.Extensions at ADR 0010's scale: 10
// repositories of 20 000 packages each listing the same packages (every row read, nothing cut),
// and 10 repositories of name-heavy packages (100 distinct source names each, cut at the word
// bound). Each read's time, the heap the result holds and what it allocated are logged; the
// time and the held heap are checked.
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
		pool := testdb.Pool(t)
		urls := extindextest.SeedCatalog(t, pool, scaleGuild, scaleCatalogRepos, c.n, c.sources, c.of)
		s := extindex.DefaultSettings()
		for _, u := range urls {
			s.Repositories = append(s.Repositories, extindex.Repository{URL: u, Link: extindex.LinkAPK})
		}
		idx := extindex.New(core.Fixed(s), nil, pool, scaleGuild, nil, time.Now, slog.New(slog.DiscardHandler))
		heap, total := scaleHeap()
		start := time.Now()
		exts, cut, err := idx.Extensions(t.Context())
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
