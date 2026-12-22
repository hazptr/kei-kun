package extannounce

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

const testPost = 7

// controls are a list's components: the language menu, nil for none, and the page buttons.
type controls struct {
	menu    *discord.StringSelectMenuComponent
	buttons []discord.ButtonComponent
}

// controlsOf reads a list's components, checking Discord's limits on them and that no custom ID
// repeats.
func controlsOf(tb testing.TB, comps []discord.LayoutComponent) controls {
	tb.Helper()
	var c controls
	seen := map[string]bool{}
	id := func(s string) {
		if len(s) > 100 || seen[s] {
			tb.Errorf("custom ID %q: %d characters, repeated %v", s, len(s), seen[s])
		}
		seen[s] = true
	}
	for _, l := range comps {
		row, ok := l.(discord.ActionRowComponent)
		if !ok || len(row.Components) == 0 || len(row.Components) > 5 {
			tb.Fatalf("row %+v", l)
		}
		for _, comp := range row.Components {
			switch v := comp.(type) {
			case discord.StringSelectMenuComponent:
				id(v.CustomID)
				if len(v.Options) < 2 || len(v.Options) > 25 {
					tb.Errorf("%d options", len(v.Options))
				}
				c.menu = &v
			case discord.ButtonComponent:
				id(v.CustomID)
				c.buttons = append(c.buttons, v)
			default:
				tb.Fatalf("component %+v", comp)
			}
		}
	}
	return c
}

// options are the menu's labels, the chosen one marked.
func (c *controls) options() []string {
	if c.menu == nil {
		return nil
	}
	out := make([]string, len(c.menu.Options))
	for i, o := range c.menu.Options {
		out[i] = o.Label
		if o.Default {
			out[i] = ">" + o.Label
		}
	}
	return out
}

func english(f extindex.Filter) *renderer {
	return &renderer{text: core.Msg.English, repo: testRepo(), filter: f}
}

// listOf renders one page, failing when there is none, and checks the embed's limits.
func listOf(tb testing.TB, r *renderer, p *publish, lang string, page int) (listPage, controls) {
	tb.Helper()
	l, ok := r.list(p, listAsk{post: testPost, lang: lang, page: page})
	if !ok {
		tb.Fatal("no list")
	}
	if n := discordfmt.Units(l.embed.Description); n == 0 || n > maxDescription {
		tb.Errorf("page %d of %s: description of %d units", page, lang, n)
	}
	return l, controlsOf(tb, l.components)
}

// allPages walks a list's Next buttons from page 1, giving each page's lines.
func allPages(tb testing.TB, r *renderer, p *publish, lang string) [][]string {
	tb.Helper()
	var out [][]string
	for page := 1; ; page++ {
		l, c := listOf(tb, r, p, lang, page)
		out = append(out, strings.Split(l.embed.Description, "\n"))
		if len(c.buttons) == 0 || c.buttons[2].Disabled {
			return out
		}
	}
}

func isHeading(l string) bool {
	return slices.Contains([]string{"**New**", "**Renamed**", "**Removed**", "**Updated**"}, l)
}

// mixed is a publish with every section, in langs taken in turn.
func mixed(n int, langs ...string) *publish {
	cs := updates(n, langs...)
	for i := range n / 3 {
		p := ext(fmt.Sprintf("Fresh %04d", i), "1.0", 1)
		p.Langs = []string{langs[i%len(langs)]}
		gone, q := p, p
		gone.Name, q.Name = fmt.Sprintf("Gone %04d", i), fmt.Sprintf("Now %04d", i)
		gone.Pkg += ".gone"
		q.Pkg += ".now"
		cs = append(cs, added(p), removed(gone), renamed(p, q))
	}
	return newPublish(cs, nil, 0)
}

// Every change is on exactly one page, in the post's order, for all languages and for each;
// each page has at most 15 lines, starts with a heading and has one where a section starts.
func TestListPages(t *testing.T) {
	t.Parallel()
	for _, langs := range [][]string{{"en"}, {"en", "es", "pt-br", "en"}} {
		pub := mixed(100, langs...)
		r := english(extindex.Filter{})
		want := map[string][]string{}
		for i := range pub.changes {
			c := &pub.changes[i]
			l := r.line(c, lineLinked)
			want[langAll] = append(want[langAll], l)
			want[langOf(c)] = append(want[langOf(c)], l)
		}
		for lang, lines := range want {
			var got []string
			for i, page := range allPages(t, r, pub, lang) {
				if !isHeading(page[0]) {
					t.Errorf("%s, page %d starts with %q", lang, i+1, page[0])
				}
				changes := slices.DeleteFunc(slices.Clone(page), isHeading)
				if len(changes) > listPageLines || len(changes) == 0 {
					t.Errorf("%s, page %d has %d changes", lang, i+1, len(changes))
				}
				got = append(got, changes...)
			}
			if !slices.Equal(got, lines) {
				t.Errorf("%s: %d lines listed, want %d in the post's order", lang, len(got), len(lines))
			}
		}
	}
}

// A page over a section's start: the first section's heading again, then the next one's.
func TestListHeadings(t *testing.T) {
	t.Parallel()
	r := english(extindex.Filter{})
	r.repo.Link = extindex.LinkNone
	cs := updates(20, "en")
	for i := range 17 {
		cs = append(cs, removed(ext(fmt.Sprintf("Gone %02d", i), "1.0", 1)))
	}
	l, c := listOf(t, r, newPublish(cs, nil, 0), langAll, 2)
	lines := strings.Split(l.embed.Description, "\n")
	if len(lines) != 17 || lines[0] != "**Removed**" || lines[1] != "**Gone 15** · en · 1.0" || lines[3] != "**Updated**" ||
		lines[4] != "**Sample Extension 0000** · en · 1.4.10 → 1.4.11" {
		t.Errorf("page 2 = %q", lines)
	}
	if l.embed.Author.Name != "Repo" || l.embed.Footer == nil || l.embed.Footer.Text != "Page 2 of 3" || c.menu != nil {
		t.Errorf("author %+v, footer %+v, menu %+v", l.embed.Author, l.embed.Footer, c.menu)
	}
}

// First, Previous, Next and Last lead where they say, disabled at the ends, with custom IDs that
// differ even where two lead to the same page (controlsOf); one page has none.
func TestListButtons(t *testing.T) {
	t.Parallel()
	pub := newPublish(updates(61, "en"), nil, 0) // 5 pages
	for _, tt := range []struct {
		ask, page int
		to        [4]int
	}{
		{1, 1, [4]int{1, 1, 2, 5}},
		{2, 2, [4]int{1, 1, 3, 5}},
		{3, 3, [4]int{1, 2, 4, 5}},
		{4, 4, [4]int{1, 3, 5, 5}},
		{5, 5, [4]int{1, 4, 5, 5}},
		{0, 1, [4]int{1, 1, 2, 5}},
		{-9, 1, [4]int{1, 1, 2, 5}},
		{math.MaxInt, 5, [4]int{1, 4, 5, 5}},
	} {
		l, c := listOf(t, english(extindex.Filter{}), pub, langAll, tt.ask)
		if want := fmt.Sprintf("Page %d of 5", tt.page); l.embed.Footer.Text != want {
			t.Errorf("page %d: footer %q, want %q", tt.ask, l.embed.Footer.Text, want)
		}
		if len(c.buttons) != 4 {
			t.Fatalf("page %d: %d buttons", tt.ask, len(c.buttons))
		}
		for i, nav := range []string{"first", "prev", "next", "last"} {
			b := c.buttons[i]
			want := fmt.Sprintf("/extannounce/page/7/_/%s/%d", nav, tt.to[i])
			off := i < 2 && tt.page == 1 || i > 1 && tt.page == 5
			if b.CustomID != want || b.Disabled != off || b.Label != []string{"First", "Previous", "Next", "Last"}[i] {
				t.Errorf("page %d: button %q %q disabled %v, want %q, %v", tt.ask, b.Label, b.CustomID, b.Disabled, want, off)
			}
		}
	}
	l, c := listOf(t, english(extindex.Filter{}), newPublish(updates(15, "en"), nil, 0), langAll, 1)
	if len(c.buttons) != 0 || l.embed.Footer != nil {
		t.Errorf("one page: buttons %+v, footer %+v", c.buttons, l.embed.Footer)
	}
	if n := len(pageID(math.MaxInt64, strings.Repeat("x", 20), navFirst, math.MaxInt)); n > 100 {
		t.Errorf("the longest custom ID is %d characters", n)
	}
}

// manyLangs is a publish of n languages, the i-th with n-i updates.
func manyLangs(n int) *publish {
	var cs []extindex.Change
	for i := range n {
		more := updates(n-i, fmt.Sprintf("l%02d", i))
		for j := range more {
			more[j].New.Pkg = fmt.Sprintf("%s.l%02d", more[j].New.Pkg, i)
		}
		cs = append(cs, more...)
	}
	return newPublish(cs, nil, 0)
}

// The menu holds every language while its 25 options do; past that the last is Other, which
// lists the rest. Together the options list every change once.
func TestListLanguageMenu(t *testing.T) {
	t.Parallel()
	r := english(extindex.Filter{})
	for _, tt := range []struct {
		langs, options int
		last           string
	}{
		{1, 0, ""},
		{2, 3, "l01 (1)"},
		{24, 25, "l23 (1)"},
		{25, 25, "Other (3)"}, // l23 with 2 and l24 with 1
		{26, 25, "Other (6)"},
	} {
		pub := manyLangs(tt.langs)
		_, c := listOf(t, r, pub, langAll, 1)
		opts := c.options()
		if len(opts) != tt.options {
			t.Fatalf("%d languages: options %q", tt.langs, opts)
		}
		if tt.options == 0 {
			continue
		}
		if opts[0] != ">All languages" || opts[len(opts)-1] != tt.last || c.menu.CustomID != "/extannounce/lang/7" {
			t.Errorf("%d languages: %q, custom ID %s", tt.langs, opts, c.menu.CustomID)
		}
		listed := 0
		for i, o := range c.menu.Options[1:] {
			n := 0
			for _, page := range allPages(t, r, pub, o.Value) {
				n += len(page) - 1
			}
			listed += n
			if want := fmt.Sprintf(" (%d)", n); !strings.HasSuffix(o.Label, want) {
				t.Errorf("%d languages: %q lists %d", tt.langs, o.Label, n)
			}
			if _, c := listOf(t, r, pub, o.Value, 1); c.options()[i+1] != ">"+o.Label {
				t.Errorf("%d languages: %q isn't shown as chosen", tt.langs, o.Label)
			}
		}
		if listed != len(pub.changes) {
			t.Errorf("%d languages: the options list %d of %d", tt.langs, listed, len(pub.changes))
		}
	}
}

// A language no change has (any more), Other while there is none and anything else read as every
// language.
func TestListStaleLanguage(t *testing.T) {
	t.Parallel()
	pub := mixed(30, "en", "es")
	for _, lang := range []string{"", "fr", "EN", langOther, langAll, "__", "en/es"} {
		_, c := listOf(t, english(extindex.Filter{}), pub, lang, 1)
		if c.options()[0] != ">All languages" || !strings.HasPrefix(c.buttons[2].CustomID, "/extannounce/page/7/_/next/") {
			t.Errorf("language %q: %q, Next %q", lang, c.options(), c.buttons[2].CustomID)
		}
	}
}

// The post's breakdown counts the updates; the menu counts every change. Under the same filter,
// the menu's updated part is the breakdown.
func TestListCountsMatchPost(t *testing.T) {
	t.Parallel()
	pub := mixed(200, "en", "es", "all", "en", "pt-br")
	for _, f := range []extindex.Filter{{}, {Languages: []string{"es"}}, {Languages: []string{"en", "pt-br"}, Content: extindex.ContentSafeOnly}} {
		p, _ := postRenderer(testRepo(), f).render(pub)
		breakdown := p.embeds[len(p.embeds)-1].Description
		r := english(f)
		_, c := listOf(t, r, pub, langAll, 1)
		parts := make([]string, 0, len(c.menu.Options))
		for _, o := range c.menu.Options[1:] {
			up := 0
			section := ""
			for _, page := range allPages(t, r, pub, o.Value) {
				for _, l := range page {
					if isHeading(l) {
						section = l
					} else if section == "**Updated**" {
						up++
					}
				}
			}
			parts = append(parts, fmt.Sprintf("%s %d", o.Value, up))
		}
		if got := strings.Join(parts, " · "); got != breakdown {
			t.Errorf("filter %+v: the menu's updates are %q, the post's %q", f, got, breakdown)
		}
	}
}

// The longest lines (every field at the index's limits, escapes doubling them) fit their room,
// and 15 of them with four headings and the omitted line fit one description, in the
// pseudo-locale too.
func TestListWorstCase(t *testing.T) {
	t.Parallel()
	for _, chars := range []string{`*_~|>[]\` + "`", "😀𝟙"} {
		var cs []extindex.Change
		for i := range 4 {
			for _, c := range worstOf(i, chars) {
				c.Old.Code, c.New.Code = math.MinInt64+int64(i), math.MinInt64
				cs = append(cs, c)
			}
		}
		pub := newPublish(cs[:15], map[extindex.ChangeKind]int{extindex.Updated: 20_000}, 0)
		for name, text := range map[string]func(core.Msg) string{"en": core.Msg.English, "pseudo": i18ntest.Pseudo(t).Text} {
			r := &renderer{text: text, repo: testRepo()}
			for i := range pub.changes {
				if name != "en" {
					break // the pseudo-locale's marks around every message pass a line's room; the page still fits
				}
				if n := discordfmt.Units(r.listLine(&pub.changes[i])); n > listLineUnits {
					t.Errorf("%s: a line of %d units: %q", name, n, r.listLine(&pub.changes[i]))
				}
			}
			l, _ := listOf(t, r, pub, langAll, 1)
			if n := strings.Count(l.embed.Description, "\n") + 1; n != 15+4+1 {
				t.Errorf("%s: %d lines, want 20", name, n)
			}
		}
	}
}

// Over its room a line loses its link first, then has its names cut.
func TestListLine(t *testing.T) {
	t.Parallel()
	r := english(extindex.Filter{})
	p := ext("Alpha", "1.0", 1)
	if got := r.listLine(new(added(p))); !strings.HasSuffix(got, " · [APK]("+p.APK+")") {
		t.Errorf("short line = %q", got)
	}
	p.APK = "https://repo.example.org/" + strings.Repeat("a", 300) + ".apk"
	if got := r.listLine(new(added(p))); got != "**Alpha** · en · 1.0" {
		t.Errorf("long link = %q", got)
	}
	p.Name, p.Version = strings.Repeat("n", 100), strings.Repeat("1", 100)
	q := p
	q.Code = 2
	name, version := strings.Repeat("n", 31)+"…", strings.Repeat("1", 31)+"…"
	if got, want := r.listLine(new(renamed(p, q))), fmt.Sprintf("**%s** → **%s** · en · %s (1) → %s (2)", name, name, version, version); got != want {
		t.Errorf("long names = %q, want %q", got, want)
	}
}

// Omitted changes are the last line of the last page of All languages only; alone, they are the
// list.
func TestListOmitted(t *testing.T) {
	t.Parallel()
	pub := mixed(20, "en", "es")
	pub.omitted = map[extindex.ChangeKind]int{extindex.Updated: 11, extindex.Added: 1}
	r := english(extindex.Filter{})
	const last = "… 12 more lines not shown"
	for lang, want := range map[string]bool{langAll: true, "en": false} {
		pages := allPages(t, r, pub, lang)
		for i, page := range pages {
			if got := slices.Contains(page, last); got != (want && i == len(pages)-1) {
				t.Errorf("%s, page %d of %d: omitted line %v", lang, i+1, len(pages), got)
			}
		}
	}
	only := newPublish(nil, map[extindex.ChangeKind]int{extindex.Updated: 12}, 0)
	if l, c := listOf(t, r, only, langAll, 1); l.embed.Description != last || c.menu != nil || len(c.buttons) != 0 {
		t.Errorf("only omitted = %+v, %+v", l.embed, c)
	}
	if _, ok := english(extindex.Filter{Languages: []string{"fr"}}).list(mixed(3, "en"), listAsk{lang: langAll, page: 1}); ok {
		t.Error("a list with every change filtered out")
	}
}

func TestListPseudo(t *testing.T) {
	t.Parallel()
	r := &renderer{text: i18ntest.Pseudo(t).Text, repo: testRepo()}
	pub := manyLangs(30)
	pub.omitted = map[extindex.ChangeKind]int{extindex.Updated: 3}
	for _, page := range []int{1, math.MaxInt} {
		l, c := listOf(t, r, pub, langAll, page)
		texts := append(strings.Split(l.embed.Description, "\n"), l.embed.Footer.Text)
		for _, b := range c.buttons {
			texts = append(texts, b.Label)
		}
		for _, o := range c.menu.Options {
			texts = append(texts, o.Label)
		}
		i18ntest.NoEnglish(t, texts...)
	}
}
