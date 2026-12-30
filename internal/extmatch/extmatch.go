// Package extmatch finds extension names in free text (ADR 0011 §8): the types the GitHub issue
// index and the extension repositories share, the name rules (Names), normalising (Normalize)
// and the Matcher. Each consumer declares the interface it needs over these types. A leaf
// package: it imports only the standard library and golang.org/x/text.
//
// Consumers remove ADR 0011 §6's skipped text (code, quotes, spoilers, links, mentions, custom
// emoji, timestamps) before Find: the matcher reads every word it is given. Callers bound the
// input (a message at most 4000 characters, a title 256, a form value 300); the work is linear
// in the text's words times the longest name's.
//
// Names match whole words, so a name inside unspaced Chinese, Japanese or Thai text isn't
// found, and most such names are under the minimum length: hints miss them.
package extmatch

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// Extension is one listed package and the names members use for it.
type Extension struct {
	Pkg   string
	Names []string // Names(name, sourceNames)
}

// Names lists the names members use for a package: its name, or for a v1 name "App: Name" the
// part after the first colon followed by white space (a no-break space included), and each
// source's name. Names that normalise alike are kept once, the first given. Names with no
// words are left out, so "App: !!!" gives no name of its own (the prefix isn't used instead).
func Names(name string, sourceNames []string) []string {
	if after, ok := cutAppPrefix(name); ok {
		name = after
	}
	out := make([]string, 0, 1+len(sourceNames))
	seen := make(map[string]bool, 1+len(sourceNames))
	for _, n := range append([]string{name}, sourceNames...) {
		key := Normalize(n)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, n)
	}
	return out
}

// cutAppPrefix returns what follows name's first colon that white space follows, trimmed.
func cutAppPrefix(name string) (string, bool) {
	for i, r := range name {
		if r != ':' {
			continue
		}
		rest := name[i+1:]
		if t := strings.TrimLeftFunc(rest, unicode.IsSpace); t != rest {
			return strings.TrimSpace(t), true
		}
	}
	return "", false
}

// Normalize returns the words of s, folded, joined by single spaces. Two names are the same name
// when their Normalize is equal. Normalize isn't idempotent (case folding maps Cherokee lower
// case to upper case and back), so compare values normalised once from the raw text.
func Normalize(s string) string {
	return string(NewNormalizer().Append(nil, s))
}

// Normalizer is Normalize with buffers it reuses, for a caller normalising many strings in a
// row (a scan over a member list): after the first few calls, Append allocates only when dst
// must grow. Not safe for concurrent use; make one per goroutine.
type Normalizer struct {
	// caser is cases.Fold, boxed once: passing the Caser value as a Transformer would box it
	// on every call.
	caser transform.Transformer
	// iter applies a normalisation form; reused, it keeps its reorder buffer (norm.Form.Append
	// allocates one a call).
	iter                                  norm.Iter
	visible, nfkc, folded, nfd, bare, nfc []byte
}

// apply appends src in form f to out.
func (n *Normalizer) apply(f norm.Form, out, src []byte) []byte {
	n.iter.Init(f, src)
	for !n.iter.Done() {
		out = append(out, n.iter.Next()...)
	}
	return out
}

// NewNormalizer returns a Normalizer.
func NewNormalizer() *Normalizer { return &Normalizer{caser: cases.Fold()} }

// Append appends Normalize(s) to dst. It folds trivially different spellings together: format
// characters and variation selectors removed, then NFKC, case folding, and the accents of
// Latin, Greek and Cyrillic letters stripped; then it keeps the words, joined by single spaces.
func (n *Normalizer) Append(dst []byte, s string) []byte {
	n.fold(s)
	return appendWords(dst, n.nfc)
}

// fold makes trivially different spellings equal, into n.nfc: format characters and variation
// selectors removed, then NFKC, case folding, and the accents of Latin, Greek and Cyrillic
// letters stripped. A Caser is stateful, so each Normalizer has its own: Find runs on concurrent
// handlers.
func (n *Normalizer) fold(s string) {
	n.visible = n.visible[:0]
	for _, r := range s {
		if !isInvisible(r) {
			n.visible = utf8.AppendRune(n.visible, r)
		}
	}
	n.nfkc = n.apply(norm.NFKC, n.nfkc[:0], n.visible)
	n.caser.Reset()
	// Folding valid UTF-8 can't fail; a Caser's only error is a short destination, which
	// transform.Append grows.
	n.folded, _, _ = transform.Append(n.caser, n.folded[:0], n.nfkc)
	n.stripAccents()
}

// gluedVersion is a version, numbers joined by dots, right after a letter.
var gluedVersion = regexp.MustCompile(`(\p{L}\p{M}*)(\d+(?:\.\d+)+)`)

// splitVersions is normalised text b with a version glued to a word split off it.
func splitVersions(b []byte) string {
	return gluedVersion.ReplaceAllString(string(b), "${1} ${2}")
}

// matchWords is the words of s as names are matched: Normalize's, a version glued to a word
// split off it first ("Examplescans1.4.24").
func matchWords(s string) []string {
	return readText(s).words
}

// stripAccents drops the nonspacing marks on Latin, Greek and Cyrillic letters of n.folded into
// n.nfc, where members often leave accents out ("Cafe" for "Café"). Other scripts keep theirs:
// their marks are often vowels.
func (n *Normalizer) stripAccents() {
	n.nfd = n.apply(norm.NFD, n.nfd[:0], n.folded)
	n.bare = n.bare[:0]
	accented := false // the last base rune is a letter whose accents are stripped
	for i := 0; i < len(n.nfd); {
		r, size := utf8.DecodeRune(n.nfd[i:])
		i += size
		if unicode.Is(unicode.Mn, r) {
			if accented {
				continue
			}
		} else {
			accented = unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic)
		}
		n.bare = utf8.AppendRune(n.bare, r)
	}
	n.nfc = n.apply(norm.NFC, n.nfc[:0], n.bare)
}

// isInvisible reports format characters (zero-width spaces and joiners, directional marks, soft
// hyphens), variation selectors and the combining grapheme joiner. Matching isn't display: a
// name with one inside reads the same.
func isInvisible(r rune) bool {
	return unicode.Is(unicode.Cf, r) ||
		r >= 0xFE00 && r <= 0xFE0F || r >= 0xE0100 && r <= 0xE01EF || r == 0x034F
}

// appendWords appends the words of folded text b to dst, joined by single spaces: a word is a
// letter or digit, then letters, digits and marks. Marks continue a word but never start one;
// scripts such as Devanagari write vowels as marks that NFKC can't compose into the letter.
func appendWords(dst, b []byte) []byte {
	start := len(dst)
	inWord := false
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if !inWord && len(dst) > start {
				dst = append(dst, ' ')
			}
			inWord = true
		case unicode.IsMark(r) && inWord:
		default:
			inWord = false
			i += size
			continue
		}
		dst = append(dst, b[i:i+size]...)
		i += size
	}
	return dst
}

// wordSpans are the bounds of the words of normalised text: a letter or digit, then letters, digits
// and marks. Marks continue a word but never start one; scripts such as Devanagari write vowels as
// marks that NFKC can't compose into the letter.
func wordSpans(s string) [][2]int {
	var out [][2]int
	start := -1
	for i, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if start < 0 {
				start = i
			}
			continue
		case unicode.IsMark(r) && start >= 0:
			continue
		}
		if start >= 0 {
			out = append(out, [2]int{start, i})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, [2]int{start, len(s)})
	}
	return out
}

// letters counts the letters and digits of s, marks left out.
func letters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// Key is name normalised (Normalize) without its spaces: "Example Scans" and "ExampleScans" have one.
func Key(name string) string { return strings.ReplaceAll(Normalize(name), " ", "") }
