package extannounce

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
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
func render(tb testing.TB, repo extindex.Repo, f extindex.Filter, changes ...extindex.Change) Post {
	tb.Helper()
	p, ok := Render(repo, changes, nil, f)
	if !ok {
		tb.Fatal("Render posted nothing")
	}
	return p
}

// checkLimits fails tb for each of Discord's or the summary's limits p passes.
func checkLimits(tb testing.TB, p Post) {
	tb.Helper()
	if len(p.Embeds) == 0 || len(p.Embeds) > maxEmbeds {
		tb.Fatalf("%d embeds", len(p.Embeds))
	}
	total := 0
	for i := range p.Embeds {
		e := &p.Embeds[i]
		if e.Author != nil {
			if n := runes(e.Author.Name); n > maxAuthor {
				tb.Errorf("embed %d: author %d runes", i, n)
			}
			total += discordfmt.Units(e.Author.Name)
		}
		if n := discordfmt.Units(e.Title); n > maxTitle {
			tb.Errorf("embed %d: title %d runes", i, n)
		}
		if n := discordfmt.Units(e.Description); n > maxDescription {
			tb.Errorf("embed %d: description %d runes", i, n)
		}
		total += discordfmt.Units(e.Title) + discordfmt.Units(e.Description)
	}
	if total > maxEmbedsTotal {
		tb.Errorf("%d runes across embeds", total)
	}
	switch p.Form {
	case FormSummary:
		if len(p.Embeds) != 1 || discordfmt.Units(p.Embeds[0].Description) > summaryBudget {
			tb.Errorf("summary: %d embeds, description %d runes", len(p.Embeds), discordfmt.Units(p.Embeds[0].Description))
		}
		if len(p.Attachment) == 0 || len(p.Attachment) > maxAttachment {
			tb.Errorf("summary: attachment of %d bytes", len(p.Attachment))
		}
	default:
		if p.Attachment != nil {
			tb.Errorf("%s: attachment of %d bytes", p.Form, len(p.Attachment))
		}
	}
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
			if p.Form != FormFull || len(p.Embeds) != 1 {
				t.Fatalf("form %s, %d embeds", p.Form, len(p.Embeds))
			}
			if got := p.Embeds[0].Description; got != tt.want {
				t.Errorf("line = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRenderFull(t *testing.T) {
	t.Parallel()
	changes := []extindex.Change{
		removed(ext("Gone", "1.0", 10)),
		added(ext("b", "1.0", 10)),
		added(ext("Ábc", "1.0", 10)),
		added(ext("a", "1.0", 10)),
		updated(ext("Up", "1.0", 10), ext("Up", "1.1", 11)),
		readded(ext("c", "0.9", 9), ext("c", "1.0", 10)),
	}
	p := render(t, extindex.Repo{URL: "https://repo.example.org/x/index.json", Link: extindex.LinkNone}, extindex.Filter{}, changes...)
	checkLimits(t, p)
	want := []discord.Embed{
		{
			Author: &discord.EmbedAuthor{Name: "repo.example.org/x/index.json"}, Title: "4 new extensions",
			Description: "**a** · en · 1.0\n**Ábc** · en · 1.0\n**b** · en · 1.0\n**c** · en · 0.9 → 1.0",
		},
		{Title: "1 extension updated", Description: "**Up** · en · 1.0 → 1.1"},
		{Title: "1 extension removed", Description: "**Gone** · en · 1.0"},
	}
	if p.Form != FormFull || len(p.Embeds) != len(want) {
		t.Fatalf("form %s, %d embeds: %+v", p.Form, len(p.Embeds), p.Embeds)
	}
	for i := range want {
		got := p.Embeds[i]
		if got.Title != want[i].Title || got.Description != want[i].Description || (got.Author == nil) != (want[i].Author == nil) ||
			got.Author != nil && got.Author.Name != want[i].Author.Name {
			t.Errorf("embed %d = %q %q %+v, want %q %q", i, got.Title, got.Description, got.Author, want[i].Title, want[i].Description)
		}
	}
}

func TestRenderSamePkgOrder(t *testing.T) {
	t.Parallel()
	b, a := ext("Same", "1.0", 1), ext("Same", "1.0", 1)
	b.Pkg, a.Pkg = "org.b", "org.a"
	r := newRenderer(nil, language.English, extindex.Repo{}, extindex.Filter{})
	if got := r.sorted([]extindex.Change{added(b), added(a)}); got[0].New.Pkg != "org.a" {
		t.Errorf("sorted first = %s, want org.a", got[0].New.Pkg)
	}
}

func TestRenderRenamedOrder(t *testing.T) {
	t.Parallel()
	r := newRenderer(nil, language.English, extindex.Repo{}, extindex.Filter{})
	got := r.sorted([]extindex.Change{renamed(ext("B", "1", 1), ext("A", "1", 1)), renamed(ext("A", "1", 1), ext("Z", "1", 1))})
	if got[0].Old.Name != "A" {
		t.Errorf("sorted first = %s → %s, want A → Z (by old name)", got[0].Old.Name, got[0].New.Name)
	}
}

func TestRenderUnknownKind(t *testing.T) {
	t.Parallel()
	if _, ok := Render(testRepo(), []extindex.Change{{Kind: "moved", New: ext("A", "1", 1)}}, nil, extindex.Filter{}); ok {
		t.Error("Render posted a change of an unknown kind")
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
			r := newRenderer(nil, language.English, testRepo(), tt.filter)
			var got []string
			for _, s := range r.sections(changes, nil) {
				for i := range s.changes {
					got = append(got, s.changes[i].Shown().Name)
				}
			}
			if s := fmt.Sprintf("%d: %s", len(got), strings.Join(got, " ")); s != tt.want {
				t.Errorf("listed %q, want %q", s, tt.want)
			}
		})
	}
	if _, ok := Render(testRepo(), []extindex.Change{added(nsfw)}, nil, extindex.Filter{Content: extindex.ContentSafeOnly}); ok {
		t.Error("Render posted a change the filter drops")
	}
	if _, ok := RenderMinimal(testRepo(), []extindex.Change{added(nsfw)}, nil, extindex.Filter{Content: extindex.ContentSafeOnly}); ok {
		t.Error("RenderMinimal posted a change the filter drops")
	}
	if p := render(t, testRepo(), extindex.Filter{Content: extindex.ContentHideNSFW}, added(mixed), added(nsfw)); p.Embeds[0].Title != "1 new extension" {
		t.Errorf("title = %q: counts are of what is listed", p.Embeds[0].Title)
	}
}

// fullSections is n sections of one change each, for full's limits.
func fullSections(n int) []section {
	secs := make([]section, n)
	for i := range secs {
		secs[i] = section{key: secNew, changes: []extindex.Change{added(ext("A", "1", 1))}}
	}
	return secs
}

func TestFullLimits(t *testing.T) {
	t.Parallel()
	x := func(n int) string { return strings.Repeat("x", n) }
	title := runes("1 new extension")
	cases := []struct {
		name   string
		secs   int
		lines  [][]string
		embeds int // 0: doesn't fit
	}{
		{"description at 4096", 1, [][]string{{x(2000), x(2095)}}, 1},
		{"description past 4096", 1, [][]string{{x(2000), x(2096)}}, 2},
		{"line past 4096", 1, [][]string{{x(4097)}}, 0},
		{"10 embeds", 10, repeatLines(10, x(1)), 10},
		{"11 embeds", 11, repeatLines(11, x(1)), 0},
		{"6000 runes", 1, [][]string{{x(4000), x(6000 - 1 - title - 4000)}}, 2},
		{"6001 runes", 1, [][]string{{x(4000), x(6001 - 1 - title - 4000)}}, 0},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newRenderer(core.Msg.English, language.English, extindex.Repo{Name: "R"}, extindex.Filter{})
			embeds, ok := r.full(fullSections(tt.secs), tt.lines)
			if got := len(embeds); ok != (tt.embeds > 0) || got != tt.embeds {
				t.Fatalf("full = %d embeds, %v; want %d", got, ok, tt.embeds)
			}
			if ok {
				checkLimits(t, Post{Form: FormFull, Embeds: embeds})
				if tt.embeds == 2 && tt.secs == 1 && embeds[1].Title != "" {
					t.Errorf("continuation titled %q", embeds[1].Title)
				}
			}
		})
	}
}

func repeatLines(n int, l string) [][]string {
	out := make([][]string, n)
	for i := range out {
		out[i] = []string{l}
	}
	return out
}

func TestRenderSummary(t *testing.T) {
	t.Parallel()
	changes := make([]extindex.Change, 0, 302)
	for i := range 300 {
		name := fmt.Sprintf("Extension %03d", i)
		changes = append(changes, updated(ext(name, "1.4.10", 10), ext(name, "1.4.11", 11)))
	}
	changes = append(changes, added(ext("Newcomer", "1.0", 1)), removed(ext("Leaver", "1.0", 1)))
	p := render(t, testRepo(), extindex.Filter{}, changes...)
	checkLimits(t, p)
	if p.Form != FormSummary {
		t.Fatalf("form %s", p.Form)
	}
	desc := p.Embeds[0].Description
	head := "1 new extension\n300 extensions updated\n1 extension removed\n\n**New**\nNewcomer\n\n**Removed**\nLeaver\n\n**Updated**\nExtension 000, Extension 001, "
	if !strings.HasPrefix(desc, head) || !strings.Contains(desc, "\nand ") || !strings.HasSuffix(desc, " more") {
		t.Errorf("description = %q", desc)
	}
	if p.Embeds[0].Author == nil || p.Embeds[0].Author.Name != "Repo" {
		t.Errorf("author = %+v", p.Embeds[0].Author)
	}
	file := string(p.Attachment)
	if !strings.HasPrefix(file, "## 1 new extension\n**Newcomer** · en · 1.0 · https://") ||
		!strings.Contains(file, "\n## 300 extensions updated\n**Extension 000** · en · 1.4.10 → 1.4.11 · https://") ||
		strings.Count(file, "\n") != 300+2+3 || strings.Contains(file, "[APK]") {
		t.Errorf("attachment starts %q, %d lines", file[:200], strings.Count(file, "\n"))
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
	forms := map[Form]bool{}
	for _, n := range []int{1, 2, 40, 400} {
		changes := make([]extindex.Change, 0, 5*n)
		for i := range n {
			changes = append(changes, worstOf(i, chars)...)
		}
		p := render(t, repo, extindex.Filter{}, changes...)
		checkLimits(t, p)
		forms[p.Form] = true
		m, ok := RenderMinimal(repo, changes, nil, extindex.Filter{})
		if !ok || m.Form != FormMinimal || len(m.Embeds) != 1 || m.Embeds[0].Description != countLines(n) {
			t.Fatalf("minimal: %v %+v", ok, m)
		}
		checkLimits(t, m)
		forms[m.Form] = true
		if p.Form == FormFull {
			titled := 0
			for i := range p.Embeds {
				if p.Embeds[i].Title != "" {
					titled++
				}
			}
			if titled != 4 {
				t.Errorf("n=%d: %d titled embeds, want 4", n, titled)
			}
			continue
		}
		desc := p.Embeds[0].Description
		for _, h := range []string{"**New**", "**Updated**", "**Renamed**", "**Removed**"} {
			if !strings.Contains(desc, "\n\n"+h+"\n") {
				t.Errorf("n=%d: summary has no %s list: %q", n, h, desc)
			}
		}
	}
	if len(forms) != 3 {
		t.Errorf("forms seen: %v", forms)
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
		line(n, "%d extension updated", "%d extensions updated") + "\n" +
		line(n, "%d extension renamed", "%d extensions renamed") + "\n" +
		line(n, "%d extension removed", "%d extensions removed")
}

func TestRenderAttachmentCut(t *testing.T) {
	t.Parallel()
	changes := make([]extindex.Change, 0, 1000)
	for i := range 1000 {
		changes = append(changes, worst(i)[2])
	}
	p := render(t, testRepo(), extindex.Filter{}, changes...)
	checkLimits(t, p)
	file := p.Attachment
	if len(file) > maxAttachment || len(file) < maxAttachment-2000 {
		t.Fatalf("attachment of %d bytes", len(file))
	}
	lines := strings.Split(strings.TrimSuffix(string(file), "\n"), "\n")
	last := lines[len(lines)-1]
	var more int
	if _, err := fmt.Sscanf(last, "… %d more lines not shown", &more); err != nil {
		t.Fatalf("last line %q: %v", last, err)
	}
	if kept := len(lines) - 1; kept+more != 1001 {
		t.Errorf("%d lines kept and %d not shown, want 1001", kept, more)
	}
	if !strings.HasPrefix(lines[0], "## 1,000 extensions updated") || !strings.HasPrefix(lines[len(lines)-2], "**") {
		t.Errorf("lines %q … %q", lines[0], lines[len(lines)-2])
	}
}

// Changes an outbox row didn't store are counted, unfiltered, in the section counts, the
// summary's "and N more" and the attachment's last line, and force the summary form.
func TestRenderOmitted(t *testing.T) {
	t.Parallel()
	nsfw := with(ext("Hidden", "1.0", 1), func(p *extindex.Package) { p.Content = extindex.ContentNSFW })
	changes := []extindex.Change{added(ext("Newcomer", "1.0", 1)), added(nsfw), removed(ext("Leaver", "1.0", 1))}
	omitted := map[extindex.ChangeKind]int{extindex.Added: 2, extindex.Readded: 1, extindex.Updated: 4, "moved": 7}
	p, ok := Render(testRepo(), changes, omitted, extindex.Filter{Content: extindex.ContentSafeOnly})
	if !ok {
		t.Fatal("Render posted nothing")
	}
	checkLimits(t, p)
	if p.Form != FormSummary {
		t.Fatalf("form %s, want the summary", p.Form)
	}
	want := "4 new extensions\n4 extensions updated\n1 extension removed\n\n" +
		"**New**\nNewcomer\nand 3 more\n\n**Removed**\nLeaver\n\n4 more updated"
	if d := p.Embeds[0].Description; d != want {
		t.Errorf("description = %q, want %q", d, want)
	}
	file := string(p.Attachment)
	if !strings.HasPrefix(file, "## 4 new extensions\n**Newcomer** · en · 1.0 · https://") ||
		!strings.Contains(file, "\n## 1 extension removed\n**Leaver** · en · 1.0\n") ||
		!strings.HasSuffix(file, "\n… 7 more lines not shown\n") || strings.Contains(file, "updated") {
		t.Errorf("attachment = %q", file)
	}
	m, ok := RenderMinimal(testRepo(), changes, omitted, extindex.Filter{Content: extindex.ContentSafeOnly})
	if !ok || m.Embeds[0].Description != "4 new extensions\n4 extensions updated\n1 extension removed" {
		t.Errorf("minimal = %+v, %v", m.Embeds, ok)
	}
	// Every listed change filtered out: the omitted ones still post.
	if p, ok := Render(testRepo(), []extindex.Change{added(nsfw)}, map[extindex.ChangeKind]int{extindex.Removed: 1}, extindex.Filter{Content: extindex.ContentSafeOnly}); !ok ||
		p.Embeds[0].Description != "1 extension removed\n\n1 more removed" || string(p.Attachment) != "… 1 more line not shown\n" {
		t.Errorf("omitted only = %+v, %q, %v", p.Embeds, p.Attachment, ok)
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
	r := newRenderer(i18ntest.Pseudo(t).Text, language.English, testRepo(), extindex.Filter{})
	for _, n := range []int{1, 40} {
		changes := make([]extindex.Change, 0, 5*n)
		for i := range n {
			changes = append(changes, worst(i)...)
		}
		p, _ := r.render(changes, nil)
		for _, e := range p.Embeds {
			i18ntest.NoEnglish(t, e.Title, e.Description)
		}
		if p.Form == FormSummary {
			i18ntest.NoEnglish(t, strings.Split(string(bytes.TrimSpace(p.Attachment)), "\n")...)
		}
	}
}
