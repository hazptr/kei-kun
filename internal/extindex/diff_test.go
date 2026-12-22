package extindex

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// pkg builds a package; ids are its source IDs.
func pkg(name string, code int64, ids ...int64) Package {
	p := Package{Pkg: "org.example.ext." + name, Name: name, Code: code, Version: fmt.Sprintf("1.%d", code), Content: ContentSafe}
	for _, id := range ids {
		p.Sources = append(p.Sources, Source{ID: id, Name: name})
	}
	return p
}

func listed(pkgs ...Package) []Stored {
	out := make([]Stored, 0, len(pkgs))
	for i := range pkgs {
		out = append(out, Stored{Package: pkgs[i]})
	}
	return out
}

func tombstone(p Package) Stored { return Stored{Package: p, Removed: true} }

func index(pkgs ...Package) Index { return Index{Format: 2, Packages: pkgs} }

// lines renders changes one per line: kind, names and versions.
func lines(changes []Change) []string {
	out := make([]string, 0, len(changes))
	for i := range changes {
		c := &changes[i]
		var l string
		switch c.Kind {
		case Added:
			l = fmt.Sprintf("added %s %s", c.New.Name, c.New.Version)
		case Removed:
			l = fmt.Sprintf("removed %s %s", c.Old.Name, c.Old.Version)
		default:
			l = fmt.Sprintf("%s %s→%s %s→%s", c.Kind, c.Old.Name, c.New.Name, c.Old.Version, c.New.Version)
		}
		if c.Downgrade {
			l += " downgrade"
		}
		out = append(out, l)
	}
	return out
}

func names(pkgs []Package) []string {
	out := make([]string, 0, len(pkgs))
	for i := range pkgs {
		out = append(out, pkgs[i].Name)
	}
	return out
}

func TestCompare(t *testing.T) {
	t.Parallel()
	renamedVersion := pkg("a", 1)
	renamedVersion.Version = "1.1-hotfix"
	renamedVersion.APK = "https://repo.example.org/apk/a.apk"
	cases := []struct {
		name    string
		stored  []Stored
		idx     Index
		changes []string
		store   []string // names of the packages written as listed
		remove  []string // pkgs marked removed
		wait    bool
	}{
		{
			name:   "nothing changed",
			stored: listed(pkg("a", 1), pkg("b", 2)),
			idx:    index(pkg("a", 1), pkg("b", 2)),
		},
		{
			name:    "added, updated, removed",
			stored:  listed(pkg("a", 1), pkg("b", 2)),
			idx:     index(pkg("b", 3), pkg("c", 1)),
			changes: []string{"added c 1.1", "updated b→b 1.2→1.3", "removed a 1.1"},
			store:   []string{"b", "c"},
			remove:  []string{"org.example.ext.a"},
		},
		{
			name:    "re-added tombstone shows its old version",
			stored:  []Stored{tombstone(pkg("a", 1)), listed(pkg("b", 1))[0]},
			idx:     index(pkg("a", 4), pkg("b", 1)),
			changes: []string{"readded a→a 1.1→1.4"},
			store:   []string{"a"},
		},
		{
			name:   "tombstone still missing",
			stored: []Stored{tombstone(pkg("a", 1))},
			idx:    index(),
		},
		{
			name:   "same code, other fields changed: stored without a post",
			stored: listed(pkg("a", 1)),
			idx:    index(renamedVersion),
			store:  []string{"a"},
		},
		{
			name:    "one downgrade among updates waits",
			stored:  listed(pkg("a", 1), pkg("b", 5), pkg("c", 1)),
			idx:     index(pkg("a", 2), pkg("b", 4), pkg("c", 2)),
			changes: []string{"updated a→a 1.1→1.2", "updated b→b 1.5→1.4 downgrade", "updated c→c 1.1→1.2"},
			store:   []string{"a", "b", "c"},
			wait:    true,
		},
		{
			name:    "updates without a downgrade don't wait",
			stored:  listed(pkg("a", 1), pkg("b", 5)),
			idx:     index(pkg("a", 2), pkg("b", 6)),
			changes: []string{"updated a→a 1.1→1.2", "updated b→b 1.5→1.6"},
			store:   []string{"a", "b"},
		},
		{
			name:    "a re-add at a lower code is no downgrade",
			stored:  []Stored{tombstone(pkg("a", 5))},
			idx:     index(pkg("a", 2)),
			changes: []string{"readded a→a 1.5→1.2"},
			store:   []string{"a"},
		},
		{
			name:    "rename by shared source ID",
			stored:  listed(pkg("old", 3, 100, 101)),
			idx:     index(pkg("new", 4, 101)),
			changes: []string{"renamed old→new 1.3→1.4"},
			store:   []string{"new"},
			remove:  []string{"org.example.ext.old"},
		},
		{
			name: "rename pairing with several candidates: most shared first, one to one",
			stored: listed(
				pkg("r1", 1, 1, 2, 3),
				pkg("r2", 1, 3, 4),
				pkg("r3", 1, 9),
			),
			idx: index(
				pkg("n1", 2, 3, 4),    // shares 1 with r1, 2 with r2
				pkg("n2", 2, 1, 2, 3), // shares 3 with r1, 1 with r2
				pkg("n3", 2, 2),       // shares 1 with r1, which n2 takes
			),
			changes: []string{"added n3 1.2", "renamed r2→n1 1.1→1.2", "renamed r1→n2 1.1→1.2", "removed r3 1.1"},
			store:   []string{"n1", "n2", "n3"},
			remove:  []string{"org.example.ext.r1", "org.example.ext.r2", "org.example.ext.r3"},
		},
		{
			name:    "equal shared counts pair by removed pkg, then added pkg",
			stored:  listed(pkg("rb", 1, 7), pkg("ra", 1, 7)),
			idx:     index(pkg("nb", 2, 7), pkg("na", 2, 7)),
			changes: []string{"renamed ra→na 1.1→1.2", "renamed rb→nb 1.1→1.2"},
			store:   []string{"na", "nb"},
			remove:  []string{"org.example.ext.ra", "org.example.ext.rb"},
		},
		{
			name:    "a rename to a lower code is a downgrade and waits",
			stored:  listed(pkg("old", 5, 100)),
			idx:     index(pkg("new", 2, 100)),
			changes: []string{"renamed old→new 1.5→1.2 downgrade"},
			store:   []string{"new"},
			remove:  []string{"org.example.ext.old"},
			wait:    true,
		},
		{
			name:    "a source ID listed by three packages on one side pairs nothing",
			stored:  listed(pkg("r", 1, 5)),
			idx:     index(pkg("n1", 2, 5), pkg("n2", 2, 5), pkg("n3", 2, 5)),
			changes: []string{"added n1 1.2", "added n2 1.2", "added n3 1.2", "removed r 1.1"},
			store:   []string{"n1", "n2", "n3"},
			remove:  []string{"org.example.ext.r"},
		},
		{
			name:    "a re-added package pairs as a rename",
			stored:  []Stored{tombstone(pkg("n", 1, 5)), listed(pkg("o", 2, 5))[0]},
			idx:     index(pkg("n", 3, 5)),
			changes: []string{"renamed o→n 1.2→1.3"},
			store:   []string{"n"},
			remove:  []string{"org.example.ext.o"},
		},
		{
			name:    "an updated package never pairs",
			stored:  listed(pkg("a", 1, 5), pkg("b", 1, 5)),
			idx:     index(pkg("a", 2, 5)),
			changes: []string{"updated a→a 1.1→1.2", "removed b 1.1"},
			store:   []string{"a"},
			remove:  []string{"org.example.ext.b"},
		},
		{
			name:   "unparsable code on a stored pkg keeps it, not removed",
			stored: listed(pkg("a", 1), pkg("b", 1)),
			idx:    Index{Packages: []Package{pkg("b", 1)}, Unparsed: []string{"org.example.ext.a"}},
		},
		{
			name:   "unparsable code on a tombstone keeps the tombstone",
			stored: []Stored{tombstone(pkg("a", 1))},
			idx:    Index{Unparsed: []string{"org.example.ext.a"}},
		},
		{
			name:   "unparsable code on a new pkg skips it",
			stored: listed(pkg("b", 1)),
			idx:    Index{Packages: []Package{pkg("b", 1)}, Unparsed: []string{"org.example.ext.new"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := Compare(tc.stored, tc.idx)
			if got := lines(d.Changes); !equalStrings(got, tc.changes) {
				t.Errorf("changes\n got %q\nwant %q", got, tc.changes)
			}
			if got := names(d.Store); !equalStrings(got, tc.store) {
				t.Errorf("store = %q, want %q", got, tc.store)
			}
			if !equalStrings(d.Remove, tc.remove) {
				t.Errorf("remove = %q, want %q", d.Remove, tc.remove)
			}
			if d.Wait != tc.wait {
				t.Errorf("wait = %v, want %v", d.Wait, tc.wait)
			}
			if want := applied(tc.stored, d); d.Listed != want {
				t.Errorf("listed = %d, want %d", d.Listed, want)
			}
		})
	}
}

// applied is how many packages are listed once d is stored over stored.
func applied(stored []Stored, d Diff) int {
	now := map[string]bool{}
	for i := range stored {
		now[stored[i].Pkg] = !stored[i].Removed
	}
	for i := range d.Store {
		now[d.Store[i].Pkg] = true
	}
	for _, pkg := range d.Remove {
		now[pkg] = false
	}
	n := 0
	for _, is := range now {
		if is {
			n++
		}
	}
	return n
}

// equalStrings treats nil and empty as equal.
func equalStrings(a, b []string) bool {
	return len(a) == 0 && len(b) == 0 || reflect.DeepEqual(a, b)
}

// TestCompareStub: a repository that moved to v2 leaves a stub of two entries at index.min.json;
// it is applied like any publish, posting every removal.
func TestCompareStub(t *testing.T) {
	t.Parallel()
	before := parseFile(t, "v1.json")
	stub := parseFile(t, "v1-stub.json")
	d := Compare(listed(before.Packages...), stub)
	var added, removed int
	for _, c := range d.Changes {
		switch c.Kind {
		case Added:
			added++
		case Removed:
			removed++
		default:
			t.Errorf("unexpected change %+v", c)
		}
	}
	if added != 2 || removed != len(before.Packages) || d.Wait {
		t.Errorf("stub: %d added, %d removed, wait %v; want 2, %d, false", added, removed, d.Wait, len(before.Packages))
	}
	if len(d.Remove) != len(before.Packages) {
		t.Errorf("remove = %q", d.Remove)
	}
}

// TestCompareSharedIDCap: a source ID listed by more packages than maxSharedBy pairs nothing.
func TestCompareSharedIDCap(t *testing.T) {
	t.Parallel()
	stored := make([]Package, 0, maxSharedBy+1)
	added := make([]Package, 0, maxSharedBy+1)
	for i := range maxSharedBy + 1 {
		stored = append(stored, pkg(fmt.Sprintf("r%d", i), 1, 42))
		added = append(added, pkg(fmt.Sprintf("n%d", i), 1, 42))
	}
	d := Compare(listed(stored...), index(added...))
	for _, c := range d.Changes {
		if c.Kind == Renamed {
			t.Fatalf("paired over a shared ID: %s", strings.Join(lines([]Change{c}), ""))
		}
	}
}

// TestCompareRenameCap: past maxRenamePairs candidate pairs, the remaining packages stay added
// or removed.
func TestCompareRenameCap(t *testing.T) {
	t.Parallel()
	const n = maxRenamePairs + 1
	stored := make([]Stored, 0, n)
	added := make([]Package, 0, n)
	for i := range n {
		stored = append(stored, Stored{Package: Package{Pkg: fmt.Sprintf("r%05d", i), Code: 1, Sources: []Source{{ID: int64(i)}}}})
		added = append(added, Package{Pkg: fmt.Sprintf("n%05d", i), Code: 1, Sources: []Source{{ID: int64(i)}}})
	}
	d := Compare(stored, index(added...))
	count := map[ChangeKind]int{}
	for i := range d.Changes {
		count[d.Changes[i].Kind]++
	}
	if want := map[ChangeKind]int{Renamed: maxRenamePairs, Added: 1, Removed: 1}; !reflect.DeepEqual(count, want) {
		t.Errorf("changes %v, want %v", count, want)
	}
}

// TestCompareRenameWorstCase: every package on both sides with maxSources sources, each ID listed
// by maxSharedBy packages per side (the most that still pairs) or by more (pairs nothing). It
// measures the process's allocations, so it doesn't run in parallel.
//
//nolint:paralleltest // reads the process-wide allocation counters
func TestCompareRenameWorstCase(t *testing.T) {
	const n = 400
	for _, perID := range []int{maxSharedBy, 8} {
		side := func(prefix string) []Package {
			out := make([]Package, n)
			for i := range out {
				out[i] = Package{Pkg: fmt.Sprintf("%s%04d", prefix, i), Code: 1, Sources: make([]Source, maxSources)}
				for j := range out[i].Sources {
					// Package i lists IDs shared with the perID-1 packages before it.
					out[i].Sources[j] = Source{ID: int64((i/perID)*maxSources + j)}
				}
			}
			return out
		}
		stored, added := listed(side("r")...), index(side("n")...)
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		start := time.Now()
		d := Compare(stored, added)
		elapsed := time.Since(start)
		runtime.ReadMemStats(&after)
		bytes := after.TotalAlloc - before.TotalAlloc
		t.Logf("%d per ID: %d changes in %v, %d bytes", perID, len(d.Changes), elapsed, bytes)
		if elapsed > 5*time.Second || bytes > 64<<20 {
			t.Errorf("%d per ID: %v and %d bytes for %d packages of %d sources a side", perID, elapsed, bytes, n, maxSources)
		}
	}
}
