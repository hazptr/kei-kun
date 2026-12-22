package extannounce

import (
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// What the kept lists may hold (docs/architecture.md's row) and how long a press may take: well
// under Discord's 3 s.
const (
	scaleKeptHeld = 15 << 20
	scalePress    = time.Second
)

func scaleHeap() uint64 {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapAlloc
}

// diffOf is a stored diff of changes of(0), of(1), … up to n of them or limit bytes.
func diffOf(tb testing.TB, n, limit int, of func(i int) extindex.Change) []byte {
	tb.Helper()
	cs := &extindex.ChangeSet{Listed: 1}
	size := 0
	for i := range n {
		c := of(i)
		one, err := encodeDiff(&extindex.ChangeSet{Changes: []extindex.Change{c}})
		if err != nil {
			tb.Fatal(err)
		}
		if size += len(one) - len(`{"changes":[]}`) + 1; size > limit {
			break
		}
		cs.Changes = append(cs.Changes, c)
	}
	raw, err := encodeDiff(cs)
	if err != nil {
		tb.Fatal(err)
	}
	return raw
}

// TestScaleKeptLists opens the lists of more posts than are kept, through a press, with ordinary
// updates and with the shapes whose decoded form is the largest for their JSON: at the change
// log's cap, where one is kept at a time, and at sizes that fill maxKeptJSON. The heap the kept ones hold and the time of a press are logged and checked.
func TestScaleKeptLists(t *testing.T) { //nolint:paralleltest // measures the heap: a parallel test's allocations would count
	testdb.Scale(t)
	langs := make([]string, 0, 500)
	for i := range 500 {
		langs = append(langs, string([]byte{'a' + byte(i%26), 'a' + byte(i/26)}))
	}
	ordinary := func(i int, code int64) extindex.Package {
		p := extindex.Package{
			Pkg: fmt.Sprintf("org.example.extension.en.sample%05d", i), Name: fmt.Sprintf("Sample Scans %05d", i), Code: code,
			Version: fmt.Sprintf("1.6.%d", code), Langs: []string{"en"}, Content: extindex.ContentSafe,
		}
		p.APK = "https://repo.example.org/releases/download/0123456-0/" + p.Pkg + "-v" + p.Version + ".apk"
		return p
	}
	smallest := func(i int) extindex.Change {
		return removed(extindex.Package{Pkg: fmt.Sprintf("a%d", i), Code: 1, Content: extindex.ContentSafe})
	}
	wideLangs := func(i int) extindex.Change {
		p := extindex.Package{Pkg: fmt.Sprintf("a%d", i), Code: 1, Content: extindex.ContentSafe, Langs: langs}
		return updated(p, p)
	}
	const (
		atCap   = 2 << 20
		filling = 860 << 10 // about 1 MiB each as Postgres writes them, with spaces
	)
	cases := []struct {
		name string
		n    int
		size int
		of   func(i int) extindex.Change
	}{
		{"ordinary 256", 256, atCap, func(i int) extindex.Change { return updated(ordinary(i, 5), ordinary(i, 6)) }},
		{"ordinary 1700", 1700, atCap, func(i int) extindex.Change { return updated(ordinary(i, 5), ordinary(i, 6)) }},
		{"ordinary at the cap", 40_000, atCap, func(i int) extindex.Change { return updated(ordinary(i, 5), ordinary(i, 6)) }},
		{"smallest removals at the cap", 40_000, atCap, smallest},
		{"smallest removals, 4 kept", 40_000, filling, smallest},
		{"many languages at the cap", 40_000, atCap, wideLangs},
		{"many languages, 4 kept", 40_000, filling, wideLangs},
	}
	for _, c := range cases {
		h := sendHarness(t, 7)
		raw := diffOf(t, c.n, c.size, c.of)
		ids := make([]int64, 2*maxKeptPosts) // as many again as are kept, dropped by the later ones
		for i := range ids {
			ids[i] = h.queueRaw(testURL, raw)
		}
		h.open(ids[0]) // the pool's and the renderer's own memory
		h.m.kept.clear()
		before := scaleHeap()
		var first, again time.Duration
		for _, id := range ids {
			start := time.Now()
			h.open(id)
			first = max(first, time.Since(start))
			start = time.Now()
			h.open(id)
			again = max(again, time.Since(start))
		}
		held := int64(scaleHeap()) - int64(before)
		t.Logf("%s: %.2f MiB of JSON a post: %d kept, %.1f MiB; a press at most %v, %v once kept", c.name,
			float64(h.m.kept.posts[0].raw)/(1<<20), len(h.m.kept.posts), float64(held)/(1<<20), first, again)
		if held > scaleKeptHeld {
			t.Errorf("%s: kept lists hold %.1f MiB, more than %d MiB", c.name, float64(held)/(1<<20), scaleKeptHeld>>20)
		}
		if first > scalePress {
			t.Errorf("%s: a press took %v, more than %v", c.name, first, scalePress)
		}
	}
}
