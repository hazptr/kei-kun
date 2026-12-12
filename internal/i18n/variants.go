package i18n

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// maxVariants caps the argument sets Variants returns.
const maxVariants = 1024

// Variants returns argument sets that, rendered in tag, reach every case of every plural and
// select in m that tag can reach: "=N" by N, a plural category by a number in it (none for a
// category tag lacks, or "one" when "=1" takes its only number), a select key by itself ("other"
// by "other"), every combination of them; other arguments are "value" ({name}) or 2. complete
// is false when there were more than 1024 sets and only the first 1024 are returned.
func Variants(m *msgfmt.Message, tag language.Tag) (sets [][]msgfmt.Arg, complete bool) {
	names, values := caseValues(m, tag)
	sets = [][]msgfmt.Arg{nil}
	for _, name := range names {
		next := make([][]msgfmt.Arg, 0, len(sets)*len(values[name]))
		for _, set := range sets {
			for _, v := range values[name] {
				if len(next) == maxVariants {
					return next, false
				}
				next = append(next, append(slices.Clip(set), msgfmt.Arg{Name: name, Value: v}))
			}
		}
		sets = next
	}
	return sets, true
}

// caseValues are m's argument names in pattern order and the values Variants tries for each.
func caseValues(m *msgfmt.Message, tag language.Tag) ([]string, map[string][]any) {
	var names []string
	values := map[string][]any{}
	for _, ph := range m.Placeholders() {
		if _, seen := values[ph.Name]; !seen {
			names = append(names, ph.Name)
			values[ph.Name] = nil
		}
		var vs []any
		switch ph.Kind {
		case msgfmt.Plural:
			vs = pluralValues(ph.Cases, tag)
		case msgfmt.Select:
			for _, key := range ph.Cases {
				vs = append(vs, key)
			}
		default:
		}
		for _, v := range vs {
			if !slices.Contains(values[ph.Name], v) {
				values[ph.Name] = append(values[ph.Name], v)
			}
		}
	}
	for _, ph := range m.Placeholders() {
		if len(values[ph.Name]) == 0 {
			if ph.Kind == msgfmt.Plain {
				values[ph.Name] = []any{"value"}
			} else {
				values[ph.Name] = []any{2}
			}
		}
	}
	return names, values
}

// pluralValues are the numbers that pick each of a plural's cases in tag.
func pluralValues(cases []string, tag language.Tag) []any {
	var exact []int64
	for _, c := range cases {
		if n, ok := strings.CutPrefix(c, "="); ok {
			v, _ := strconv.ParseInt(n, 10, 64)
			exact = append(exact, v)
		}
	}
	out := make([]any, 0, len(cases))
	for _, c := range cases {
		if c[0] == '=' {
			continue
		}
		if v, ok := numberIn(c, tag, exact); ok {
			out = append(out, v)
		}
	}
	for _, v := range exact {
		out = append(out, v)
	}
	return out
}

// numberIn finds a number whose plural category in tag is category and that no exact case
// takes: an integer up to 200 or a power of ten up to a million, else 0.5 or 1.5.
func numberIn(category string, tag language.Tag, exact []int64) (any, bool) {
	ints := make([]int, 0, 205)
	for i := range 201 {
		ints = append(ints, i)
	}
	ints = append(ints, 1000, 10_000, 100_000, 1_000_000)
	for _, i := range ints {
		if !slices.Contains(exact, int64(i)) && formName(plural.Cardinal.MatchPlural(tag, i, 0, 0, 0, 0)) == category {
			return i, true
		}
	}
	for _, i := range []int{0, 1} {
		if formName(plural.Cardinal.MatchPlural(tag, i, 1, 1, 5, 5)) == category {
			return float64(i) + 0.5, true
		}
	}
	return nil, false
}

func formName(f plural.Form) string {
	switch f {
	case plural.Zero:
		return "zero"
	case plural.One:
		return "one"
	case plural.Two:
		return "two"
	case plural.Few:
		return "few"
	case plural.Many:
		return "many"
	default:
		return "other"
	}
}

// MarkupAcrossCases lists the text of m the pseudo-locale treats differently from its rendered
// English: markup, a code span, an identifier or a value (stayEnglish) that spans a plural's or
// select's boundary, so the transform, which sees each case on its own, accents part of it or
// keeps letters the rendered text doesn't account for. ADR 0007 (amendment of i18n-pseudo)
// forbids it in English messages; the catalog check rejects a message for which this isn't
// empty. Every variant (Variants, English) is compared.
func MarkupAcrossCases(m *msgfmt.Message) []string {
	en := msgfmt.NewLocale(language.English).WrapArgs(wrapArg)
	accented := accentMessage(m)
	sets, _ := Variants(m, language.English)
	var out []string
	for _, args := range sets {
		for _, word := range keptApart(maskArgs(en.Format(m, args)), maskArgs(en.Format(accented, args))) {
			if !slices.Contains(out, word) {
				out = append(out, word)
			}
		}
	}
	return out
}

// keptApart lists the words of english, rendered, whose letters stayEnglish keeps but pseudo,
// the same rendering of the accented message, doesn't, or the other way round.
func keptApart(english, pseudo string) []string {
	accented := []rune(pseudo)
	keep := newSpans(stayEnglish, english)
	var out []string
	k := 0
	for i, r := range english {
		if k >= len(accented) {
			break
		}
		p := accented[k]
		k++
		if isLetter(r) && keep.in(i) != (p == r) {
			out = append(out, wordAt(english, i))
		}
	}
	return out
}

// wordAt is the run of non-space text around byte i of s.
func wordAt(s string, i int) string {
	start := strings.LastIndexFunc(s[:i], unicode.IsSpace) + 1
	end := strings.IndexFunc(s[i:], unicode.IsSpace)
	if end < 0 {
		return s[start:]
	}
	return s[start : i+end]
}

// maskArgs replaces each argument span (values are free of marks, see wrapArg) with argMark.
func maskArgs(text string) string {
	var b strings.Builder
	depth := 0
	for text != "" {
		r, n := utf8.DecodeRuneInString(text)
		switch {
		case r == ArgStart:
			if depth == 0 {
				b.WriteString(argMark)
			}
			depth++
		case r == ArgEnd && depth > 0:
			depth--
		case depth == 0:
			b.WriteString(text[:n])
		}
		text = text[n:]
	}
	return b.String()
}
