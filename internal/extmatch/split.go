package extmatch

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxSplit is the most words a one-word name is found written as.
const maxSplit = 4

// maxRest bounds the text after a name that is searched for "extension".
const maxRest = 64

// extensionAfter is "extension" or the like right after a name, in the same sentence; versions and
// languages in brackets may stand between.
var extensionAfter = regexp.MustCompile(`^(?:[^\n.,;!?\pL\pN]*(?:[(\[][a-z]{2,10}(?:-[a-z0-9]{2,4})?[)\]]|(?:v ?)?\d+(?:\.\d+)+))*` +
	`[^\n.,;!?\pL\pN]*(?:extension|ext|source)(?:[^\pL\pM\pN]|$)`)

// text is what Find reads of a text: its words folded, and what folding and splitting lose.
type text struct {
	words []string
	// capital reports whether a word starts with a capital, in a line that isn't shouted: half its
	// words or more have a small letter.
	capital []bool
	gaps    []string // what stands before each word
	rest    []string // what stands after each word, at most maxRest bytes
}

// readText reads s.
func readText(s string) text {
	n := NewNormalizer()
	n.fold(s)
	folded := splitVersions(n.nfc)
	spans := wordSpans(folded)
	t := text{words: make([]string, len(spans)), capital: make([]bool, len(spans)), gaps: make([]string, len(spans)), rest: make([]string, len(spans))}
	end := 0
	for i, sp := range spans {
		t.words[i], t.gaps[i] = folded[sp[0]:sp[1]], folded[end:sp[0]]
		end = sp[1]
		t.rest[i] = folded[end:min(end+maxRest, len(folded))]
	}
	raw := splitVersions(n.nfkc)
	rawSpans := wordSpans(raw)
	if len(rawSpans) != len(spans) { // folding made a letter of a rare mark: no capitals then
		return t
	}
	line, lower := 0, 0 // the line's first word, and how many of its words have a small letter
	for i, sp := range rawSpans {
		if strings.Contains(t.gaps[i], "\n") {
			line, lower = i, 0
		}
		w := raw[sp[0]:sp[1]]
		r, _ := utf8.DecodeRuneInString(w)
		t.capital[i] = unicode.IsUpper(r)
		if strings.ContainsFunc(w, unicode.IsLower) {
			lower++
		}
		ends := i+1 == len(spans) || strings.Contains(t.gaps[i+1], "\n")
		if ends && 2*lower < i+1-line {
			clear(t.capital[line : i+1])
		}
	}
	return t
}

// splitNames are the one-word names written as several words from word i on. spelled are the forms
// found there as they are spelled: they win over a name joined from the same words.
func (m *Matcher) splitNames(t *text, i int, spelled []span) []span {
	var out []span
	for j := i + 1; j < min(i+maxSplit, len(t.words)) && t.adjoins(j); j++ {
		if slices.ContainsFunc(spelled, func(s span) bool { return s.end == j+1 }) {
			continue
		}
		if f := m.splitName(t, i, j+1); f != nil {
			out = append(out, span{start: i, end: j + 1, n: f})
		}
	}
	return out
}

// splitName is the one-word name words [i, j) of t are when joined; nil for none, or when nothing
// says a name is meant: "the sample here" isn't "Samplehere". What says so is a capital on each word,
// "extension" or "source" beside them, or a last word only a group's name ends in.
func (m *Matcher) splitName(t *text, i, j int) *node {
	if !t.capitals(i, j) && !t.beside(i, j) && !t.group(i, j) {
		return nil
	}
	switch t.words[j-1] {
	case "a", "an", "the": // of what follows: "a source"
		return nil
	}
	for _, w := range t.words[i:j] {
		if !everyday(w) {
			return m.formEnding(m.root, []string{strings.Join(t.words[i:j], "")})
		}
	}
	return nil
}

// adjoins reports whether word i follows the one before as words of one name do.
func (t *text) adjoins(i int) bool {
	g := t.gaps[i]
	return g == "-" || g == "_" || strings.Trim(g, " ") == ""
}

// capitals reports whether words [i, j) each start with a capital or a digit, one with a capital.
func (t *text) capitals(i, j int) bool {
	found := false
	for k := i; k < j; k++ {
		r, _ := utf8.DecodeRuneInString(t.words[k])
		if !t.capital[k] && !unicode.IsDigit(r) {
			return false
		}
		found = found || t.capital[k]
	}
	return found
}

// beside reports whether "extension" or the like stands right before or after words [i, j), in the
// same sentence.
func (t *text) beside(i, j int) bool {
	if extensionAfter.MatchString(t.rest[j-1]) {
		return true
	}
	if i == 0 || strings.ContainsAny(t.gaps[i], "\n.,;!?") {
		return false
	}
	w := t.words[i-1]
	return w == "extension" || w == "ext" || w == "source"
}

// group reports whether words [i, j) end as a group's name does, after MinLetters letters or more.
func (t *text) group(i, j int) bool {
	switch strings.TrimSuffix(t.words[j-1], "s") {
	case "scan", "scanlation", "scantrad", "fansub", "translation":
	default:
		return false
	}
	n := 0
	for _, w := range t.words[i : j-1] {
		n += letters(w)
	}
	return n >= MinLetters
}

// everyday reports the words that name nothing among themselves, capitals or not: "All Manga",
// "read manga extension", "good scans". A number is one: "90 Manga" counts them.
func everyday(w string) bool {
	if !strings.ContainsFunc(w, func(r rune) bool { return !unicode.IsDigit(r) }) {
		return true
	}
	switch w {
	case "a", "all", "an", "any", "i", "in", "it", "me", "my", "no", "of", "on", "one", "or", "the",
		"to", "why", "best", "fast", "free", "full", "good", "hot", "next", "online", "super", "top",
		"go", "like", "look", "read", "now", "time", "today", "comic", "comics", "doujin", "hentai",
		"manga", "mangas", "manhua", "manhuas", "manhwa", "manhwas", "novel", "raw", "toon", "toons",
		"web", "webtoon", "yaoi", "yuri", "home", "image", "list", "scan", "scans":
		return true
	}
	return false
}
