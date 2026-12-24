package extmatch

import (
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// referenceNormalize is Normalize as first written (string at each step), kept to pin the
// Normalizer's buffered steps to it.
func referenceNormalize(s string) string {
	s = strings.Map(func(r rune) rune {
		if isInvisible(r) {
			return -1
		}
		return r
	}, s)
	s = cases.Fold().String(norm.NFKC.String(s))
	var b strings.Builder
	accented := false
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
	folded := norm.NFC.String(b.String())
	spans := wordSpans(folded)
	ws := make([]string, 0, len(spans))
	for _, sp := range spans {
		ws = append(ws, folded[sp[0]:sp[1]])
	}
	return strings.Join(ws, " ")
}

// normalizerCorpus mixes scripts, marks, expansions and invisible characters, long before
// short, so a buffer left longer by one call would show in the next.
func normalizerCorpus() []string {
	return []string{
		strings.Repeat("ﷺ", 12), "x", "  Example-SCANS!! ", "Ｅｘａｍｐｌｅ　Ｓｃａｎｓ１２", "Café Noir",
		"CAFÉ NOIR", "İZMİR", "ΚΑΦΈΣ", "καφές", "Ёжик", "STRAẞE Comics", "हिन्दी कॉमिक", "x ुabcd",
		"Exam\u200bple", "Exam\ufe0fple\U000E0100 Sam\u034fple", "𝓢𝓪𝓶 ﬁne", "安奈子 ｶﾀｶﾅ", "Сафе", "Ǆungla",
		"́́a", "á́́", "ᏣᎳᎩ", "", "Ⅻ ①②", "ﾊﾟｰﾃｨ", "Ⓐⓑ", "a_b-c.d",
	}
}

// TestNormalizerReuse: one Normalizer appending the corpus twice in a row gives the reference
// result for each, after the dst it is given.
func TestNormalizerReuse(t *testing.T) {
	t.Parallel()
	n := NewNormalizer()
	corpus := normalizerCorpus()
	for range 2 {
		for _, s := range corpus {
			got := string(n.Append([]byte("prefix:"), s))
			if want := "prefix:" + referenceNormalize(s); got != want {
				t.Errorf("Append(%q) = %q, want %q", s, got, want)
			}
		}
	}
}

// TestNormalizerAllocs: once its buffers have grown, Append allocates nothing into a dst with
// room.
//
//nolint:paralleltest // testing.AllocsPerRun panics in a parallel test
func TestNormalizerAllocs(t *testing.T) {
	n := NewNormalizer()
	corpus := normalizerCorpus()
	dst := make([]byte, 0, 4096)
	for _, s := range corpus {
		n.Append(dst, s)
	}
	allocs := testing.AllocsPerRun(10, func() {
		for _, s := range corpus {
			n.Append(dst[:0], s)
		}
	})
	if allocs != 0 {
		t.Errorf("%v allocations a pass, want 0", allocs)
	}
}
