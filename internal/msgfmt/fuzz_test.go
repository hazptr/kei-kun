package msgfmt

import (
	"reflect"
	"testing"

	"golang.org/x/text/language"
)

// FuzzParse checks that Parse never panics and that whatever parses renders and round-trips: the
// canonical pattern (String) parses to the same message, prints back unchanged and renders the
// same text; MapText with the identity gives the same message.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"", "plain", "{x}", "{ x , number }", "don't", "it''s", "'{'", "'{x}'", "'", "''", "'''", "a } b",
		"<t:1:R> <@1>", "'<b>'", "{n, plural, =0 {none} one {# x} other {# xs}}",
		"{k, select, a {{n, plural, other {'#' #}}} other {#}}", "{n, plural, other {'{''}' #}}",
		"{n, plural, offset:1 other {#}}", "{n, number, integer}", "{n, plural, one {x}}",
	} {
		f.Add(s, int64(1), "a")
	}
	locales := []*Locale{
		NewLocale(language.English), NewLocale(language.Polish), NewLocale(language.Arabic),
		NewLocale(language.French),
	}
	f.Fuzz(func(t *testing.T, s string, n int64, str string) {
		m, err := Parse(s)
		if err != nil {
			return
		}
		canon := m.String()
		back, err := Parse(canon)
		if err != nil {
			t.Fatalf("Parse(%q) printed %q, which doesn't parse: %v", s, canon, err)
		}
		if !reflect.DeepEqual(m, back) {
			t.Fatalf("Parse(%q) printed %q, which parses differently", s, canon)
		}
		if again := back.String(); again != canon {
			t.Fatalf("canonical %q printed again as %q", canon, again)
		}
		if same := m.MapText(func(texts []string) []string { return texts }); !reflect.DeepEqual(same, m) {
			t.Fatalf("MapText with identity changed %q to %q", s, same.String())
		}
		names := []string{"x", "n", "k", "a", "v"}
		argSets := [][]Arg{nil, {}, {}, {}}
		for _, name := range names {
			argSets[1] = append(argSets[1], Arg{Name: name, Value: n})
			argSets[2] = append(argSets[2], Arg{Name: name, Value: str})
			argSets[3] = append(argSets[3], Arg{Name: name, Value: float64(n) / 7})
		}
		for _, l := range locales {
			for _, args := range argSets {
				if got, want := l.Format(back, args), l.Format(m, args); got != want {
					t.Fatalf("%s: %q renders %q, its canonical %q renders %q", l.Tag(), s, want, canon, got)
				}
			}
		}
	})
}
