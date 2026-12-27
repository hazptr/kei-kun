package antispam

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// wholeNormalize is normalize as it was before the cut at maxTextRunes: NFKC over the whole
// text, then the same folding. Texts it maps to at most maxTextRunes runes must keep their key.
func wholeNormalize(s string) string {
	s = norm.NFKC.String(s)
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Cf, r):
			continue
		case unicode.IsSpace(r):
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// adversarialTexts are the texts that cost the normaliser most: NFKC expanding U+FDFA 18 times,
// and inputs producing little output, read to the end (ideographic spaces, Hangul jamo, zero-width
// joiners, tag characters, a long combining run), each at a member's length (2000 characters)
// and Nitro's (4000).
func adversarialTexts() map[string]string {
	pieces := map[string]string{
		"U+FDFA":           "\ufdfa",
		"U+3000":           "\u3000",
		"Hangul jamo":      "\u1100\u1161\u11a8",
		"ZWJ":              "\u200d",
		"tag characters":   "\U000e0041",
		"combining run":    "\u0301",
		"spaced combining": "a\u0301\u0302\u0303 ",
	}
	out := map[string]string{}
	for name, p := range pieces {
		for _, n := range []int{2000, 4000} {
			k := utf8.RuneCountInString(p)
			text := strings.Repeat(p, n/k)
			if name == "combining run" {
				text = "a" + text[len(p):]
			}
			out[name+" "+map[int]string{2000: "member", 4000: "Nitro"}[n]] = text
		}
	}
	return out
}

// TestNormalizeKeepsTodaysKey: every text whose normalised form is at most maxTextRunes runes,
// trailing ignorables included, gets the key it had before the cut.
func TestNormalizeKeepsTodaysKey(t *testing.T) {
	t.Parallel()
	exact := strings.Repeat("ab", maxTextRunes/2)
	texts := make([]string, 0, 2010)
	texts = append(texts,
		exact,
		exact+"   \u200b\u200d\t\n\u3000",
		exact+"\U000e0041\U000e0042",
		strings.Repeat("é", maxTextRunes-1)+"e\u0301",
		strings.Repeat("Ｆ", maxTextRunes),
		strings.Repeat("\ufdfa", maxTextRunes/18),
		strings.Repeat("x ", maxTextRunes/2),
		strings.Repeat(" y", maxTextRunes/2),
		strings.Repeat("\u3000", 4000)+"z",
		strings.Repeat("\u200d", 4000)+strings.Repeat("q", maxTextRunes),
	)
	alphabet := []rune("aZ ﬁé\u0301\u200b\u3000\t𝐟Σ\ufdfa\u1100\u1161\U000e0041.ﾊﾟ")
	rng := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		var b strings.Builder
		for range rng.IntN(1200) {
			b.WriteRune(alphabet[rng.IntN(len(alphabet))])
		}
		texts = append(texts, b.String())
	}
	checked := 0
	for _, s := range texts {
		want := wholeNormalize(s)
		if utf8.RuneCountInString(want) > maxTextRunes {
			continue
		}
		checked++
		if got := normalized(s); got != want {
			t.Errorf("normalize(%q) = %q, want %q", s, got, want)
		}
		wantKey := []string(nil)
		if want != "" {
			wantKey = []string{"text:" + want}
		}
		if got := MessageKeys(s, nil, 1); len(got) != len(wantKey) || (len(got) == 1 && got[0] != wantKey[0]) {
			t.Errorf("MessageKeys(%q) = %q, want %q", s, got, wantKey)
		}
	}
	if checked < len(texts)/3 {
		t.Fatalf("only %d texts at most %d runes checked", checked, maxTextRunes)
	}
}

// TestTextKeyCut: a text past maxTextRunes is keyed by its prefix and a hash of the raw rest,
// starting at the segment being cut.
func TestTextKeyCut(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("free nitro ", 150) // 1650 runes
	key := func(s string) string {
		t.Helper()
		k := MessageKeys(s, nil, 5000) // a cut text counts whatever the minimum
		if len(k) != 1 {
			t.Fatalf("MessageKeys(%.20q...) = %q, want one key", s, k)
		}
		return k[0]
	}
	base := key(long)
	if prefix := "text:" + wholeNormalize(long)[:maxTextRunes] + ":"; !strings.HasPrefix(base, prefix) || len(base) <= len(prefix) {
		t.Fatalf("key = %q, want the %d-rune prefix and a hash", base, maxTextRunes)
	}
	if got := normalized(long); got != wholeNormalize(long)[:maxTextRunes] {
		t.Errorf("normalize = %q, want the prefix", got)
	}
	same := []struct{ name, text string }{
		{"identical copy", long},
		{"prefix in upper case", strings.ToUpper(long[:500]) + long[500:]},
		{"invisible characters in the prefix", "\u200b" + long[:100] + "\u200d\u2060" + long[100:]},
		{"extra whitespace in the prefix", strings.Replace(long, " ", "   ", 3)},
	}
	for _, c := range same {
		if got := key(c.text); got != base {
			t.Errorf("%s: key differs", c.name)
		}
	}
	differ := []struct{ name, text string }{
		{"a letter after the cut", long[:1500] + "X" + long[1501:]},
		{"case after the cut", long[:1500] + strings.ToUpper(long[1500:])},
		{"longer", long + "more"},
		{"different prefix", "x" + long},
	}
	for _, c := range differ {
		if got := key(c.text); got == base {
			t.Errorf("%s: key the same", c.name)
		}
	}

	// The segment being cut goes whole into the rest: here the 1025th rune is the base of a
	// combining sequence, so a different accent on it changes the key.
	head := strings.Repeat("a", maxTextRunes)
	if key(head+"e\u0301tail") == key(head+"e\u0300tail") {
		t.Error("an accent on the cut rune was lost")
	}
	if text, cut, rest := normalize(head + "e\u0301tail"); !cut || rest != "e\u0301tail" || text != head {
		t.Errorf("text %q..., rest = %q; want the whole segments, and the rest from the cut segment", text[:10], rest)
	}
	// A segment cut partway (U+FDFA's 18 runes, from rune 1023) is left out of the prefix whole.
	short := strings.Repeat("a", maxTextRunes-1)
	if text, cut, rest := normalize(short + "\ufdfa!"); !cut || text != short || rest != "\ufdfa!" {
		t.Errorf("text of %d runes, rest %q; want %d runes and the whole U+FDFA in the rest",
			len(text), rest, len(short))
	}
}

// BenchmarkNormalizeAdversarial measures the text key of the costliest texts; TestScaleNormalize
// holds each to 0.5 ms and 16 KiB.
func BenchmarkNormalizeAdversarial(b *testing.B) {
	for name, text := range adversarialTexts() {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				MessageKeys(text, nil, 10)
			}
		})
	}
}

// normalized is normalize's text.
func normalized(s string) string {
	t, _, _ := normalize(s)
	return t
}

// TestNormalizeUnseen: characters nobody sees don't tell copies apart, and an emoji stays itself.
func TestNormalizeUnseen(t *testing.T) {
	t.Parallel()
	const base = "free nitro here"
	for name, s := range map[string]string{
		"grapheme joiner":         "fr\u034fee ni\u034f\u034ftro here\u034f",
		"variation selectors":     "fr\ufe0fee\ufe0f nitro\U000e0100 here\ufe0e",
		"Mongolian selector":      "free\u180b nitro here",
		"Khmer vowel":             "free nitro\u17b4 here",
		"braille blanks":          "\u2800free\u2800\u2800nitro \u2800here\u2800",
		"Hangul fillers":          "\u3164free\u3164nitro\uffa0\uffa0here\u115f\u1160",
		"other unassigned hidden": "free nitro here\U000e0fff\u2065",
	} {
		if got := normalized(s); got != base {
			t.Errorf("%s: normalize(%q) = %q, want %q", name, s, got, base)
		}
	}
	emoji := []string{"❤️", "⭐️", "1️⃣", "2️⃣", "#️⃣", "🏴‍☠️", "🏳️‍🌈", "👍🏽", "👍🏿", "©️"}
	seen := map[string]string{}
	for _, e := range emoji {
		n := normalized(e)
		if n == "" || seen[n] != "" {
			t.Errorf("normalize(%q) = %q, as %q; want its own", e, n, seen[n])
		}
		seen[n] = e
		if got := len(MessageKeys(strings.Repeat(e, 3), nil, 3)); got != 1 {
			t.Errorf("three %q: %d keys, want 1", e, got)
		}
	}
}
