package extindex

import (
	"cmp"
	"slices"
)

// Bounds on rename pairing, which otherwise grows with the product of both sides. A source ID
// listed by more than maxSharedBy packages on one side identifies none of them and pairs nothing;
// past maxRenamePairs candidate pairs, the remaining packages stay added or removed.
const (
	maxSharedBy    = 2
	maxRenamePairs = 20_000
)

// Stored is a package as stored for a repository: listed, or a tombstone.
type Stored struct {
	Package
	Removed bool
	Top     int64 // the highest code it was ever listed with
}

// ChangeKind is what happened to a package in a publish.
type ChangeKind string

// Change kinds, in the order Compare returns them.
const (
	Added   ChangeKind = "added"   // a pkg not stored
	Readded ChangeKind = "readded" // a tombstone listed again; Old is the tombstone
	Updated ChangeKind = "updated" // a listed pkg whose code changed
	Renamed ChangeKind = "renamed" // a removed and an added (or re-added) pkg sharing a source ID
	Removed ChangeKind = "removed" // a listed pkg missing from the index
)

func kindOrder(k ChangeKind) int {
	switch k {
	case Added:
		return 0
	case Readded:
		return 1
	case Updated:
		return 2
	case Renamed:
		return 3
	default:
		return 4
	}
}

// Change is one line of a publish.
type Change struct {
	Kind      ChangeKind
	Old       Package // the stored package; zero for Added
	New       Package // the index's package; zero for Removed
	Downgrade bool    // Updated or Renamed to a lower code
	Seen      bool    // New was listed with this code or a higher one before: no new version
}

// Diff is what a parsed index changes against the stored packages.
type Diff struct {
	Changes []Change
	// Store is every package to write as listed: added, re-added, updated and renamed ones, and
	// listed ones whose code is the same but another field changed (stored without a post).
	Store []Package
	// Remove is every listed pkg to mark removed, renamed ones included.
	Remove []string
	// Listed is how many packages are listed once the diff is applied, unparsed ones that keep
	// their stored row included.
	Listed int
	// Wait is set when any change is a downgrade: the index is held for one poll (ADR 0010 §7).
	Wait bool
}

// Compare diffs idx against stored. The version code decides: a package whose code is unchanged
// produces no change whatever else differs. An unparsed pkg keeps its stored row as it is.
func Compare(stored []Stored, idx Index) Diff {
	byPkg := make(map[string]*Stored, len(stored))
	for i := range stored {
		byPkg[stored[i].Pkg] = &stored[i]
	}
	var d Diff
	var added []Change
	listed := make(map[string]bool, len(idx.Packages)+len(idx.Unparsed))
	for _, pkg := range idx.Unparsed {
		listed[pkg] = true
	}
	for i := range idx.Packages {
		p := idx.Packages[i]
		listed[p.Pkg] = true
		s := byPkg[p.Pkg]
		switch {
		case s == nil:
			added = append(added, Change{Kind: Added, New: p})
		case s.Removed:
			added = append(added, Change{Kind: Readded, Old: s.Package, New: p, Seen: p.Code <= s.Top})
		case s.Code != p.Code:
			d.Changes = append(d.Changes, Change{Kind: Updated, Old: s.Package, New: p, Downgrade: p.Code < s.Code, Seen: p.Code <= s.Top})
			d.Wait = d.Wait || p.Code < s.Code
		case samePackage(&s.Package, &p):
			continue
		}
		d.Store = append(d.Store, p)
	}
	var removed []Package
	d.Listed = len(added)
	for i := range stored {
		s := &stored[i]
		if s.Removed {
			continue
		}
		if listed[s.Pkg] {
			d.Listed++
		} else {
			removed = append(removed, s.Package)
			d.Remove = append(d.Remove, s.Pkg)
		}
	}
	renames := pairRenames(added, removed)
	for i := range renames {
		d.Wait = d.Wait || renames[i].Downgrade
	}
	d.Changes = append(d.Changes, renames...)
	slices.SortFunc(d.Changes, func(a, b Change) int {
		return cmp.Or(cmp.Compare(kindOrder(a.Kind), kindOrder(b.Kind)), cmp.Compare(a.Pkg(), b.Pkg()))
	})
	slices.SortFunc(d.Store, func(a, b Package) int { return cmp.Compare(a.Pkg, b.Pkg) })
	slices.Sort(d.Remove)
	return d
}

// renamePair is an added and a removed package (by index) and how many source IDs they share.
type renamePair struct{ a, r, shared int }

// pairRenames pairs added and removed packages by shared source IDs, one to one, the pair with
// the most shared IDs first; it returns the renames and what stayed added or removed.
func pairRenames(added []Change, removed []Package) []Change {
	newPkgs := make([]Package, len(added))
	for i := range added {
		newPkgs[i] = added[i].New
	}
	pairs := renamePairs(newPkgs, removed)
	pairedA, pairedR := map[int]bool{}, map[int]bool{}
	out := make([]Change, 0, len(added)+len(removed))
	for _, p := range pairs {
		if !pairedA[p.a] && !pairedR[p.r] {
			pairedA[p.a], pairedR[p.r] = true, true
			old, nw := removed[p.r], newPkgs[p.a]
			out = append(out, Change{Kind: Renamed, Old: old, New: nw, Downgrade: nw.Code < old.Code, Seen: added[p.a].Seen})
		}
	}
	for i := range added {
		if !pairedA[i] {
			out = append(out, added[i])
		}
	}
	for i := range removed {
		if !pairedR[i] {
			out = append(out, Change{Kind: Removed, Old: removed[i]})
		}
	}
	return out
}

// renamePairs lists the added and removed packages sharing a source ID, most shared first, then
// by removed and added pkg. Added packages are taken in order while their candidates fit in
// maxRenamePairs; the rest get none. Work and memory are linear in the sources: an ID keeps at
// most maxSharedBy packages per side, and only IDs a removed package lists are counted.
func renamePairs(added, removed []Package) []renamePair {
	refs := sourceRefs(added, removed)
	pairs := make([]renamePair, 0, len(added))
	shared := map[int]int{}
	var ids []int64
	for a := range added {
		clear(shared)
		ids = uniqueIDs(ids, &added[a])
		for _, id := range ids {
			if e := refs[id]; e.added <= maxSharedBy && e.removed <= maxSharedBy {
				for _, r := range e.r[:e.removed] {
					shared[r]++
				}
			}
		}
		if len(pairs)+len(shared) > maxRenamePairs {
			break
		}
		for r, n := range shared {
			pairs = append(pairs, renamePair{a, r, n})
		}
	}
	slices.SortFunc(pairs, func(x, y renamePair) int {
		return cmp.Or(cmp.Compare(y.shared, x.shared),
			cmp.Compare(removed[x.r].Pkg, removed[y.r].Pkg), cmp.Compare(added[x.a].Pkg, added[y.a].Pkg))
	})
	return pairs
}

// sourceRefs counts, for each source ID a removed package lists, the added and removed packages
// listing it, keeping the first maxSharedBy removed ones.
func sourceRefs(added, removed []Package) map[int64]idRefs {
	refs := map[int64]idRefs{}
	var ids []int64
	for r := range removed {
		ids = uniqueIDs(ids, &removed[r])
		for _, id := range ids {
			e := refs[id]
			if e.removed < maxSharedBy {
				e.r[e.removed] = r
			}
			e.removed++
			refs[id] = e
		}
	}
	for a := range added {
		ids = uniqueIDs(ids, &added[a])
		for _, id := range ids {
			if e, ok := refs[id]; ok {
				e.added++
				refs[id] = e
			}
		}
	}
	return refs
}

// idRefs is how many added and removed packages list a source ID, and the first maxSharedBy
// removed ones.
type idRefs struct {
	added, removed int
	r              [maxSharedBy]int
}

// uniqueIDs refills buf with p's source IDs, each once.
func uniqueIDs(buf []int64, p *Package) []int64 {
	buf = buf[:0]
	for i := range p.Sources {
		buf = append(buf, p.Sources[i].ID)
	}
	slices.Sort(buf)
	return slices.Compact(buf)
}

func samePackage(a, b *Package) bool {
	return a.Pkg == b.Pkg && a.Name == b.Name && a.Code == b.Code && a.Version == b.Version &&
		slices.Equal(a.Langs, b.Langs) && a.Content == b.Content && a.APK == b.APK && a.Icon == b.Icon && a.Lib == b.Lib &&
		slices.Equal(a.Sources, b.Sources)
}
