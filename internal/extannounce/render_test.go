package extannounce

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

func testRepo() extindex.Repo {
	return extindex.Repo{Name: "Repo", URL: "https://repo.example.org/index.json", Link: extindex.LinkAPK}
}

// ext builds a listed package with one language and an APK link.
func ext(name, version string, code int64) extindex.Package {
	p := extindex.Package{
		Pkg: "org.example.ext." + strings.ToLower(strings.ReplaceAll(name, " ", "")), Name: name, Code: code,
		Version: version, Langs: []string{"en"}, Content: extindex.ContentSafe,
	}
	p.APK = "https://repo.example.org/apk/" + p.Pkg + ".apk"
	return p
}

func added(p extindex.Package) extindex.Change { return extindex.Change{Kind: extindex.Added, New: p} }

func removed(p extindex.Package) extindex.Change {
	return extindex.Change{Kind: extindex.Removed, Old: p}
}

func updated(old, nw extindex.Package) extindex.Change {
	return extindex.Change{Kind: extindex.Updated, Old: old, New: nw, Downgrade: nw.Code < old.Code}
}

func renamed(old, nw extindex.Package) extindex.Change {
	return extindex.Change{Kind: extindex.Renamed, Old: old, New: nw, Downgrade: nw.Code < old.Code}
}

func readded(old, nw extindex.Package) extindex.Change {
	return extindex.Change{Kind: extindex.Readded, Old: old, New: nw}
}

func runes(s string) int                                                  { return utf8.RuneCountInString(s) }
func with(p extindex.Package, f func(*extindex.Package)) extindex.Package { f(&p); return p }

// render renders changes, failing when nothing is posted.
func render(tb testing.TB, repo extindex.Repo, f extindex.Filter, changes ...extindex.Change) post {
	tb.Helper()
	return renderPublish(tb, repo, f, newPublish(changes, nil, 0))
}

func renderPublish(tb testing.TB, repo extindex.Repo, f extindex.Filter, p *publish) post {
	tb.Helper()
	out, ok := postRenderer(repo, f).render(p)
	if !ok {
		tb.Fatal("render posted nothing")
	}
	checkLimits(tb, out)
	return out
}

// checkLimits fails tb for each of Discord's limits p passes.
func checkLimits(tb testing.TB, p post) {
	tb.Helper()
	if len(p.embeds) == 0 || len(p.embeds) > len(sectionKeys()) {
		tb.Fatalf("%d embeds", len(p.embeds))
	}
	total := 0
	for i := range p.embeds {
		e := &p.embeds[i]
		if (e.Author != nil) != (i == 0) {
			tb.Errorf("embed %d: author %+v", i, e.Author)
		}
		if e.Author != nil {
			if n := runes(e.Author.Name); n > maxAuthor {
				tb.Errorf("embed %d: author %d runes", i, n)
			}
			total += discordfmt.Units(e.Author.Name)
		}
		if n := discordfmt.Units(e.Title); n > maxTitle {
			tb.Errorf("embed %d: title %d units", i, n)
		}
		if n := discordfmt.Units(e.Description); n > maxDescription {
			tb.Errorf("embed %d: description %d units", i, n)
		}
		total += discordfmt.Units(e.Title) + discordfmt.Units(e.Description)
	}
	if total > maxEmbedsTotal {
		tb.Errorf("%d units across embeds", total)
	}
}

// shown is a post's embeds as "title|description", for comparing.
func shown(p post) []string {
	out := make([]string, len(p.embeds))
	for i := range p.embeds {
		out[i] = p.embeds[i].Title + "|" + p.embeds[i].Description
	}
	return out
}

// updates are n updates in langs, taken in turn.
func updates(n int, langs ...string) []extindex.Change {
	out := make([]extindex.Change, n)
	for i := range out {
		old := ext(fmt.Sprintf("Sample Extension %04d", i), "1.4.10", 10)
		old.Langs = []string{langs[i%len(langs)]}
		nw := old
		nw.Version, nw.Code = "1.4.11", 11
		out[i] = updated(old, nw)
	}
	return out
}

func TestRenderLine(t *testing.T) {
	t.Parallel()
	a := ext("Alpha", "1.4.1", 41)
	page := testRepo()
	page.Link, page.PageURL = extindex.LinkPage, "https://example.org/ext/{pkg}"
	none := testRepo()
	none.Link = extindex.LinkNone
	cases := []struct {
		name   string
		repo   extindex.Repo
		change extindex.Change
		want   string
	}{
		{"added", testRepo(), added(a), "**Alpha** · en · 1.4.1 · [APK](" + a.APK + ")"},
		{"no name", testRepo(), added(with(a, func(p *extindex.Package) { p.Name, p.Pkg = "", "org.example_x" })), "**org.example\\_x** · en · 1.4.1 · [APK](" + a.APK + ")"},
		{"no language", testRepo(), added(with(a, func(p *extindex.Package) { p.Langs = nil })), "**Alpha** · 1.4.1 · [APK](" + a.APK + ")"},
		{"several languages", testRepo(), added(with(a, func(p *extindex.Package) { p.Langs = []string{"en", "pt-br"} })), "**Alpha** · all · 1.4.1 · [APK](" + a.APK + ")"},
		{"nsfw", testRepo(), added(with(a, func(p *extindex.Package) { p.Content = extindex.ContentNSFW })), "**Alpha** · en · 1.4.1 · 18+ · [APK](" + a.APK + ")"},
		{"mixed", testRepo(), added(with(a, func(p *extindex.Package) { p.Content = extindex.ContentMixed })), "**Alpha** · en · 1.4.1 · [APK](" + a.APK + ")"},
		{"no link", testRepo(), added(with(a, func(p *extindex.Package) { p.APK = "" })), "**Alpha** · en · 1.4.1"},
		{"link none", none, added(a), "**Alpha** · en · 1.4.1"},
		{"page link", page, added(a), "**Alpha** · en · 1.4.1 · [Page](https://example.org/ext/org.example.ext.alpha)"},
		{"escaped", testRepo(), added(with(a, func(p *extindex.Package) { p.Name, p.Version = "*A* [x](y)", "1_0" })), `**\*A\* \[x\](y)** · en · 1\_0 · [APK](` + a.APK + ")"},
		{"version mid-line", testRepo(), added(with(a, func(p *extindex.Package) { p.Version, p.Name = "1.4", "- #x" })), "**- #x** · en · 1.4 · [APK](" + a.APK + ")"},
		{"no version", testRepo(), added(with(a, func(p *extindex.Package) { p.Version = "" })), "**Alpha** · en · 41 · [APK](" + a.APK + ")"},
		{"updated", testRepo(), updated(a, ext("Alpha", "1.4.2", 42)), "**Alpha** · en · 1.4.1 → 1.4.2 · [APK](" + a.APK + ")"},
		{"same version", testRepo(), updated(a, ext("Alpha", "1.4.1", 42)), "**Alpha** · en · 1.4.1 (41) → 1.4.1 (42) · [APK](" + a.APK + ")"},
		{"downgrade", testRepo(), updated(a, ext("Alpha", "1.4.0", 40)), "**Alpha** · en · 1.4.1 → 1.4.0 · downgrade · [APK](" + a.APK + ")"},
		{"readded", testRepo(), readded(a, ext("Alpha", "1.4.2", 42)), "**Alpha** · en · 1.4.1 → 1.4.2 · [APK](" + a.APK + ")"},
		{"readded unchanged", testRepo(), readded(a, a), "**Alpha** · en · 1.4.1 · [APK](" + a.APK + ")"},
		{"renamed unchanged", testRepo(), renamed(a, with(a, func(p *extindex.Package) { p.Name = "Beta" })), "**Alpha** → **Beta** · en · 1.4.1 · [APK](" + a.APK + ")"},
		{"renamed", testRepo(), renamed(a, with(ext("Beta", "1.4.2", 42), func(p *extindex.Package) { p.APK = a.APK })), "**Alpha** → **Beta** · en · 1.4.1 → 1.4.2 · [APK](" + a.APK + ")"},
		{"removed", testRepo(), removed(a), "**Alpha** · en · 1.4.1"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := render(t, tt.repo, extindex.Filter{}, tt.change)
			if p.partial || len(p.embeds) != 1 {
				t.Fatalf("partial %v, %d embeds", p.partial, len(p.embeds))
			}
			if got := p.embeds[0].Description; got != tt.want {
				t.Errorf("line = %q, want %q", got, tt.want)
			}
		})
	}
}

// Few changes: every one a line, in the order New, Renamed, Removed, Updated; a removal and an
// addition no source ID pairs stay a line each.
func TestRenderLines(t *testing.T) {
	t.Parallel()
	p := render(t, extindex.Repo{URL: "https://repo.example.org/x/index.json", Link: extindex.LinkNone}, extindex.Filter{},
		updated(ext("Up", "1.0", 10), ext("Up", "1.1", 11)),
		removed(ext("Sigma", "1.0", 10)),
		added(ext("b", "1.0", 10)),
		added(ext("Ábc", "1.0", 10)),
		added(ext("Sigma (Unofficial)", "1.0", 10)),
		renamed(ext("Old", "1.0", 10), ext("Newer", "1.1", 11)),
		readded(ext("c", "0.9", 9), ext("c", "1.0", 10)),
	)
	want := []string{
		"4 new extensions|**Ábc** · en · 1.0\n**b** · en · 1.0\n**c** · en · 0.9 → 1.0\n**Sigma (Unofficial)** · en · 1.0",
		"1 extension renamed|**Old** → **Newer** · en · 1.0 → 1.1",
		"1 extension removed|**Sigma** · en · 1.0",
		"1 extension updated|**Up** · en · 1.0 → 1.1",
	}
	if got := shown(p); !slices.Equal(got, want) || p.partial || p.embeds[0].Author.Name != "repo.example.org/x/index.json" {
		t.Errorf("post = %q, partial %v, author %+v\nwant %q", got, p.partial, p.embeds[0].Author, want)
	}
}

func TestPublishOrder(t *testing.T) {
	t.Parallel()
	b, a := ext("Same", "1.0", 1), ext("Same", "1.0", 1)
	b.Pkg, a.Pkg = "org.b", "org.a"
	if got := newPublish([]extindex.Change{added(b), added(a)}, nil, 0).changes; got[0].New.Pkg != "org.a" {
		t.Errorf("first = %s, want org.a", got[0].New.Pkg)
	}
	got := newPublish([]extindex.Change{renamed(ext("B", "1", 1), ext("A", "1", 1)), renamed(ext("A", "1", 1), ext("Z", "1", 1))}, nil, 0).changes
	if got[0].Old.Name != "A" {
		t.Errorf("first = %s → %s, want A → Z (by old name)", got[0].Old.Name, got[0].New.Name)
	}
}

func TestRenderUnknownKind(t *testing.T) {
	t.Parallel()
	if _, ok := postRenderer(testRepo(), extindex.Filter{}).render(newPublish([]extindex.Change{{Kind: "moved", New: ext("A", "1", 1)}}, nil, 0)); ok {
		t.Error("render posted a change of an unknown kind")
	}
}

// Updates are lines up to 25, then the names alone while every one fits, then counts by
// language; the last two are partial.
func TestRenderUpdatedForms(t *testing.T) {
	t.Parallel()
	langs := []string{"en", "es", "en", "all", "en", "fr"}
	cases := []struct {
		n    int
		want string // the description's start, or all of it when it ends the row
		part bool
	}{
		{5, "**Sample Extension 0000** · en · 1.4.10 → 1.4.11 · [APK](", false},
		{25, "**Sample Extension 0000** · en · 1.4.10 → 1.4.11 · [APK](", false},
		{26, "Sample Extension 0000, Sample Extension 0001, ", true},
		{43, "Sample Extension 0000, Sample Extension 0001, ", true}, // 43 × 23 − 2 = 987 units
		{44, "en 22 · es 8 · all 7 · fr 7", true},                    // 1,010
		{256, "en 128 · all 43 · es 43 · fr 42", true},
		{1700, "en 850 · es 284 · all 283 · fr 283", true},
	}
	for _, tt := range cases {
		t.Run(strconv.Itoa(tt.n), func(t *testing.T) {
			t.Parallel()
			cs := updates(tt.n, langs...)
			cs = append(cs, added(ext("Newcomer", "1.0", 1)), removed(ext("Leaver", "1.0", 1)))
			p := render(t, testRepo(), extindex.Filter{}, cs...)
			up := p.embeds[2]
			if !strings.HasPrefix(up.Description, tt.want) || tt.n > 43 && up.Description != tt.want || p.partial != tt.part {
				t.Errorf("updated = %q, partial %v, want %q, %v", up.Description, p.partial, tt.want, tt.part)
			}
			if want := msgSection(secUpdated, tt.n).English(); up.Title != want {
				t.Errorf("title = %q, want %q", up.Title, want)
			}
			if tt.n <= 25 && strings.Count(up.Description, "\n") != tt.n-1 || tt.n == 43 && strings.Count(up.Description, ", ") != 42 {
				t.Errorf("not every update shown: %q", up.Description)
			}
			// The rest is in full whatever the updates.
			if !strings.HasPrefix(p.embeds[0].Description, "**Newcomer** · en · 1.0 · [APK](") || p.embeds[1].Description != "**Leaver** · en · 1.0" {
				t.Errorf("new and removed = %q, %q", p.embeds[0].Description, p.embeds[1].Description)
			}
		})
	}
}

// The number of updates that collapse is of those the filters pass.
func TestRenderUpdatedFormsFiltered(t *testing.T) {
	t.Parallel()
	p := render(t, testRepo(), extindex.Filter{Languages: []string{"es"}}, updates(50, "en", "es")...)
	if p.partial || p.embeds[0].Title != "25 extensions updated" {
		t.Errorf("post = %q, partial %v; want 25 lines", p.embeds[0].Title, p.partial)
	}
}

func TestRenderLanguages(t *testing.T) {
	t.Parallel()
	langs := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("l%02d", i)
		}
		return out
	}
	first15 := func(count int) string {
		parts := make([]string, 15)
		for i, l := range langs(15) {
			parts[i] = fmt.Sprintf("%s %d", l, count)
		}
		return strings.Join(parts, " · ")
	}
	several := updates(60, "en")
	for i := range several[:20] {
		several[i].New.Langs = []string{"en", "fr"} // shown as all
	}
	for i := 20; i < 25; i++ {
		several[i].New.Langs = nil // no language counts as all
	}
	for _, tt := range []struct {
		name string
		cs   []extindex.Change
		want string
	}{
		{"15", updates(150, langs(15)...), first15(10)},
		{"16", updates(160, langs(16)...), first15(10) + " · 1 more language"},
		{"17", updates(1700, langs(17)...), first15(100) + " · 2 more languages"},
		{"several and none", several, "en 35 · all 25"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := render(t, testRepo(), extindex.Filter{}, tt.cs...).embeds[0].Description; got != tt.want {
				t.Errorf("languages = %q\nwant %q", got, tt.want)
			}
		})
	}
}

// All or nearly all of the repository updated: judged on the publish and the packages it could
// have updated, filters aside; the title's count is the filtered one.
func TestRenderWholeRepository(t *testing.T) {
	t.Parallel()
	const n = 270
	more := []extindex.Change{
		added(ext("Newcomer", "1.0", 1)), readded(ext("Back", "1.0", 1), ext("Back", "1.1", 2)),
		renamed(ext("Old", "1.0", 1), ext("Newer", "1.1", 2)), removed(ext("Leaver", "1.0", 1)),
	}
	count, langs := "270 extensions updated", "en 135 · es 135"
	for _, tt := range []struct {
		name    string
		listed  int
		filter  extindex.Filter
		omitted map[extindex.ChangeKind]int
		title   string
		desc    string
	}{
		{"unknown", 0, extindex.Filter{}, nil, count, langs},
		{"all", n + 3, extindex.Filter{}, nil, "All 270 extensions updated", ""},
		{"90 %", n + 30 + 3, extindex.Filter{}, nil, "Nearly all extensions updated: 270", ""},
		{"under 90 %", n + 31 + 3, extindex.Filter{}, nil, count, langs},
		{"all, filtered", n + 3, extindex.Filter{Languages: []string{"es"}}, nil, "All 135 extensions updated", ""},
		{"under 90 %, filtered", n + 31 + 3, extindex.Filter{Languages: []string{"es"}}, nil, "135 extensions updated", "es 135"},
		{"omitted count", n + 1000 + 3, extindex.Filter{}, map[extindex.ChangeKind]int{extindex.Updated: 1000}, "All 1,270 extensions updated", ""},
		{"omitted additions", n + 5 + 3, extindex.Filter{}, map[extindex.ChangeKind]int{extindex.Added: 5}, "All 270 extensions updated", ""},
		{"wrong count", 2, extindex.Filter{}, nil, count, langs},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := renderPublish(t, testRepo(), tt.filter, newPublish(append(updates(n, "en", "es"), more...), tt.omitted, tt.listed))
			up := p.embeds[len(p.embeds)-1]
			if up.Title != tt.title || up.Description != tt.desc || !p.partial {
				t.Errorf("updated = %q, %q, partial %v; want %q, %q", up.Title, up.Description, p.partial, tt.title, tt.desc)
			}
		})
	}
	// Few enough to name: the names stay. Few enough for lines: no such title.
	p := renderPublish(t, testRepo(), extindex.Filter{}, newPublish(updates(30, "en"), nil, 30))
	if p.embeds[0].Title != "All 30 extensions updated" || !strings.HasPrefix(p.embeds[0].Description, "Sample Extension 0000, ") {
		t.Errorf("30 of 30 = %q", shown(p))
	}
	if p := renderPublish(t, testRepo(), extindex.Filter{}, newPublish(updates(3, "en"), nil, 3)); p.embeds[0].Title != "3 extensions updated" {
		t.Errorf("3 of 3 = %q", p.embeds[0].Title)
	}
}

// 69 new with 32 removed, the most measured: both keep lines, what one leaves of the room goes
// to the other, and the cut one says how many are left.
func TestRenderSharedRoom(t *testing.T) {
	t.Parallel()
	cs := make([]extindex.Change, 0, 69+32)
	for i := range 69 {
		p := ext(fmt.Sprintf("Sample Extension %02d", i), "1.4.0", 1)
		p.APK = "https://repo.example.org/releases/download/0123456/" + p.Pkg + "-v1.4.0-release.apk"
		cs = append(cs, added(p))
	}
	for i := range 32 {
		cs = append(cs, removed(ext(fmt.Sprintf("Gone Extension %02d", i), "1.4.0", 1)))
	}
	p := render(t, testRepo(), extindex.Filter{}, append(cs, updates(1000, "en")...)...)
	gone, nw := strings.Split(p.embeds[1].Description, "\n"), strings.Split(p.embeds[0].Description, "\n")
	if len(gone) != 32 || !p.partial {
		t.Errorf("%d removed lines, want all 32", len(gone))
	}
	if want := fmt.Sprintf("and %d more", 69-(len(nw)-1)); nw[len(nw)-1] != want || len(nw) < 20 {
		t.Errorf("%d new lines, the last %q, want %q", len(nw), nw[len(nw)-1], want)
	}
	if n := discordfmt.Units(p.embeds[0].Description); n < maxDescription-200 {
		t.Errorf("the cut section takes %d units of %d", n, maxDescription)
	}
}

// A page URL that repeats {pkg} makes lines of any length: over the section's room a line loses
// its link, and all four sections overflowing stay within the limits.
func TestRenderLongPageURL(t *testing.T) {
	t.Parallel()
	repo := testRepo()
	repo.Link, repo.PageURL = extindex.LinkPage, ("https://example.org/" + strings.Repeat("{pkg}", 100))[:500]
	long := func(i int) extindex.Package {
		p := ext(fmt.Sprintf("Sample %04d", i), "1.0", 1)
		p.Pkg = fmt.Sprintf("org.example.%s%04d", strings.Repeat("x", 180), i)
		return p
	}
	if n := len(extindex.PackageLink(repo, new(long(0)))); n < 10_000 {
		t.Fatalf("a link of %d bytes", n)
	}
	cs := make([]extindex.Change, 0, 200*3+25)
	for i := range 200 {
		cs = append(cs, added(long(i)), renamed(long(i), long(i+1000)), removed(long(i)))
	}
	for i := range 25 {
		cs = append(cs, updated(long(i), with(long(i), func(p *extindex.Package) { p.Code, p.Version = 2, "1.1" })))
	}
	p := render(t, repo, extindex.Filter{}, cs...)
	if len(p.embeds) != 4 || !p.partial {
		t.Fatalf("%d embeds, partial %v", len(p.embeds), p.partial)
	}
	for i, more := range []bool{true, true, true, false} {
		d := p.embeds[i].Description
		if !strings.HasPrefix(d, "**Sample 0000**") || strings.Contains(d, "[Page]") || strings.Contains(d, "\nand ") != more {
			t.Errorf("section %d = %q", i, d)
		}
	}
	// One line alone: complete without its link.
	if got := shown(render(t, repo, extindex.Filter{}, added(long(0)))); !slices.Equal(got, []string{"1 new extension|**Sample 0000** · en · 1.0"}) {
		t.Errorf("one line = %q", got)
	}
}

// fill with rooms around the lines' length: a line over the room by itself loses its link, one
// that doesn't fit even so leaves the section its "and N more" line, and a section all of whose
// lines fit once the smaller room took a link has no "and 0 more".
func TestFill(t *testing.T) {
	t.Parallel()
	x := func(n int) string { return strings.Repeat("x", n) }
	line := func(linked, bare int) blockLine { return blockLine{linked: x(linked), bare: x(bare)} }
	for _, tt := range []struct {
		name    string
		lines   []blockLine
		omitted int
		room    int
		want    string
		cut     bool
	}{
		{"fits exactly", []blockLine{line(40, 5), line(59, 5)}, 0, 100, x(40) + "\n" + x(59), false},
		{"one over", []blockLine{line(40, 5), line(60, 5)}, 0, 100, x(40) + "\nand 1 more", true},
		{"alone over the room", []blockLine{line(101, 60)}, 0, 100, x(60), false},
		{"too long without its link", []blockLine{line(101, 101), line(5, 5)}, 0, 100, "and 2 more", true},
		{"the last link lost", []blockLine{line(95, 50), line(30, 20)}, 0, 100, x(50) + "\n" + x(30), false},
		{"omitted", []blockLine{line(40, 5)}, 3, 100, x(40) + "\nand 3 more", true},
		{"only omitted", nil, 3, 100, "and 3 more", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := &block{
				sec:   &section{key: secNew, changes: make([]*extindex.Change, len(tt.lines)), omitted: tt.omitted},
				embed: &discord.Embed{}, lines: tt.lines,
			}
			cut := postRenderer(testRepo(), extindex.Filter{}).fill(b, tt.room)
			if got := b.embed.Description; got != tt.want || cut != tt.cut || discordfmt.Units(got) > tt.room {
				t.Errorf("fill = %q, %v; want %q, %v", got, cut, tt.want, tt.cut)
			}
		})
	}
}

func TestRenderFilter(t *testing.T) {
	t.Parallel()
	safe := ext("Safe", "1.0", 1)
	mixed := with(ext("Mixed", "1.0", 1), func(p *extindex.Package) { p.Content = extindex.ContentMixed })
	nsfw := with(ext("Nsfw", "1.0", 1), func(p *extindex.Package) { p.Content = extindex.ContentNSFW })
	pt := with(ext("Pt", "1.0", 1), func(p *extindex.Package) { p.Langs = []string{"pt-br"} })
	multi := with(ext("Multi", "1.0", 1), func(p *extindex.Package) { p.Langs = []string{"all"} })
	bare := with(ext("Bare", "1.0", 1), func(p *extindex.Package) { p.Langs = nil })
	gone := with(ext("Gone", "1.0", 1), func(p *extindex.Package) { p.Langs = []string{"pt-br"} })
	changes := []extindex.Change{added(safe), added(mixed), added(nsfw), added(pt), added(multi), added(bare), removed(gone)}
	cases := []struct {
		name   string
		filter extindex.Filter
		want   string
	}{
		{"all", extindex.Filter{}, "7: Bare Mixed Multi Nsfw Pt Safe Gone"},
		{"hide nsfw", extindex.Filter{Content: extindex.ContentHideNSFW}, "6: Bare Mixed Multi Pt Safe Gone"},
		{"unknown content", extindex.Filter{Content: "other"}, "5: Bare Multi Pt Safe Gone"},
		{"safe only", extindex.Filter{Content: extindex.ContentSafeOnly}, "5: Bare Multi Pt Safe Gone"},
		{"languages", extindex.Filter{Languages: []string{"PT-BR"}}, "4: Bare Multi Pt Gone"},
		{"other language", extindex.Filter{Languages: []string{"ja"}}, "2: Bare Multi"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got []string
			for _, s := range postRenderer(testRepo(), tt.filter).sections(newPublish(changes, nil, 0)) {
				for _, c := range s.changes {
					got = append(got, c.Shown().Name)
				}
			}
			if s := fmt.Sprintf("%d: %s", len(got), strings.Join(got, " ")); s != tt.want {
				t.Errorf("listed %q, want %q", s, tt.want)
			}
		})
	}
	r := postRenderer(testRepo(), extindex.Filter{Content: extindex.ContentSafeOnly})
	hidden := newPublish([]extindex.Change{added(nsfw)}, nil, 0)
	if _, ok := r.render(hidden); ok {
		t.Error("render posted a change the filter drops")
	}
	if _, ok := r.renderMinimal(hidden); ok {
		t.Error("renderMinimal posted a change the filter drops")
	}
	if p := render(t, testRepo(), extindex.Filter{Content: extindex.ContentHideNSFW}, added(mixed), added(nsfw)); p.embeds[0].Title != "1 new extension" {
		t.Errorf("title = %q: counts are of what is listed", p.embeds[0].Title)
	}
}

// The index's bounds on what a package carries (extindex's parse rules).
const (
	maxText = 100 // runes in a name or version
	maxLink = 500 // bytes in an APK link
	maxLang = 20
)

// worst is a change of every kind whose names and versions are maxText runes of characters
// Escape doubles, with a long language and an APK link at the size limit.
func worst(i int) []extindex.Change { return worstOf(i, `*_~|>[]\`+"`") }

// worstOf is worst with names and versions made of chars repeated.
func worstOf(i int, chars string) []extindex.Change {
	text := []rune(strings.Repeat(chars, maxText))[:maxText]
	p := extindex.Package{
		Pkg: fmt.Sprintf("org.example.ext%05d", i), Name: string(text), Code: int64(i + 1), Version: string(text),
		Langs: []string{strings.Repeat("x", maxLang)}, Content: extindex.ContentNSFW,
	}
	p.APK = "https://repo.example.org/" + strings.Repeat("a", maxLink-len("https://repo.example.org/"))
	low := p
	low.Code = -1
	return []extindex.Change{added(p), readded(low, p), updated(p, low), renamed(p, low), removed(p)}
}

func TestRenderWorstCase(t *testing.T) {
	t.Parallel()
	for _, chars := range []string{`*_~|>[]\` + "`", "😀𝟙"} {
		t.Run(chars, func(t *testing.T) {
			t.Parallel()
			worstCase(t, chars)
		})
	}
}

func worstCase(t *testing.T, chars string) {
	t.Helper()
	repo := extindex.Repo{Name: strings.Repeat(chars, maxText/len([]rune(chars))), Link: extindex.LinkAPK}
	omitted := map[extindex.ChangeKind]int{
		extindex.Added: 9000, extindex.Readded: 900, extindex.Updated: 9999, extindex.Renamed: 9999, extindex.Removed: 9999,
	}
	for _, n := range []int{1, 2, 13, 26, 400} {
		changes := make([]extindex.Change, 0, 5*n)
		for i := range n {
			changes = append(changes, worstOf(i, chars)...)
		}
		p := render(t, repo, extindex.Filter{}, changes...)
		if len(p.embeds) != 4 {
			t.Fatalf("n=%d: %d embeds, want 4", n, len(p.embeds))
		}
		for i := range p.embeds {
			e := &p.embeds[i]
			if !strings.HasPrefix(e.Description, "**") && !strings.HasPrefix(e.Description, "xxxxxxxxxxxxxxxxxxxx ") {
				t.Errorf("n=%d: %s has no line: %q", n, e.Title, e.Description)
			}
		}
		pub := newPublish(changes, omitted, 0)
		if p := renderPublish(t, repo, extindex.Filter{}, pub); !p.partial || len(p.embeds) != 4 {
			t.Errorf("n=%d, omitted: partial %v, %d embeds", n, p.partial, len(p.embeds))
		}
		m, ok := postRenderer(repo, extindex.Filter{}).renderMinimal(newPublish(changes, nil, 0))
		if !ok || len(m.embeds) != 1 || m.embeds[0].Description != countLines(n) {
			t.Fatalf("minimal: %v %+v", ok, m)
		}
		checkLimits(t, m)
	}
}

func countLines(n int) string {
	line := func(count int, one, other string) string {
		if count == 1 {
			return fmt.Sprintf(one, count)
		}
		return fmt.Sprintf(other, count)
	}
	return line(2*n, "%d new extension", "%d new extensions") + "\n" +
		line(n, "%d extension renamed", "%d extensions renamed") + "\n" +
		line(n, "%d extension removed", "%d extensions removed") + "\n" +
		line(n, "%d extension updated", "%d extensions updated")
}

func TestFileCut(t *testing.T) {
	t.Parallel()
	const n = 3000
	changes := make([]extindex.Change, 0, n)
	for i := range n {
		changes = append(changes, worst(i)[2])
	}
	file := postRenderer(testRepo(), extindex.Filter{}).file(newPublish(changes, nil, 0))
	if len(file) > maxAttachment || len(file) < maxAttachment-2000 {
		t.Fatalf("attachment of %d bytes", len(file))
	}
	lines := strings.Split(strings.TrimSuffix(string(file), "\n"), "\n")
	last := strings.Replace(lines[len(lines)-1], ",", "", 1)
	var more int
	if _, err := fmt.Sscanf(last, "… %d more lines not shown", &more); err != nil {
		t.Fatalf("last line %q: %v", last, err)
	}
	if kept := len(lines) - 1; kept+more != n+1 {
		t.Errorf("%d lines kept and %d not shown, want %d", kept, more, n+1)
	}
	if !strings.HasPrefix(lines[0], "## 3,000 extensions updated") || !strings.HasPrefix(lines[len(lines)-2], "**") {
		t.Errorf("lines %q … %q", lines[0], lines[len(lines)-2])
	}
}

// Changes an outbox row didn't store are counted, unfiltered, in the titles, each section's "and
// N more" and the attachment's last line, and make the post partial.
func TestRenderOmitted(t *testing.T) {
	t.Parallel()
	nsfw := with(ext("Hidden", "1.0", 1), func(p *extindex.Package) { p.Content = extindex.ContentNSFW })
	changes := []extindex.Change{added(ext("Newcomer", "1.0", 1)), added(nsfw), removed(ext("Leaver", "1.0", 1))}
	omitted := map[extindex.ChangeKind]int{extindex.Added: 2, extindex.Readded: 1, extindex.Updated: 4, "moved": 7}
	safe := extindex.Filter{Content: extindex.ContentSafeOnly}
	repo := testRepo()
	repo.Link = extindex.LinkNone
	pub := newPublish(changes, omitted, 0)
	p := renderPublish(t, repo, safe, pub)
	want := []string{
		"4 new extensions|**Newcomer** · en · 1.0\nand 3 more", "1 extension removed|**Leaver** · en · 1.0", "4 extensions updated|and 4 more",
	}
	if got := shown(p); !slices.Equal(got, want) || !p.partial {
		t.Errorf("post = %q, partial %v\nwant %q", got, p.partial, want)
	}
	if got, want := string(postRenderer(repo, safe).file(pub)), "## 4 new extensions\n**Newcomer** · en · 1.0\n"+
		"## 1 extension removed\n**Leaver** · en · 1.0\n… 7 more lines not shown\n"; got != want {
		t.Errorf("attachment = %q, want %q", got, want)
	}
	m, ok := postRenderer(repo, safe).renderMinimal(pub)
	if !ok || m.embeds[0].Description != "4 new extensions\n1 extension removed\n4 extensions updated" {
		t.Errorf("minimal = %+v, %v", m.embeds, ok)
	}
	// Collapsed with omitted ones: no names, since not every one is known; the languages and the rest.
	many := newPublish(updates(20, "en", "es"), map[extindex.ChangeKind]int{extindex.Updated: 1000}, 0)
	if got := shown(renderPublish(t, repo, safe, many)); !slices.Equal(got, []string{"1,020 extensions updated|en 10 · es 10\nand 1,000 more"}) {
		t.Errorf("collapsed = %q", got)
	}
	// Every listed change filtered out: the omitted ones still post.
	p = renderPublish(t, repo, safe, newPublish([]extindex.Change{added(nsfw)}, map[extindex.ChangeKind]int{extindex.Removed: 1}, 0))
	if got := shown(p); !slices.Equal(got, []string{"1 extension removed|and 1 more"}) {
		t.Errorf("omitted only = %q", got)
	}
}

func TestCutLines(t *testing.T) {
	t.Parallel()
	more := func(n int) string { return fmt.Sprintf("+%d", n) }
	cases := []struct {
		name     string
		lines    []string
		headings []bool
		extra    int
		limit    int
		want     string
	}{
		{"fits", []string{"aaa", "bb"}, []bool{false, false}, 0, 7, "aaa\nbb\n"},
		{"one byte over", []string{"aa", "bbbb"}, []bool{false, false}, 0, 7, "aa\n+1\n"},
		{"none kept", []string{"aaaaaa", "bb"}, []bool{false, false}, 0, 6, "+2\n"},
		{"heading at the cut", []string{"#a", "b", "#c", "dddd"}, []bool{true, false, true, false}, 0, 12, "#a\nb\n+2\n"},
		{"fits with extra", []string{"aaa", "bb"}, []bool{false, false}, 5, 20, "aaa\nbb\n+5\n"},
		{"cut with extra", []string{"aa", "bbbb"}, []bool{false, false}, 9, 8, "aa\n+10\n"},
		{"extra alone", nil, nil, 3, 20, "+3\n"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := cutLines(tt.lines, tt.headings, tt.extra, tt.limit, more)
			if string(got) != tt.want || len(got) > tt.limit {
				t.Errorf("cutLines = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRenderPseudo(t *testing.T) {
	t.Parallel()
	r := &renderer{text: i18ntest.Pseudo(t).Text, repo: testRepo()}
	langs := make([]string, 20)
	for i := range langs {
		langs[i] = fmt.Sprintf("l-%d", i)
	}
	few := make([]extindex.Change, 0, 20*4)
	for i := range 20 {
		few = append(few, worst(i)...)
	}
	for _, p := range []*publish{
		newPublish(few, nil, 0), newPublish(updates(30, langs...), nil, 0), newPublish(updates(300, langs...), map[extindex.ChangeKind]int{extindex.Updated: 9}, 0),
		newPublish(updates(300, "en"), nil, 300), newPublish(updates(300, "en"), nil, 310),
	} {
		out, _ := r.render(p)
		for _, e := range out.embeds {
			i18ntest.NoEnglish(t, e.Title, e.Description)
		}
		i18ntest.NoEnglish(t, strings.Split(string(bytes.TrimSpace(r.file(p))), "\n")...)
	}
}
