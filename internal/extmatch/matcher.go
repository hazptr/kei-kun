package extmatch

import (
	"slices"
	"strings"
)

// Limits of the false-positive controls (ADR 0011 §8).
const (
	// MinLetters is the fewest letters and digits a name needs, counted in its joined form.
	MinLetters = 4
	// MaxShared is the most extensions one form may belong to before it is dropped as ambiguous.
	MaxShared = 3
)

// Matcher finds the extensions a text names. It is immutable once built and safe for concurrent
// use.
type Matcher struct {
	root *node
}

// node is a trie over words: a form is the path of its words.
type node struct {
	next map[string]*node
	end  bool     // a form ends here
	pkgs []string // the packages of that form, sorted; none for a blocker
	size int      // letters and digits of that form
}

// span is one form found in a text, over words [start, end).
type span struct {
	start, end int
	n          *node
}

// New builds a matcher over exts. A name matches as its word sequence and, with two or more
// words, as one word of them joined. A name is dropped when its joined form has fewer than
// MinLetters letters and digits, or equals the joined form of an ignore entry (so ignoring
// "Example Scans" or "ExampleScans" drops both names). A form more than MaxShared extensions
// have is dropped.
//
// Dropped forms, and the forms of ignore entries, stay as blockers: they win their span over
// shorter names and name nothing. Text naming an ambiguous "Example Scans" doesn't name the
// extension called "Example".
func New(exts []Extension, ignore []string) *Matcher {
	owners, blockers := owners(exts, ignore)
	root := &node{}
	for f, pkgs := range owners {
		if len(pkgs) > MaxShared {
			pkgs = nil
		}
		root.insert(f, pkgs)
	}
	for f := range blockers {
		if owners[f] == nil {
			root.insert(f, nil)
		}
	}
	return &Matcher{root: root}
}

// owners maps each form of exts' names that isn't ignored to its packages, each once, and
// lists the forms of ignored names and of the ignore entries.
func owners(exts []Extension, ignore []string) (owners map[string][]string, blockers map[string]bool) {
	ignored := map[string]bool{} // joined forms
	blockers = map[string]bool{}
	for _, s := range ignore {
		fs := forms(s)
		for _, f := range fs {
			blockers[f] = true
		}
		if len(fs) > 0 {
			ignored[fs[len(fs)-1]] = true
		}
	}
	owners = map[string][]string{}
	for _, e := range exts {
		for _, name := range e.Names {
			fs := forms(name)
			target := func(f string) { owners[f] = appendNew(owners[f], e.Pkg) }
			if len(fs) > 0 && ignored[fs[len(fs)-1]] {
				target = func(f string) { blockers[f] = true }
			}
			for _, f := range fs {
				target(f)
			}
		}
	}
	return owners, blockers
}

func appendNew(pkgs []string, pkg string) []string {
	if slices.Contains(pkgs, pkg) {
		return pkgs
	}
	return append(pkgs, pkg)
}

// insert adds form f, words separated by spaces, owned by pkgs.
func (n *node) insert(f string, pkgs []string) {
	for w := range strings.SplitSeq(f, " ") {
		if n.next == nil {
			n.next = map[string]*node{}
		}
		if n.next[w] == nil {
			n.next[w] = &node{}
		}
		n = n.next[w]
	}
	n.end = true
	if pkgs != nil {
		n.pkgs = slices.Sorted(slices.Values(pkgs))
	}
	n.size = letters(f)
}

// forms is how a name can appear in a text: its words, space-separated, and for two or more
// words also the words joined as one, last. None when the name is too short.
func forms(name string) []string {
	key := Normalize(name)
	joined := strings.ReplaceAll(key, " ", "")
	if letters(joined) < MinLetters {
		return nil
	}
	if joined == key {
		return []string{key}
	}
	return []string{key, joined}
}

// Find returns the packages text names, in order of first appearance. Names match whole words.
// Where found forms overlap (blockers included), the longest in letters and digits wins, then
// the earliest; the others don't count. A nil Matcher finds nothing.
func (m *Matcher) Find(text string) []string {
	if m == nil {
		return nil
	}
	var out []string
	for _, s := range m.find(words(fold(text))) {
		for _, p := range s.n.pkgs {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// find returns the spans that win over overlapping ones, in text order.
func (m *Matcher) find(ws []string) []span {
	if m.root == nil {
		return nil
	}
	var all []span
	for i := range ws {
		n := m.root
		for j := i; j < len(ws) && n.next != nil; j++ {
			n = n.next[ws[j]]
			if n == nil {
				break
			}
			if n.end {
				all = append(all, span{start: i, end: j + 1, n: n})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b span) int {
		return b.n.size - a.n.size // all is in start order already: ties keep the earliest
	})
	taken := make([]bool, len(ws))
	var won []span
	for _, s := range all {
		if slices.Contains(taken[s.start:s.end], true) {
			continue
		}
		for i := s.start; i < s.end; i++ {
			taken[i] = true
		}
		won = append(won, s)
	}
	slices.SortFunc(won, func(a, b span) int { return a.start - b.start })
	return won
}
