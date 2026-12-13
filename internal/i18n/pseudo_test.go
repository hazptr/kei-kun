package i18n

import (
	"encoding/json/v2"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/msgfmt"
	"github.com/hazptr/kei-kun/locales"
)

const s0, s1 = string(ArgStart), string(ArgEnd)

func parse(t *testing.T, pattern string) *msgfmt.Message {
	t.Helper()
	m, err := msgfmt.Parse(pattern)
	if err != nil {
		t.Fatalf("Parse(%q): %v", pattern, err)
	}
	return m
}

// unaccent is text with the pseudo-locale's accents, message marks and argument marks removed.
func unaccent(text string) string {
	table := []rune(accentedLower + accentedUpper)
	text = strings.NewReplacer(string(msgOpen), "", string(msgClose), "", s0, "", s1, "").Replace(text)
	var b strings.Builder
	for text != "" {
		r, n := utf8.DecodeRuneInString(text)
		switch i := slices.Index(table, r); {
		case i >= 26:
			b.WriteByte(byte('A' + i - 26))
		case i >= 0:
			b.WriteByte(byte('a' + i))
		default:
			b.WriteString(text[:n]) // as it is, an invalid byte included
		}
		text = text[n:]
	}
	return b.String()
}

func TestPseudoMessage(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, pattern, want string }{
		{"text", "Shadow mode", "⟦Ŝĥåðöŵ ɱöðé⟧"},
		{"empty", "", "⟦⟧"},
		{"placeholder", "Case {n}: not found.", "⟦Çåŝé {n}: ñöţ ƒöûñð.⟧"},
		{"number", "Ping: {ms, number} ms", "⟦Þîñĝ: {ms, number} ɱŝ⟧"},
		{
			"plural keeps keys and #",
			"{count, plural, =0 {No messages} one {# message} other {# messages}} deleted",
			"⟦{count, plural, =0 {Ñö ɱéŝŝåĝéŝ} one {# ɱéŝŝåĝé} other {# ɱéŝŝåĝéŝ}} ðéļéţéð⟧",
		},
		{
			"select keeps keys",
			"{action, select, ban {Banned {user}} other {Removed}}",
			"⟦{action, select, ban {Ɓåññéð {user}} other {Ŕéɱöṽéð}}⟧",
		},
		{"apostrophe", "Can't", "⟦Çåñ''ţ⟧"},
		{"quoted syntax", "Use '{'braces'}' and '<b>'", "⟦Ûŝé '{'ƀŕåçéŝ'}' åñð <ƀ>⟧"},
		{
			"mentions around arguments",
			"Banned <@{user}> in <#{channel}> for <@&{role}>",
			"⟦Ɓåññéð <@{user}> îñ <#{channel}> ƒöŕ <@&{role}>⟧",
		},
		{"literal mentions", "Ping <@123>, <@!4>, <@&5> and <#6>", "⟦Þîñĝ <@123>, <@!4>, <@&5> åñð <#6>⟧"},
		{"mentions of non-IDs are text", "<@me> <#general>", "⟦<@ɱé> <#ĝéñéŕåļ>⟧"},
		{"timestamp", "Ends <t:{at}:R>, <t:1700000000:f>, <t:1:x>", "⟦Éñðŝ <t:{at}:R>, <t:1700000000:f>, <ţ:1:ẋ>⟧"},
		{"emoji and command", "Run </warn add:123> <:ok:9> <a:spin:8>", "⟦Ŕûñ </warn add:123> <:ok:9> <a:spin:8>⟧"},
		{"command outside Discord's charset", "</Warn:1>", "⟦</Ŵåŕñ:1>⟧"},
		{"everyone and here", "Pings @everyone or @here", "⟦Þîñĝŝ @everyone öŕ @here⟧"},
		{
			"links",
			"See https://discord.com/channels/{guild}/{id} and [docs](https://example.org/a_b?x=y)",
			"⟦Ŝéé https://discord.com/channels/{guild}/{id} åñð [ðöçŝ](https://example.org/a_b?x=y)⟧",
		},
		{"URL ends at * and )", "**https://x.org**Bold", "⟦**https://x.org**Ɓöļð⟧"},
		{"code", "Set `shared.locale` or ```antispam on```", "⟦Ŝéţ `shared.locale` öŕ ```antispam on```⟧"},
		{"identifiers and values", "Code not_found, after 1d12h", "⟦Çöðé not_found, åƒţéŕ 1d12h⟧"},
		{"emphasis and prose dots", "_Refused_ __Warning__ e.g. config.json", "⟦_Ŕéƒûŝéð_ __Ŵåŕñîñĝ__ é.ĝ. çöñƒîĝ.ĵŝöñ⟧"},
		{"plain angle brackets", "a <b> c", "⟦å <ƀ> ç⟧"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := parse(t, tt.pattern)
			p := pseudoMessage(m)
			if got := p.String(); got != tt.want {
				t.Errorf("pseudo(%q) = %q, want %q", tt.pattern, got, tt.want)
			}
			if !reflect.DeepEqual(p.Placeholders(), m.Placeholders()) {
				t.Errorf("placeholders %+v, want %+v", p.Placeholders(), m.Placeholders())
			}
		})
	}
}

func TestPseudoPrinter(t *testing.T) {
	t.Parallel()
	fsys := fixture()
	fsys["en/common.json"] = file(`{"quoted": "\"{text}\""}`)
	c, err := Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	p := c.Pseudo()
	if got := p.Tag().String(); got != "en-XA" {
		t.Errorf("Tag() = %s", got)
	}
	inner := p.Render("host.expired", "", nil)
	tests := []struct {
		name, id, pattern string
		args              []msgfmt.Arg
		want              string
	}{
		{"no arguments", "host.expired", "", nil, "⟦Éẋþîŕéð.⟧"},
		{
			"# in a plural, grouped", "antispam.dup_title", "",
			[]msgfmt.Arg{{Name: "copies", Value: 1500}},
			"⟦Ðûþļîçåţé ŝþåɱ: " + s0 + "1,500" + s1 + " çöþîéŝ⟧",
		},
		{
			"# in one", "antispam.dup_title", "",
			[]msgfmt.Arg{{Name: "copies", Value: 1}},
			"⟦Ðûþļîçåţé ŝþåɱ: " + s0 + "1" + s1 + " çöþý⟧",
		},
		{
			"string argument with markup", "antispam.alert.reason", "",
			[]msgfmt.Arg{{Name: "channels", Value: "<#1>, <#2>"}},
			"⟦Þöŝţéð îñ " + s0 + "<#1>, <#2>" + s1 + "⟧",
		},
		{
			"marks inside a value", "antispam.alert.reason", "",
			[]msgfmt.Arg{{Name: "channels", Value: "a" + s1 + "bc" + s0}},
			"⟦Þöŝţéð îñ " + s0 + "a�b�c��" + s1 + "⟧",
		},
		{
			"nested message", "antispam.alert.reason", "",
			[]msgfmt.Arg{{Name: "channels", Value: Rendered(inner)}},
			"⟦Þöŝţéð îñ ⟦Éẋþîŕéð.⟧⟧",
		},
		{
			"not in the catalog: the pattern, arguments wrapped", "status.ping", "Ping: {n, number} ms, {id}",
			[]msgfmt.Arg{{Name: "n", Value: 1200}, {Name: "id", Value: 42}},
			"Ping: " + s0 + "1,200" + s1 + " ms, " + s0 + "42" + s1,
		},
		{"not in the catalog, no pattern: the ID", "antispam.dup_titel", "", nil, "antispam.dup_titel"},
		{"missing argument", "antispam.dup_title", "", nil, "⟦Ðûþļîçåţé ŝþåɱ: {copies} çöþîéŝ⟧"},
		{
			"Quoted through common.quoted, escaped", "host.refused", "",
			[]msgfmt.Arg{{Name: "input", Value: core.Quoted(`a"b`)}},
			"⟦Ŕéƒûŝéð: \uE002⟦\"" + s0 + `a\"b` + s1 + "\"⟧\uE003⟧",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := p.Render(tt.id, tt.pattern, tt.args); got != tt.want {
				t.Errorf("Render(%s) = %q, want %q", tt.id, got, tt.want)
			}
		})
	}
	leftovers := []struct {
		name, out string
		want      []string
	}{
		{"missing ID", p.Render("antispam.dup_titel", "", nil), []string{"antispam.dup_titel"}},
		{"missing short pattern", p.Render("host.no", "No", nil), []string{"No"}},
		{"missing pattern of syntax", p.Render("host.brace", "'{'", nil), []string{"{"}},
		{"missing pattern of numbers", p.Render("x.ratio", "{a} / {b}", []msgfmt.Arg{{Name: "a", Value: 42}, {Name: "b", Value: 7}}), []string{"/"}},
		{
			"Quoted: the quote pattern a nested message, the text an argument",
			p.Render("host.refused", "", []msgfmt.Arg{{Name: "input", Value: core.Quoted(`free "nitro"`)}}),
			nil,
		},
		{
			"Quoted in a message the catalog lacks",
			p.Render("host.gone", "Gone: {input}", []msgfmt.Arg{{Name: "input", Value: core.Quoted("x")}}),
			[]string{"Gone:"},
		},
		{
			"Quoted where common.quoted is missing: its English pattern",
			load(t).Pseudo().Render("host.refused", "", []msgfmt.Arg{{Name: "input", Value: core.Quoted("x")}}),
			[]string{`"`, `"`},
		},
		{
			"nested message that fell back to English",
			p.Render("antispam.alert.reason", "", []msgfmt.Arg{{Name: "channels", Value: Rendered(p.Render("host.gone", "No", nil))}}),
			[]string{"No"},
		},
		{
			"nested message as a plain string is an argument",
			p.Render("antispam.alert.reason", "", []msgfmt.Arg{{Name: "channels", Value: p.Render("host.gone", "No", nil)}}),
			nil,
		},
	}
	for _, tt := range leftovers {
		if got := Leftover(tt.out); !slices.Equal(got, tt.want) {
			t.Errorf("%s: Leftover(%q) = %q, want %q", tt.name, tt.out, got, tt.want)
		}
	}
	if got := load(t).Printer(language.Make("en-XA")).Tag().String(); got != "en" {
		t.Errorf("Printer(en-XA) is %s, want en: the pseudo-locale is never matched", got)
	}
}

// TestPseudoShipped is the catalog check on the shipped English messages: no markup spans a
// case boundary, and every case of every message renders in en-XA without leftovers and reads
// back as its English.
func TestPseudoShipped(t *testing.T) {
	t.Parallel()
	c, err := Load(locales.FS)
	if err != nil {
		t.Fatal(err)
	}
	p, english := c.Pseudo(), c.Printer()
	if got, want := p.Render("common.quoted", "", []msgfmt.Arg{{Name: "text", Value: "spam link"}}),
		"⟦\""+s0+"spam link"+s1+"\"⟧"; got != want {
		t.Errorf("common.quoted = %q, want %q", got, want)
	}
	en := c.byTag["en"]
	if len(en.byID) == 0 {
		t.Fatal("no English messages")
	}
	for id, m := range en.byID {
		if across := MarkupAcrossCases(m); across != nil {
			t.Errorf("%s: markup across a case boundary: %q", id, across)
		}
		sets, complete := Variants(m, language.English)
		if !complete {
			t.Errorf("%s: more than %d variants", id, maxVariants)
		}
		for _, args := range sets {
			out := p.Render(id, "", args)
			if left := Leftover(out); left != nil {
				t.Errorf("%s %v: leftovers in %q: %q", id, args, out, left)
			}
			if got, want := unaccent(out), english.Render(id, "", args); got != want {
				t.Errorf("%s %v: %q reads back as %q, want %q", id, args, out, got, want)
			}
		}
	}
}

func TestVariants(t *testing.T) {
	t.Parallel()
	m := parse(t, "{n, plural, =0 {none} one {one} other {#}} {k, select, a {{c, plural, one {x} other {y}}} other {}} {u} {v, number}")
	sets, complete := Variants(m, language.English)
	if !complete || len(sets) != 3*2*2 {
		t.Fatalf("%d sets, complete %v; want 12", len(sets), complete)
	}
	en := msgfmt.NewLocale(language.English)
	got := make([]string, 0, len(sets))
	for _, args := range sets {
		got = append(got, en.Format(m, args))
	}
	for _, want := range []string{"none x value 2", "one y value 2", "2 x value 2", "none  value 2"} {
		if !slices.Contains(got, want) {
			t.Errorf("no variant renders %q: %q", want, got)
		}
	}
	pl := parse(t, "{n, plural, one {a} few {b} many {c} other {d}}")
	sets, _ = Variants(pl, language.Polish)
	forms := make([]string, 0, len(sets))
	for _, args := range sets {
		forms = append(forms, msgfmt.NewLocale(language.Polish).Format(pl, args))
	}
	if !slices.Equal(forms, []string{"a", "b", "c", "d"}) {
		t.Errorf("Polish: %q, want every case", forms)
	}
	unreachable := parse(t, "{n, plural, =1 {exactly} one {one} two {two} other {o}}")
	sets, _ = Variants(unreachable, language.English)
	if len(sets) != 2 {
		t.Errorf("English with =1: %v, want =1 and other only", sets)
	}
	wide := parse(t, "{a, select, x1 {} x2 {} x3 {} x4 {} x5 {} x6 {} x7 {} other {}}{b, select, x1 {} x2 {} x3 {} x4 {} x5 {} x6 {} x7 {} other {}}"+
		"{c, select, x1 {} x2 {} x3 {} x4 {} x5 {} x6 {} x7 {} other {}}{d, select, x1 {} x2 {} x3 {} other {}}")
	if sets, complete := Variants(wide, language.English); complete || len(sets) != maxVariants {
		t.Errorf("2048 combinations: %d sets, complete %v", len(sets), complete)
	}
}

func TestMarkupAcrossCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		pattern string
		want    []string
	}{
		{"<@{u}> {n, plural, one {# ban} other {# bans}} `code` not_found", nil},
		{"{n, select, a {`one`} other {<t:1:R>}}", nil},
		{"`code {n, plural, other {here}}`", []string{"here`"}},
		{"Run </warn {n, select, a {add} other {list}}:1>", []string{"add:1>", "list:1>"}},
		{"1{n, plural, other {d}}", []string{"1d"}},
		{"{k, select, a {not} other {is}}_found", []string{"not_found", "is_found"}},
	}
	for _, tt := range tests {
		if got := MarkupAcrossCases(parse(t, tt.pattern)); !slices.Equal(got, tt.want) {
			t.Errorf("MarkupAcrossCases(%q) = %q, want %q", tt.pattern, got, tt.want)
		}
	}
}

// TestLeftover runs testdata/leftover.json, the cases the dashboard's check shares.
func TestLeftover(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/leftover.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string   `json:"name"`
		Text string   `json:"text"`
		Want []string `json:"want"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tt := range cases {
		t.Run(tt.Name, func(t *testing.T) {
			t.Parallel()
			got := Leftover(tt.Text)
			if len(tt.Want) == 0 {
				tt.Want = nil
			}
			if !slices.Equal(got, tt.Want) {
				t.Errorf("Leftover(%q) = %q, want %q", tt.Text, got, tt.Want)
			}
		})
	}
}

// FuzzPseudo checks the pseudo-locale transform on any pattern that parses: the result
// round-trips through its canonical pattern, keeps the placeholders and reads back as its
// English; with no markup across a case boundary, no variant of it leaves anything for Leftover,
// whatever the arguments' value.
func FuzzPseudo(f *testing.F) {
	for _, s := range []string{
		"", "Shadow mode", "Case {n}: not found.", "{n, plural, =0 {none} one {# x} other {# xs}} left",
		"{k, select, a {Banned <@{u}>} other {#}}", "Ends <t:{at}:R> https://x.org/{p} `a.b` @here",
		"'{'quoted'}' don't '<b>'", "</cmd sub:{id}> <a:x:{id}>", "`code {n, plural, other {here}}`",
	} {
		f.Add(s, "value words")
	}
	en := msgfmt.NewLocale(language.English)
	wrapped := en.WrapArgs(wrapArg)
	f.Fuzz(func(t *testing.T, s, value string) {
		if strings.ContainsFunc(s, isPseudoRune) {
			return // a pattern with the pseudo-locale's own characters doesn't read back
		}
		m, err := msgfmt.Parse(s)
		if err != nil {
			return
		}
		p := pseudoMessage(m)
		back, err := msgfmt.Parse(p.String())
		if err != nil {
			t.Fatalf("pseudo(%q) printed %q, which doesn't parse: %v", s, p.String(), err)
		}
		if !reflect.DeepEqual(back, p) {
			t.Fatalf("pseudo(%q) printed %q, which parses differently", s, p.String())
		}
		phs := m.Placeholders()
		if !reflect.DeepEqual(p.Placeholders(), phs) {
			t.Fatalf("pseudo(%q) = %q: placeholders changed", s, p.String())
		}
		sets, complete := Variants(m, language.English)
		if !complete || len(sets) > 64 {
			sets = sets[:1]
		}
		for _, args := range sets {
			if got, want := unaccent(en.Format(p, args)), en.Format(m, args); got != want {
				t.Fatalf("pseudo(%q) = %q reads back as %q, want %q", s, p.String(), got, want)
			}
		}
		if MarkupAcrossCases(m) != nil {
			return
		}
		for _, args := range sets {
			for i := range args {
				if _, isString := args[i].Value.(string); isString && !slices.ContainsFunc(phs, func(ph msgfmt.Placeholder) bool {
					return ph.Name == args[i].Name && ph.Kind == msgfmt.Select
				}) {
					args[i].Value = value
				}
			}
			if out := wrapped.Format(p, args); Leftover(out) != nil {
				t.Fatalf("pseudo(%q) = %q renders %q with English %q", s, p.String(), out, Leftover(out))
			}
		}
	})
}

// isPseudoRune reports whether r is one the pseudo-locale writes: an accented letter, a message
// mark or an argument mark.
func isPseudoRune(r rune) bool {
	return strings.ContainsRune(accentedLower+accentedUpper, r) || r == msgOpen || r == msgClose ||
		(r >= ArgStart && r <= NestedEnd)
}

// TestMarkup: the markup a translation keeps, an argument (with or without its name) inside it,
// a link ending at any white space or "*".
func TestMarkup(t *testing.T) {
	t.Parallel()
	arg := string(ArgStart) + "user" + string(ArgEnd)
	text := "<@" + arg + "> <@&1> <#" + argMark + "> <t:1:R> </ban:2> <:ee:3> @here `code` ```block``` " +
		"**https://example.com/a** « https://example.com/b » https://example.com/c ! <b>"
	want := []string{
		"<@" + arg + ">", "<@&1>", "<#" + argMark + ">", "<t:1:R>", "</ban:2>", "<:ee:3>", "@here", "`code`", "```block```",
		"https://example.com/a", "https://example.com/b", "https://example.com/c",
	}
	if got := Markup(text); !slices.Equal(got, want) {
		t.Errorf("Markup = %q, want %q", got, want)
	}
}
