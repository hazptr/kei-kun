package extmatch

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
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
	caps bool     // a name of that form is written in capitals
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
//
// A form whose last word has another spelling (otherSpelling) is found by that one too, unless
// another form or blocker is spelled that way, in one word or more; ignoring a name ignores both
// spellings, except one that is another extension's own name.
func New(exts []Extension, ignore []string) *Matcher {
	owners, blockers := owners(exts, ignore)
	caps := capitalForms(exts)
	root := &node{}
	for f, pkgs := range owners {
		if len(pkgs) > MaxShared {
			pkgs = nil
		}
		root.insert(f, pkgs, caps[f])
	}
	for f := range blockers {
		if owners[f] == nil {
			root.insert(f, nil, false)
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
	named := joinedNames(exts)
	// A joined form in either spelling, unless the ignored one is only other extensions' name.
	isIgnored := func(joined, pkg string) bool {
		o, ok := otherSpelling(joined)
		return ignored[joined] || ok && ignored[o] && (len(named[o]) == 0 || slices.Contains(named[o], pkg))
	}
	for _, e := range exts {
		for _, name := range e.Names {
			fs := forms(name)
			target := func(f string) { owners[f] = appendNew(owners[f], e.Pkg) }
			if len(fs) > 0 && isIgnored(fs[len(fs)-1], e.Pkg) {
				target = func(f string) { blockers[f] = true }
			}
			for _, f := range fs {
				target(f)
			}
		}
	}
	return owners, blockers
}

// joinedNames maps the joined form of each of exts' names, ignored or not, to its packages.
func joinedNames(exts []Extension) map[string][]string {
	named := map[string][]string{}
	for _, e := range exts {
		for _, name := range e.Names {
			if fs := forms(name); len(fs) > 0 {
				j := fs[len(fs)-1]
				named[j] = appendNew(named[j], e.Pkg)
			}
		}
	}
	return named
}

// capitalForms are the forms of exts' names written in capitals.
func capitalForms(exts []Extension) map[string]bool {
	out := map[string]bool{}
	for _, e := range exts {
		for _, name := range e.Names {
			if inCapitals(name) {
				for _, f := range forms(name) {
					out[f] = true
				}
			}
		}
	}
	return out
}

// inCapitals reports whether s has capitals and no small letter. A script without case has neither.
func inCapitals(s string) bool {
	return strings.ContainsFunc(s, unicode.IsUpper) && !strings.ContainsFunc(s, unicode.IsLower)
}

func appendNew(pkgs []string, pkg string) []string {
	if slices.Contains(pkgs, pkg) {
		return pkgs
	}
	return append(pkgs, pkg)
}

// insert adds form f, words separated by spaces, owned by pkgs; caps: one of its names is in capitals.
func (n *node) insert(f string, pkgs []string, caps bool) {
	for w := range strings.SplitSeq(f, " ") {
		if n.next == nil {
			n.next = map[string]*node{}
		}
		if n.next[w] == nil {
			n.next[w] = &node{}
		}
		n = n.next[w]
	}
	n.end, n.caps = true, caps
	if pkgs != nil {
		n.pkgs = slices.Sorted(slices.Values(pkgs))
	}
	n.size = letters(f)
}

// forms is how a name can appear in a text: its words, space-separated, and for two or more
// words also the words joined as one, last. None when the name is too short.
func forms(name string) []string {
	ws := matchWords(name)
	key, joined := strings.Join(ws, " "), strings.Join(ws, "")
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
// the earliest; the others don't count. A name's joined form also matches written as 2 to maxSplit
// words where the text shows that a name is meant (splitNames), unless a name is spelled as those
// words. A nil Matcher finds nothing.
func (m *Matcher) Find(text string) []string { return m.FindOutside(text, nil) }

// FindOutside is Find without the names that are, or are within, a name other finds in text, one that names
// nothing there (ignored, or of too many extensions) included, with or without its last s. With a nil other it is Find.
func (m *Matcher) FindOutside(text string, other *Matcher) []string {
	if m == nil {
		return nil
	}
	t := readText(text)
	found := m.find(&t)
	if len(found) == 0 {
		return nil
	}
	var taken []span
	if other != nil {
		taken = other.find(&t)
	}
	var out []string
	for _, s := range found {
		within := func(o span) bool {
			return o.start < s.end && s.start < o.end && (o.n.size >= s.n.size || o.start <= s.start && s.end <= o.end)
		}
		if slices.ContainsFunc(taken, within) {
			continue
		}
		for _, p := range s.n.pkgs {
			out = appendNew(out, p)
		}
	}
	return out
}

// screenTail is what may follow a name on a screen: a bracket (a language) or a version.
var screenTail = regexp.MustCompile(`(?:\s*(?:\([^()]*\)|\[[^\[\]]*\]|[vV]?\d+(?:\.\d+)+))+\s*$`)

// Screen returns the packages named by lines, a screen's text as read (ADR 0028 §6), in order of
// first appearance. A line is split at • and ·; a part names an extension when the whole part is
// one of its names, a bracket or a version at its end aside. A name inside a longer text names
// nothing: on a screen that is a title or a comic's lettering. Nor does one in capitals on a line that
// isn't split, unless the extension writes its name so: that is lettering or a credit. A nil Matcher
// finds nothing.
func (m *Matcher) Screen(lines []string) []string { return m.ScreenOutside(lines, nil) }

// ScreenOutside is Screen without the names other has too, as FindOutside.
func (m *Matcher) ScreenOutside(lines []string, other *Matcher) []string {
	if m == nil || m.root == nil {
		return nil
	}
	var out []string
	for _, line := range lines {
		split := strings.ContainsFunc(line, isSeparator)
		for _, part := range strings.FieldsFunc(line, isSeparator) {
			name := part
			f := m.whole(name)
			if f == nil {
				name = screenTail.ReplaceAllString(part, "")
				f = m.whole(name)
			}
			if f == nil || !split && !f.caps && inCapitals(name) || other.whole(part) != nil || other.whole(name) != nil {
				continue
			}
			for _, p := range f.pkgs {
				out = appendNew(out, p)
			}
		}
	}
	return out
}

// isSeparator reports what stands between the parts of a screen's line.
func isSeparator(r rune) bool { return r == '•' || r == '·' }

// whole is the form s is, however its words are split; nil for none, and of a nil Matcher.
func (m *Matcher) whole(s string) *node {
	if m == nil || m.root == nil {
		return nil
	}
	joined := strings.Join(matchWords(s), "")
	if joined == "" {
		return nil
	}
	return m.formEnding(m.root, []string{joined})
}

// formEnding is the form that ends with ws's last word, n being the node of those before it: as
// spelled, then as one word, else with the last word's other spelling; nil for none. "night
// mangas" is NightMangas, not Night Manga, when there are both.
func (m *Matcher) formEnding(n *node, ws []string) *node {
	w := ws[len(ws)-1]
	if f := n.next[w]; f != nil && f.end {
		return f
	}
	o, ok := otherSpelling(w)
	if !ok {
		return nil
	}
	f := n.next[o]
	if f == nil || !f.end {
		return nil
	}
	if joined := m.root.next[strings.Join(ws, "")]; joined != nil && joined.end {
		return joined
	}
	return f
}

// otherSpelling is a name's last word with its final s removed or added, for the words members
// spell either way: those ending in scan, toon, manga, manhwa, manhua or comic, less the s.
func otherSpelling(w string) (string, bool) {
	base, plural := strings.CutSuffix(w, "s")
	for _, end := range [...]string{"scan", "toon", "manga", "manhwa", "manhua", "comic"} {
		if !strings.HasSuffix(base, end) {
			continue
		}
		if plural {
			return base, true
		}
		return w + "s", true
	}
	return "", false
}

// find returns the spans that win over overlapping ones, in text order.
func (m *Matcher) find(t *text) []span {
	if m.root == nil {
		return nil
	}
	ws := t.words
	var all []span
	for i := range ws {
		n, first := m.root, len(all)
		for j := i; j < len(ws) && n != nil; j++ {
			if f := m.formEnding(n, ws[i:j+1]); f != nil {
				all = append(all, span{start: i, end: j + 1, n: f})
			}
			n = n.next[ws[j]]
		}
		all = append(all, m.splitNames(t, i, all[first:])...)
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
