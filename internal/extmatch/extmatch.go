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
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Extension is one listed package and the names members use for it.
type Extension struct {
	Pkg   string
	Names []string // Names(name, sourceNames)
}

// Issue is one open issue that names an extension.
type Issue struct {
	Repo    string // owner/name
	Number  int
	Title   string
	URL     string
	Updated time.Time
}

// Issues is a count of matching open issues and the newest few.
type Issues struct {
	Count int
	Top   []Issue // at most 3, newest updated first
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
	return strings.Join(words(fold(s)), " ")
}

// fold makes trivially different spellings equal: format characters and variation selectors
// removed, then NFKC, case folding, and the accents of Latin, Greek and Cyrillic letters
// stripped. A Caser is stateful, so each call makes its own: Find runs on concurrent handlers.
func fold(s string) string {
	s = strings.Map(func(r rune) rune {
		if isInvisible(r) {
			return -1
		}
		return r
	}, s)
	s = cases.Fold().String(norm.NFKC.String(s))
	return stripAccents(s)
}

// isInvisible reports format characters (zero-width spaces and joiners, directional marks, soft
// hyphens), variation selectors and the combining grapheme joiner. Matching isn't display: a
// name with one inside reads the same.
func isInvisible(r rune) bool {
	return unicode.Is(unicode.Cf, r) ||
		r >= 0xFE00 && r <= 0xFE0F || r >= 0xE0100 && r <= 0xE01EF || r == 0x034F
}

// stripAccents drops the nonspacing marks on Latin, Greek and Cyrillic letters, where members
// often leave accents out ("Cafe" for "Café"). Other scripts keep theirs: their marks are often
// vowels.
func stripAccents(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	accented := false // the last base rune is a letter whose accents are stripped
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			if accented {
				continue
			}
		} else {
			accented = unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic)
		}
		b.WriteRune(r)
	}
	return norm.NFC.String(b.String())
}

// words splits folded text into words: a letter or digit, then letters, digits and marks. Marks
// continue a word but never start one; scripts such as Devanagari write vowels as marks that
// NFKC can't compose into the letter.
func words(s string) []string {
	var out []string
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
			out = append(out, s[start:i])
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, s[start:])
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
