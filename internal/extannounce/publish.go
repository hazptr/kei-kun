package extannounce

import (
	"bytes"
	"cmp"
	"slices"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/extindex"
)

// publish is a change set as its post and its list show it. It is read-only once built: a kept
// one is shared by every press.
type publish struct {
	changes []extindex.Change // in the post's order, unknown kinds left out
	// omitted counts by kind the changes that weren't stored (the change log's cap).
	omitted map[extindex.ChangeKind]int
	// listed is how many packages the repository listed after the publish; 0 unknown.
	listed int
}

// newPublish orders changes, which it takes over, as the post does: by section, then by name in
// English collation (the old name for a rename), then pkg. The list keeps the post's order in
// every locale.
func newPublish(changes []extindex.Change, omitted map[extindex.ChangeKind]int, listed int) *publish {
	type keyed struct {
		section int
		name    []byte
		at      int
	}
	coll := collate.New(language.English)
	var buf collate.Buffer
	order := sectionKeys()
	ks := make([]keyed, 0, len(changes))
	for i := range changes {
		if s := slices.Index(order, sectionKey(changes[i].Kind)); s >= 0 {
			ks = append(ks, keyed{s, coll.KeyFromString(&buf, extindex.ShownName(sortedBy(&changes[i]))), i})
		}
	}
	slices.SortFunc(ks, func(a, b keyed) int {
		return cmp.Or(cmp.Compare(a.section, b.section), bytes.Compare(a.name, b.name),
			cmp.Compare(changes[a.at].Pkg(), changes[b.at].Pkg()), cmp.Compare(a.at, b.at))
	})
	p := &publish{changes: make([]extindex.Change, len(ks)), omitted: omitted, listed: listed}
	for i, k := range ks {
		p.changes[i] = changes[k.at]
	}
	return p
}

// sortedBy is the package whose name orders a line: the old one for a rename or a removal.
func sortedBy(c *extindex.Change) *extindex.Package {
	if c.Kind == extindex.Renamed {
		return &c.Old
	}
	return c.Shown()
}

// omittedOf is how many of the section key's changes weren't stored.
func (p *publish) omittedOf(key string) int {
	n := 0
	for kind, k := range p.omitted {
		if sectionKey(kind) == key {
			n += max(k, 0)
		}
	}
	return n
}

// count is the section key's changes, filters aside, the omitted ones included.
func (p *publish) count(key string) int {
	n := p.omittedOf(key)
	for i := range p.changes {
		if sectionKey(p.changes[i].Kind) == key {
			n++
		}
	}
	return n
}

// total is every change of the publish, the omitted ones included.
func (p *publish) total() int {
	n := len(p.changes)
	for _, k := range p.omitted {
		n += k
	}
	return n
}
