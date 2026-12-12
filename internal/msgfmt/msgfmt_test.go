package msgfmt

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"
)

// id is a named integer, as snowflake.ID is: text, not a number.
type id uint64

func (i id) String() string { return "id" + string(rune('0'+i%10)) }

func a(name string, v any) Arg { return Arg{Name: name, Value: v} }

func TestFormatEnglish(t *testing.T) {
	t.Parallel()
	en := NewLocale(language.English)
	copies := "Duplicate spam: {copies, plural, one {# copy} other {# copies}}"
	action := "Case {n}: {action, select, ban {banned} kick {kicked} other {action}}"
	nested := "{who, select, self {{n, plural, =0 {none of yours} one {# of yours} other {# of yours}}} " +
		"other {{n, plural, one {# of theirs} other {# of theirs}}}}"
	tests := []struct {
		name, pattern string
		args          []Arg
		want          string
	}{
		{"text", "Not staff.", nil, "Not staff."},
		{"empty", "", nil, ""},
		{"placeholder", "{field} must be between {low} and {high}", []Arg{a("field", "dup_window"), a("low", 1), a("high", 60)}, "dup_window must be between 1 and 60"},
		{"argument order", "{b} {a}", []Arg{a("a", "A"), a("b", "B")}, "B A"},
		{"same argument twice", "{x}-{x}", []Arg{a("x", "y")}, "y-y"},
		{"whitespace in argument", "{ field }", []Arg{a("field", "f")}, "f"},
		{"plain int not grouped", "Case {n}", []Arg{a("n", 1042)}, "Case 1042"},
		{"plain float", "{x}", []Arg{a("x", 2.5)}, "2.5"},
		{"named integer is text", "{id}", []Arg{a("id", id(7))}, "id7"},
		{"stringer-less value", "{d}", []Arg{a("d", 90*time.Second)}, "1m30s"},
		{"nil value", "[{x}]", []Arg{a("x", nil)}, "[]"},
		{"number grouped", "{n, number} messages", []Arg{a("n", 1234567)}, "1,234,567 messages"},
		{"number float", "{n, number} MB", []Arg{a("n", 2.4)}, "2.4 MB"},
		{"number rounds to three digits", "{n, number}", []Arg{a("n", 1.23456)}, "1.235"},
		{"number negative", "{n, number}", []Arg{a("n", -1500)}, "-1,500"},
		{"number uint64", "{n, number}", []Arg{a("n", uint64(18446744073709551615))}, "18,446,744,073,709,551,615"},
		{"number of a string", "{n, number}", []Arg{a("n", "many")}, "many"},
		{"plural one", copies, []Arg{a("copies", 1)}, "Duplicate spam: 1 copy"},
		{"plural other", copies, []Arg{a("copies", 3)}, "Duplicate spam: 3 copies"},
		{"plural zero is other in en", copies, []Arg{a("copies", 0)}, "Duplicate spam: 0 copies"},
		{"plural pound grouped", copies, []Arg{a("copies", 12000)}, "Duplicate spam: 12,000 copies"},
		{"plural float 1.0 is one", copies, []Arg{a("copies", 1.0)}, "Duplicate spam: 1 copy"},
		{"plural float 1.5 is other", copies, []Arg{a("copies", 1.5)}, "Duplicate spam: 1.5 copies"},
		{"plural exact before category", "{n, plural, =0 {none} =1 {just one} one {# one} other {# more}}", []Arg{a("n", 1)}, "just one"},
		{"plural exact zero", "{n, plural, =0 {none} other {#}}", []Arg{a("n", 0)}, "none"},
		{"plural exact negative", "{n, plural, =-1 {minus one} other {#}}", []Arg{a("n", int8(-1))}, "minus one"},
		{"plural exact float", "{n, plural, =2 {two} other {#}}", []Arg{a("n", 2.0)}, "two"},
		{"plural uint", "{n, plural, one {# item} other {# items}}", []Arg{a("n", uint8(1))}, "1 item"},
		{"plural pound twice", "{n, plural, other {# and #}}", []Arg{a("n", 2)}, "2 and 2"},
		{"plural with placeholder", "{n, plural, one {# copy in {ch}} other {# copies in {ch}}}", []Arg{a("n", 2), a("ch", "<#5>")}, "2 copies in <#5>"},
		{"plural of a string", "{n, plural, one {one} other {other: #}}", []Arg{a("n", "x")}, "other: x"},
		{"plural of infinity", "{n, plural, one {one} other {#}}", []Arg{a("n", 1.0/zero())}, "∞"},
		{"select", action, []Arg{a("n", "12"), a("action", "ban")}, "Case 12: banned"},
		{"select other", action, []Arg{a("n", "12"), a("action", "timeout")}, "Case 12: action"},
		{"select on an int", "{v, select, 1 {one} other {other}}", []Arg{a("v", 1)}, "one"},
		{"nested plural in select", nested, []Arg{a("who", "self"), a("n", 0)}, "none of yours"},
		{"nested plural in select one", nested, []Arg{a("who", "self"), a("n", 1)}, "1 of yours"},
		{"nested plural in select other", nested, []Arg{a("who", "them"), a("n", 4)}, "4 of theirs"},
		{"pound in select in plural is text", "{n, plural, other {{k, select, other {#}}}}", []Arg{a("n", 5), a("k", "x")}, "#"},
		{"pound outside plural", "#{n}", []Arg{a("n", 1)}, "#1"},
		{"pound of the inner plural", "{a, plural, other {# {b, plural, other {#}}}}", []Arg{a("a", 1), a("b", 2)}, "1 2"},
		// Discord markup is text: no tags.
		{"timestamp markup", "Expires <t:{ts}:R>.", []Arg{a("ts", "1700000000")}, "Expires <t:1700000000:R>."},
		{"literal markup", "<t:123:R> <@1> <#2> <@&3> <https://example.com> <b>x</b>", nil, "<t:123:R> <@1> <#2> <@&3> <https://example.com> <b>x</b>"},
		{"markup argument", "{user} banned", []Arg{a("user", "<@1>")}, "<@1> banned"},
		{"lone angle brackets", "a < b > c <", nil, "a < b > c <"},
		// Apostrophes.
		{"apostrophe in a word", "don't", nil, "don't"},
		{"apostrophe before argument", "'{x}", []Arg{a("x", "y")}, "{x}"},
		{"doubled apostrophe", "it''s {x}", []Arg{a("x", "y")}, "it's y"},
		{"quoted braces", "'{literal}'", nil, "{literal}"},
		{"quoted close brace", "a '}' b", nil, "a } b"},
		{"quoted run with apostrophe", "'{it''s}'", nil, "{it's}"},
		{"unterminated quote runs to the end", "'{abc", nil, "{abc"},
		{"apostrophe at the end", "x'", nil, "x'"},
		{"apostrophe before markup quotes it", "'<t:1:R>'", nil, "<t:1:R>"},
		{"apostrophe before hash outside plural", "'#'", nil, "'#'"},
		{"quoted hash in plural", "{n, plural, other {'#' #}}", []Arg{a("n", 3)}, "# 3"},
		{"quoted brace in case", "{n, plural, other {'{'#'}'}}", []Arg{a("n", 3)}, "{3}"},
		{"top-level close brace", "a } b", nil, "a } b"},
		// Missing and extra arguments.
		{"missing placeholder", "{field} must be set", nil, "{field} must be set"},
		{"missing number", "{n, number} left", nil, "{n} left"},
		{"missing plural", copies, nil, "Duplicate spam: {copies} copies"},
		{"missing select", action, []Arg{a("n", "1")}, "Case 1: action"},
		{"extra argument ignored", "Expired.", []Arg{a("x", 1)}, "Expired."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m, err := Parse(tt.pattern)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tt.pattern, err)
			}
			if got := en.Format(m, tt.args); got != tt.want {
				t.Fatalf("Format(%q) = %q, want %q", tt.pattern, got, tt.want)
			}
		})
	}
}

// zero hides a division by zero from the compiler.
func zero() float64 { return 0 }

func TestPluralCategories(t *testing.T) {
	t.Parallel()
	all := "{n, plural, zero {zero} one {one} two {two} few {few} many {many} other {other}}"
	m, err := Parse(all)
	if err != nil {
		t.Fatal(err)
	}
	// CLDR 32, as golang.org/x/text has it. fr has no "many" there (CLDR 38 adds one).
	tests := []struct {
		tag  string
		want map[any]string
	}{
		{"en", map[any]string{0: "other", 1: "one", 2: "other", 21: "other", 1.5: "other"}},
		{"de", map[any]string{0: "other", 1: "one", 2: "other", 101: "other"}},
		{"fr", map[any]string{0: "one", 1: "one", 1.5: "one", 2: "other", 1000000: "other"}},
		{"pl", map[any]string{0: "many", 1: "one", 2: "few", 4: "few", 5: "many", 12: "many", 22: "few", 25: "many", 1.5: "other"}},
		{"ar", map[any]string{0: "zero", 1: "one", 2: "two", 3: "few", 10: "few", 11: "many", 99: "many", 100: "other", 103: "few"}},
		{"ja", map[any]string{0: "other", 1: "other", 2: "other"}},
		{"ru", map[any]string{1: "one", 21: "one", 3: "few", 5: "many", 11: "many"}},
	}
	for _, tt := range tests {
		t.Run(tt.tag, func(t *testing.T) {
			t.Parallel()
			l := NewLocale(language.MustParse(tt.tag))
			for n, want := range tt.want {
				if got := l.Format(m, []Arg{a("n", n)}); got != want {
					t.Errorf("%s: %v is %q, want %q", tt.tag, n, got, want)
				}
			}
		})
	}
}

func TestPluralFallsBackToOther(t *testing.T) {
	t.Parallel()
	// A Polish message with only one and other: few and many take other.
	m, err := Parse("{n, plural, one {# plik} other {# plików}}")
	if err != nil {
		t.Fatal(err)
	}
	pl := NewLocale(language.Polish)
	for n, want := range map[int]string{1: "1 plik", 2: "2 plików", 5: "5 plików"} {
		if got := pl.Format(m, []Arg{a("n", n)}); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

func TestPluralLargeNumbers(t *testing.T) {
	t.Parallel()
	m, err := Parse("{n, plural, one {one} few {few} many {many} other {other}}")
	if err != nil {
		t.Fatal(err)
	}
	pl := NewLocale(language.Polish)
	tests := []struct {
		n    any
		want string
	}{
		{int64(-9223372036854775808), "many"},  // ...808
		{uint64(18446744073709551603), "few"},  // ...03
		{uint64(18446744073709551612), "many"}, // ...12
		{1e20, "many"},                         // ...00
		{-2, "few"},
	}
	for _, tt := range tests {
		if got := pl.Format(m, []Arg{a("n", tt.n)}); got != tt.want {
			t.Errorf("%v: %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestNumberFormat(t *testing.T) {
	t.Parallel()
	m, err := Parse("{n, number}|{n, plural, other {#}}|{n}")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		tag  string
		n    any
		want string
	}{
		{"en", 1234567, "1,234,567|1,234,567|1234567"},
		{"de", 1234567, "1.234.567|1.234.567|1234567"},
		{"de", 2.5, "2,5|2,5|2.5"},
		{"fr", 1234.5, "1 234,5|1 234,5|1234.5"},
		{"ar", 1234, "١٬٢٣٤|١٬٢٣٤|1234"},
		{"ja", 1234, "1,234|1,234|1234"},
		{"hi", 1234567, "12,34,567|12,34,567|1234567"},
	}
	for _, tt := range tests {
		got := NewLocale(language.MustParse(tt.tag)).Format(m, []Arg{a("n", tt.n)})
		if got != tt.want {
			t.Errorf("%s %v: %q, want %q", tt.tag, tt.n, got, tt.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	t.Parallel()
	// unsupported: valid ICU MessageFormat (FormatJS accepts it) outside the subset.
	tests := []struct {
		pattern     string
		offset      int
		unsupported bool
	}{
		{"{", 1, false},
		{"{}", 1, false},
		{"{ }", 2, false},
		{"{n", 2, false},
		{"{n x}", 3, false},
		{"{1n}", 1, true},
		{"{é}", 1, true},
		{"{n-m}", 2, false},
		{"{n,}", 3, false},
		{"{n, number, integer}", 10, true},
		{"{n, number x}", 11, false},
		{"{n, date}", 4, true},
		{"{n, time}", 4, true},
		{"{n, selectordinal, other {x}}", 4, true},
		{"{n, choice, other {x}}", 4, false},
		{"{n, plural}", 10, false},
		{"{n, plural, one {x}}", 0, false},
		{"{n, select, a {x}}", 0, false},
		{"{n, plural, offset:1 other {#}}", 12, true},
		{"{n, plural, offset other {#}}", 18, false},
		{"{n, plural, other {#} offset {x}}", 22, true}, // a later "offset" is a selector
		{"{n, plural, few {x} lots {y} other {z}}", 20, true},
		{"{n, plural, one {x} one {y} other {z}}", 20, false},
		{"{n, plural, =1 {x} =1 {y} other {z}}", 19, false},
		{"{n, plural, = {x} other {z}}", 13, false},
		{"{n, plural, =- {x} other {z}}", 14, false},
		{"{n, plural, =99999999999999999999 {x} other {z}}", 13, false},
		{"{n, plural, =9007199254740992 {x} other {z}}", 13, false},
		{"{n, plural, =+1 {x} other {z}}", 13, true},
		{"{n, plural, =01 {x} other {z}}", 13, true},
		{"{n, plural, =-0 {x} other {z}}", 13, true},
		{"{n, plural, =00 {x} other {z}}", 13, true},
		{"{n, select, =1 {x} other {z}}", 12, false},
		{"{n, select, a-b {x} other {z}}", 13, false},
		{"{n, select, a.b {x} other {z}}", 13, false},
		{"{n, select, é {x} other {z}}", 12, true},
		{"{n, plural, other x}", 18, false},
		{"{n, plural, other {x}", 21, false},
		{"{n, plural, other {x}} }", -1, false}, // top-level "}" is text
		{"{n, plural, other {'}}", 22, false},
	}
	for _, tt := range tests {
		_, err := Parse(tt.pattern)
		if tt.offset < 0 {
			if err != nil {
				t.Errorf("Parse(%q): %v", tt.pattern, err)
			}
			continue
		}
		var perr *Error
		if !errors.As(err, &perr) {
			t.Errorf("Parse(%q) = %v, want an *Error", tt.pattern, err)
			continue
		}
		if perr.Offset != tt.offset || perr.Unsupported != tt.unsupported {
			t.Errorf("Parse(%q): %v (unsupported %t), want offset %d, unsupported %t",
				tt.pattern, err, perr.Unsupported, tt.offset, tt.unsupported)
		}
	}
}

func TestParseDepth(t *testing.T) {
	t.Parallel()
	nest := func(n int) string {
		s := "x"
		for range n {
			s = "{v, select, other {" + s + "}}"
		}
		return s
	}
	if _, err := Parse(nest(maxDepth)); err != nil {
		t.Fatalf("depth %d: %v", maxDepth, err)
	}
	if _, err := Parse(nest(maxDepth + 1)); err == nil {
		t.Fatalf("depth %d parsed", maxDepth+1)
	}
}

func TestString(t *testing.T) {
	t.Parallel()
	tests := []struct{ pattern, want string }{
		{"plain", "plain"},
		{"{ n ,number }", "{n, number}"},
		{"{\u200en\u2028}", "{n}"},
		{"{n,plural,=0{none}one{# x}other{# xs}}", "{n, plural, =0 {none} one {# x} other {# xs}}"},
		{"{n, plural, =-12 {a} other {b}}", "{n, plural, =-12 {a} other {b}}"},
		{"{\tn\r\n,\n\tplural ,\n\t=0\t{a}\r\n\tone\n{b}\n\tother\r{c}\n}", "{n, plural, =0 {a} one {b} other {c}}"},
		{"{k,select,a{{n,plural,other{#}}}other{-}}", "{k, select, a {{n, plural, other {#}}} other {-}}"},
		{"don't", "don''t"},
		{"it''s", "it''s"},
		{"'{x}' '{'", "'{'x'}' '{'"},
		{"'{}'", "'{}'"},
		{"'{''}'", "'{''}'"},
		{"a } b", "a '}' b"},
		{"'<t:1:R>'", "<t:1:R>"},
		{"<t:1:R>", "<t:1:R>"},
		{"{n, plural, other {'#'}}", "{n, plural, other {'#'}}"},
		{"{n, select, other {#}}", "{n, select, other {#}}"},
	}
	for _, tt := range tests {
		m, err := Parse(tt.pattern)
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.pattern, err)
			continue
		}
		if got := m.String(); got != tt.want {
			t.Errorf("Parse(%q).String() = %q, want %q", tt.pattern, got, tt.want)
		}
	}
}

func TestZeroMessage(t *testing.T) {
	t.Parallel()
	var m Message
	if got := NewLocale(language.English).Format(&m, nil); got != "" || m.String() != "" {
		t.Fatalf("zero Message: %q, %q", got, m.String())
	}
}

// count is a named integer that isn't a Stringer.
type count int

func TestFormatMore(t *testing.T) {
	t.Parallel()
	one := "{n, plural, one {# item} other {# items}}"
	exact := "{n, plural, =-1 {minus one} other {#}}"
	tests := []struct {
		name, tag, pattern string
		n                  any
		want               string
	}{
		{"float32 plain", "en", "{n}", float32(0.1), "0.1"},
		{"float32 plain 2", "en", "{n}", float32(16777216.5), "16777216"},
		{"float32 number", "en", "{n, number}", float32(2.5), "2.5"},
		{"float32 plural", "en", one, float32(1), "1 item"},
		{"rounds up to one", "en", one, 0.9996, "1 item"},
		{"rounds down to one", "en", one, 1.0004, "1 item"},
		{"keeps three digits", "en", one, 1.004, "1.004 items"},
		{"tie to even", "en", one, 1.0625, "1.062 items"},
		{"t operand", "is", "{n, plural, one {one} other {other}}", 2.5, "one"},
		{"t operand integer", "is", "{n, plural, one {one} other {other}}", 2, "other"},
		{"large in fr", "fr", one, 1e20, "100 000 000 000 000 000 000 items"},
		{"large uint in fr", "fr", one, uint64(18446744073709551615), "18 446 744 073 709 551 615 items"},
		{"uint max is not -1", "en", exact, uint64(18446744073709551615), "18,446,744,073,709,551,615"},
		{"int -1", "en", exact, -1, "minus one"},
		{"uint 1 is not -1", "en", exact, uint(1), "1"},
		{"named integer in plural", "en", one, count(1), "1 item"},
		{"named integer pound grouped", "en", one, count(1500), "1,500 items"},
		{"named uint in plural", "pl", "{n, plural, few {few} other {other}}", id(3), "few"},
		{"named integer number", "en", "{n, number}", id(1234), "1,234"},
		{"named integer plain stays text", "en", "{n}", id(1234), "id4"},
		{"named non-Stringer plain", "en", "{n}", count(1234), "1234"},
		{"named float in plural", "en", one, myFloat(1), "1 item"},
		{"named string in plural", "en", one, myString("1"), "1 items"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m, err := Parse(tt.pattern)
			if err != nil {
				t.Fatal(err)
			}
			if got := NewLocale(language.MustParse(tt.tag)).Format(m, []Arg{a("n", tt.n)}); got != tt.want {
				t.Fatalf("%s %q with %v = %q, want %q", tt.tag, tt.pattern, tt.n, got, tt.want)
			}
		})
	}
}

type (
	myFloat  float32
	myString string
)

// TestShownMatchesXText: the plural operands come from the digits x/text displays.
func TestShownMatchesXText(t *testing.T) {
	t.Parallel()
	p := message.NewPrinter(language.English)
	r := rand.New(rand.NewPCG(1, 2))
	for k := range 30000 {
		var x float64
		switch k % 3 {
		case 0:
			x = float64(r.IntN(100000)) / 10000
		case 1:
			x = float64(r.IntN(1<<24)) / (1 << 14) // exact binary ties
		default:
			x = r.Float64() * 1000
		}
		whole, frac := shown(x)
		got := whole
		if frac != "" {
			got += "." + frac
		}
		if want := strings.ReplaceAll(p.Sprint(number.Decimal(x)), ",", ""); got != want {
			t.Fatalf("%v: operands from %s, x/text shows %s", x, got, want)
		}
	}
}

func TestNil(t *testing.T) {
	t.Parallel()
	var m *Message
	if got := NewLocale(language.English).Format(m, nil); got != "" || m.String() != "" || m.Placeholders() != nil {
		t.Fatalf("nil Message: %q, %q, %v", got, m.String(), m.Placeholders())
	}
}

func TestWrapArgs(t *testing.T) {
	t.Parallel()
	m, err := Parse("{a} {n, number} {k, select, x {{c, plural, other {# c}}} other {}} {missing}")
	if err != nil {
		t.Fatal(err)
	}
	en := NewLocale(language.English)
	var values []any
	wrapped := en.WrapArgs(func(v any, s string) string {
		values = append(values, v)
		return "[" + s + "]"
	})
	args := []Arg{a("a", "A"), a("n", 1000), a("k", "x"), a("c", 2)}
	if got, want := wrapped.Format(m, args), "[A] [1,000] [2] c {missing}"; got != want {
		t.Errorf("wrapped: %q, want %q", got, want)
	}
	if want := []any{"A", 1000, 2}; !reflect.DeepEqual(values, want) {
		t.Errorf("values passed: %v, want %v", values, want)
	}
	if got, want := en.Format(m, args), "A 1,000 2 c {missing}"; got != want {
		t.Errorf("the original changed: %q, want %q", got, want)
	}
	if wrapped.Tag() != language.English {
		t.Errorf("Tag() = %v", wrapped.Tag())
	}
}

func TestPlaceholders(t *testing.T) {
	t.Parallel()
	m, err := Parse("{a} {n, number} {k, select, x {{c, plural, =0 {none} one {#} other {# {a}}}} other {}} {a}")
	if err != nil {
		t.Fatal(err)
	}
	want := []Placeholder{
		{Name: "a", Kind: Plain},
		{Name: "n", Kind: Number},
		{Name: "k", Kind: Select, Cases: []string{"x", "other"}},
		{Name: "c", Kind: Plural, Cases: []string{"=0", "one", "other"}},
		{Name: "a", Kind: Plain},
		{Name: "a", Kind: Plain},
	}
	if got := m.Placeholders(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Placeholders() = %+v\nwant %+v", got, want)
	}
	plain, err := Parse("no arguments, # here")
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.Placeholders(); got != nil {
		t.Fatalf("Placeholders() = %+v, want none", got)
	}
}

func TestMapText(t *testing.T) {
	t.Parallel()
	m, err := Parse("A {a}{b} '{'c'}' {n, plural, =0 {none} other {# x {k, select, y {y} other {}}}}!")
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	upper := m.MapText(func(texts []string) []string {
		calls = append(calls, texts)
		out := make([]string, len(texts))
		for i, s := range texts {
			out[i] = strings.ToUpper(s)
		}
		return out
	})
	if got, want := upper.String(), "A {a}{b} '{'C'}' {n, plural, =0 {NONE} other {# X {k, select, y {Y} other {}}}}!"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	wantCalls := [][]string{{"A ", "", " {c} ", "!"}, {"none"}, {"", " x ", ""}, {"y"}, {""}}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("texts passed: %q, want %q", calls, wantCalls)
	}
	if !reflect.DeepEqual(upper.Placeholders(), m.Placeholders()) {
		t.Errorf("placeholders changed: %+v", upper.Placeholders())
	}
	if got := m.String(); got != "A {a}{b} '{'c'}' {n, plural, =0 {none} other {# x {k, select, y {y} other {}}}}!" {
		t.Errorf("the original changed: %q", got)
	}
	short := m.MapText(func([]string) []string { return []string{"<"} })
	if got, want := short.String(), "<{a}{b}{n, plural, =0 {<} other {<#{k, select, y {<} other {<}}}}"; got != want {
		t.Errorf("missing results: %q, want %q", got, want)
	}
	if got := (*Message)(nil).MapText(func(t []string) []string { return t }).String(); got != "" {
		t.Errorf("nil: %q", got)
	}
}

func TestSurround(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ pattern, want string }{
		{"", "[]"},
		{"a", "[a]"},
		{"{x}", "[{x}]"},
		{"a {n, plural, other {#}} b", "[a {n, plural, other {#}} b]"},
		{"'{'", "['{']"},
	} {
		m, err := Parse(tt.pattern)
		if err != nil {
			t.Fatal(err)
		}
		s := m.Surround("[", "]")
		if got := s.String(); got != tt.want {
			t.Errorf("Surround(%q) = %q, want %q", tt.pattern, got, tt.want)
		}
		back, err := Parse(s.String())
		if err != nil || !reflect.DeepEqual(back, s) {
			t.Errorf("Surround(%q) doesn't parse back: %v", tt.pattern, err)
		}
		if m.String() != tt.pattern && tt.pattern != "'{'" {
			t.Errorf("the original changed: %q", m.String())
		}
	}
	if got := (*Message)(nil).Surround("a", "").String(); got != "a" {
		t.Errorf("nil: %q", got)
	}
}

func TestFormatEnglishFunc(t *testing.T) {
	t.Parallel()
	m, err := Parse("{n, plural, one {# item} other {# items}} {n}")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := FormatEnglish(m, []Arg{{Name: "n", Value: 2000}}), "2,000 items 2000"; got != want {
		t.Errorf("FormatEnglish = %q, want %q", got, want)
	}
}
