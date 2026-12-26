package extlookup

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// Folders and sources of the tests.
const (
	source      = "example-org/app"
	examplePath = "src/en/examplescans"
	themeName   = "exampletheme"
)

// changesNow is when the tests of the changes take place.
func changesNow() time.Time { return time.Unix(1_766_000_000, 0) }

// commit is one made days before changesNow, its hash made of days and seed.
func commit(seed, days int, title string, files int) githubapi.Commit {
	return githubapi.Commit{Hash: fmt.Sprintf("%020x%020x", seed, days), At: changesNow().AddDate(0, 0, -days), Title: title, Files: files}
}

// commits are n small ones, a day apart from day from on.
func commits(seed, from, n int, format string) []githubapi.Commit {
	out := make([]githubapi.Commit, n)
	for i := range out {
		out[i] = commit(seed, from+i, fmt.Sprintf(format, i+1, 100+i), 2)
	}
	return out
}

func ownQuery() *query { return &query{source: source, path: examplePath, name: "Example Scans"} }

func themeQuery() *query { return &query{source: source, path: themePath(themeName), theme: true} }

func ownFolder(cs ...githubapi.Commit) *folder {
	return newFolder(&githubapi.History{Repo: source, Files: []string{"theme = \"exampletheme\"", ""}, Commits: cs}, ownQuery(), nil)
}

func titles(cs []change) []string {
	out := make([]string, len(cs))
	for i := range cs {
		out[i] = cs[i].title
	}
	return out
}

// TestTitles: the number that ends a title and the name in front of it.
func TestTitles(t *testing.T) {
	t.Parallel()
	n := newNames("Example Scans", "examplescans", "exampletheme")
	for _, c := range []struct {
		raw, want string
		number    int
	}{
		{"Fix the reader (#123)", "Fix the reader", 123},
		{"fix the reader", "Fix the reader", 0},
		{"Example Scans: fix covers (#5)", "Fix covers", 5},
		{"ExampleScans: fix covers", "Fix covers", 0},
		{"example scans (EN): fix covers", "Fix covers", 0},
		{"Example Scans (pt-BR): fix covers", "Fix covers", 0},
		{"ExampleTheme (multi-src): fix covers", "Fix covers", 0},
		{"Example Scans - update domain", "Update domain", 0},
		{"[Example Scans] update domain", "Update domain", 0},
		{"[Example Scans]: update domain", "Update domain", 0},
		{"ExampleTheme: add paging", "Add paging", 0},
		{"example scans [EN]: fix covers", "Fix covers", 0},
		{"Example Scans (ID) : fix covers", "Fix covers", 0},
		{"[Example Scans] (EN): fix covers", "Fix covers", 0},
		{"[Example Scans] (rework) fix covers", "(rework) fix covers", 0},
		{"Example Scans: 1.6 (#7)", "Example Scans: 1.6", 7},
		{"example scans (EN): v2", "Example scans (EN): v2", 0},
		{"Example Scans: \U0001f389", "Example Scans: \U0001f389", 0},
		{"Example Scans: ok", "Ok", 0},
		{"Example Scans: 修正", "修正", 0},
		{"Example Scans: (#7)", "Example Scans:", 7},
		{"Example Scans (#7)", "Example Scans", 7},
		{"(#7)", "(#7)", 0},
		{"Example Scanslation: fix covers", "Example Scanslation: fix covers", 0},
		{"My Example Scans: fix covers", "My Example Scans: fix covers", 0},
		{"Example Scans (new site): fix covers", "Example Scans (new site): fix covers", 0},
		{"Example Scans fix covers", "Example Scans fix covers", 0},
		{"[Other] Example Scans: fix covers", "[Other] Example Scans: fix covers", 0},
		{"Example-Scans: fix covers", "Fix covers", 0},
		{"Undo the fix (#1) for covers", "Undo the fix (#1) for covers", 0},
		{"Revert \"Fix (#1)\" (#2)", "Revert \"Fix (#1)\"", 2},
		{"Fix covers (#0)", "Fix covers (#0)", 0},
		{"Fix covers (#1234567890)", "Fix covers (#1234567890)", 0},
		{"Fix\tthe\u202e reader", "Fix the reader", 0},
		{"élargir la page", "Élargir la page", 0},
		{"例え: fix", "例え: fix", 0},
	} {
		title, number := readTitle(c.raw)
		if got := n.without(title); got != c.want || number != c.number {
			t.Errorf("%q: %q #%d, want %q #%d", c.raw, got, number, c.want, c.number)
		}
	}
	if got := newNames("例え", "", "!"); len(got) != 1 || got.without("例え: fix") != "Fix" {
		t.Errorf("names = %q", got)
	}
}

// TestLongTitle: a title of 5,000 characters keeps its number and is cut.
func TestLongTitle(t *testing.T) {
	t.Parallel()
	f := ownFolder(commit(1, 1, strings.Repeat("a: ", 1666)+"(#9)", 1))
	if len(f.changes) != 1 || f.changes[0].number != 9 || len([]rune(f.changes[0].title)) != maxChangeTitle {
		t.Errorf("changes = %+v", f.changes)
	}
}

// TestOwnChanges: which commits of its folder an extension shows, by their size and title.
func TestOwnChanges(t *testing.T) {
	t.Parallel()
	f := ownFolder(
		commit(1, 1, "Twenty", 20), commit(1, 2, "Twenty-one", 21), commit(1, 3, "Unknown", -1), commit(1, 4, "None", 0),
		commit(1, 5, "Example Scans: many", 900), commit(1, 6, "[examplescans] unknown", -1), commit(1, 7, "Example Theme: many", 900),
		commit(1, 8, "\u200b", 1),
	)
	want := []string{"Twenty", "None", "Many", "Unknown", "0000000"}
	if got := titles(f.changes); !slices.Equal(got, want) {
		t.Errorf("shown %q, want %q", got, want)
	}
	if !f.first.Equal(changesNow().AddDate(0, 0, -8)) {
		t.Errorf("first at %v", f.first)
	}
	if n := len(ownFolder(commits(1, 1, 40, "Change %d (#%d)")...).changes); n != maxChanges {
		t.Errorf("%d of 40 kept", n)
	}
}

// TestBuildFile: the theme and the package a build file names.
func TestBuildFile(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][2]string{
		"keiyoushi {\n    name = \"X\"\n    theme = \"example-theme_2\"\n}":       {"example-theme_2", ""},
		"ext {\n    extName = 'X'\n    themePkg = 'exampletheme'\n}":              {"exampletheme", ""},
		"x {\n    pkgName = \"en.oldname\"\n    theme = \"exampletheme\"\n}":      {"exampletheme", "en.oldname"},
		"// theme = \"exampletheme\"\nmytheme = \"other\"\nbaseTheme = \"other\"": {"", ""},
		"theme = \"../../secret\"": {"", ""},
		"theme = \"" + strings.Repeat("a", 51) + "\"\npkgName = \"en.x](https://a.b)\"": {"", ""},
		"theme = \"Upper\"": {"", ""},
	} {
		f := newFolder(&githubapi.History{Repo: source, Files: []string{"", text}}, ownQuery(), nil)
		if !f.built || f.theme != want[0] || f.pkg != want[1] {
			t.Errorf("%q: %+v, want %q", text, f, want)
		}
	}
	if f := newFolder(&githubapi.History{Files: []string{"", ""}}, ownQuery(), nil); f.built {
		t.Error("built without a build file")
	}
}

// TestThemeChanges: which of a theme's commits show, how many, and in which order with 0, 2 and 10 of the
// extension's own.
func TestThemeChanges(t *testing.T) {
	t.Parallel()
	shared := commit(9, 4, "ExampleTheme: in both (#8)", 3)
	theme := newFolder(&githubapi.History{Repo: source, Commits: []githubapi.Commit{
		commit(2, 1, "Add Other Scans (#1)", 3), commit(2, 2, "ExampleTheme: forty-one", 41), commit(2, 3, "ExampleTheme: forty (#2)", 40),
		shared, commit(2, 5, "[Example Theme] five", 1), commit(2, 6, "exampletheme - six", 1), commit(2, 7, "ExampleTheme: seven", 1),
		commit(2, 90, "ExampleTheme: old", 1),
	}}, themeQuery(), nil)
	if want := []string{"Forty", "In both", "Five", "Six", "Seven", "Old"}; !slices.Equal(titles(theme.changes), want) {
		t.Fatalf("theme's = %q, want %q", titles(theme.changes), want)
	}
	clean := commit(1, 60, "Clean up", 500) // the extension's first, not shown
	for name, c := range map[string]struct {
		own  []githubapi.Commit
		want []string
	}{
		"none of its own": {[]githubapi.Commit{clean}, []string{"Forty", "In both", "Five"}},
		"two":             {[]githubapi.Commit{commit(1, 2, "Own A", 1), commit(1, 6, "Own B", 1), clean}, []string{"Own A", "Forty", "In both", "Five", "Own B"}},
		"one in both":     {[]githubapi.Commit{shared, clean}, []string{"Forty", "In both", "Five", "Six"}},
		"younger than some": {
			[]githubapi.Commit{commit(1, 5, "Add source", 9)},
			[]string{"Forty", "In both", "Add source", "Five"},
		},
		"ten": {commits(1, 4, 10, "Own %d (#%d)"), []string{
			"Forty", "Own 1", "In both", "Own 2", "Five", "Own 3", "Own 4", "Own 5", "Own 6", "Own 7", "Own 8", "Own 9", "Own 10",
		}},
	} {
		own := ownFolder(c.own...)
		if got := titles(merge(own, theme.changes, examplePkg)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if n := len(merge(ownFolder(commits(1, 0, 40, "Own %d (#%d)")...), theme.changes, examplePkg)); n != maxChanges {
		t.Errorf("%d shown", n)
	}
}

// TestThemeNamesOthers: a theme's change that names other extensions shows only under those.
func TestThemeNamesOthers(t *testing.T) {
	t.Parallel()
	g := newFakeGitHub()
	h, _ := testHistory(g)
	h.index = fakeCatalog{
		{Pkg: examplePkg, Names: []string{"Example Scans"}},
		{Pkg: "org.en.first", Names: []string{"First Reader", "Leser"}},
		{Pkg: "org.en.second", Names: []string{"Fast", "Example Theme"}},
	}
	build := "theme = \"exampletheme\""
	g.put(examplePath, build, commit(1, 90, "Add source", 1))
	g.put("src/en/first", build, commit(3, 90, "Add source", 1))
	g.put(themePath(themeName), "", commit(2, 1, "ExampleTheme: fix FirstReader and others", 1), commit(2, 2, "ExampleTheme: fix First Reader, Example Scans", 1),
		commit(2, 3, "ExampleTheme (multi): fast paging", 1), commit(2, 4, "ExampleTheme: keep the first readers", 1), commit(2, 5, "ExampleTheme: neuer Leser", 1))
	for _, c := range []struct {
		pkg  *extindex.Package
		want []string
	}{
		{pkg("Example Scans", examplePkg), []string{"Fix First Reader, Example Scans", "Fast paging", "Keep the first readers", "Add source"}},
		{pkg("First Reader", "org.en.first"), []string{"Fix FirstReader and others", "Fix First Reader, Example Scans", "Fast paging", "Add source"}},
	} {
		if got, err := h.changes(t.Context(), source, c.pkg, false); err != nil || !slices.Equal(titles(got.list), c.want) {
			t.Errorf("%s: %q, %v; want %q", c.pkg.Name, titles(got.list), err, c.want)
		}
	}
}

// TestFolderSize: a kept folder doesn't hold its build file.
func TestFolderSize(t *testing.T) {
	t.Parallel()
	const line = "theme = \""
	text := line + themeName + "\"\n" + strings.Repeat("x", 1000)
	f := newFolder(&githubapi.History{Files: []string{text}}, ownQuery(), nil)
	if f.theme != themeName || unsafe.StringData(f.theme) == unsafe.StringData(text[len(line):]) {
		t.Errorf("theme %q, or it is the build file's own bytes", f.theme)
	}
}

// shownAnswer is a message as text: what it says, then its buttons.
func shownAnswer(mu *discord.MessageUpdate) string {
	var b strings.Builder
	if *mu.Content != "" {
		b.WriteString(*mu.Content + "\n")
	}
	for i := range *mu.Embeds {
		b.WriteString((*mu.Embeds)[i].Title + "\n" + (*mu.Embeds)[i].Description + "\n")
	}
	for _, c := range buttonsOf(*mu.Components) {
		target := c.CustomID
		if c.URL != "" {
			target = c.URL
		}
		b.WriteString("[" + c.Label + "] " + target + "\n")
	}
	return b.String()
}

func buttonsOf(rows []discord.LayoutComponent) []discord.ButtonComponent {
	var out []discord.ButtonComponent
	for _, l := range rows {
		if row, ok := l.(discord.ActionRowComponent); ok {
			for _, c := range row.Components {
				if b, ok := c.(discord.ButtonComponent); ok {
					out = append(out, b)
				}
			}
		}
	}
	return out
}

// answerWith is an answer about Example Scans with list.
func answerWith(list []change) *changesAnswer {
	at := changesNow().Add(-3 * time.Hour)
	return &changesAnswer{
		ext:   extindex.Found{ID: 7, Package: extindex.Package{Name: "Example Scans", Version: "1.6.45"}, VersionAt: &at},
		found: found{source: source, path: examplePath, list: list},
	}
}

// TestChangesGolden shows the answer with 1, 6, 7, 15 and 40 changes before and after More, and in each
// other state (GOLDEN_UPDATE=1 writes testdata/changes.golden).
func TestChangesGolden(t *testing.T) {
	t.Parallel()
	const file = "testdata/changes.golden"
	var b strings.Builder
	show := func(name string, a *changesAnswer, n int) {
		mu := a.update(core.Msg.English, n)
		b.WriteString("== " + name + "\n" + shownAnswer(&mu) + "\n")
	}
	for _, n := range []int{1, 6, 7, 15, 40} {
		a := answerWith(ownFolder(commits(1, 1, n, "Example Scans: change %d (#%d)")...).changes)
		show(fmt.Sprintf("%d changes", n), a, firstChanges)
		if n > firstChanges {
			show(fmt.Sprintf("%d changes, More", n), a, maxChanges)
		}
	}
	seed := answerWith(ownFolder(commit(1, 1, "Add source", 9)).changes)
	seed.ext.VersionAt = nil
	show("not seen published, a commit without a pull request", seed, firstChanges)
	gone := answerWith(ownFolder(commit(1, 9, "Remove Example Scans (#12)", 9)).changes)
	gone.ext.RemovedAt = gone.ext.VersionAt
	show("removed", gone, firstChanges)
	hostile := answerWith(ownFolder(
		commit(1, 1, "@everyone **bold** <@5> `x` (#1)", 1), commit(1, 2, "join discord.gg/abc or https://example.org", 1),
		commit(1, 3, "x](https://example.org) [y", 1), commit(1, 4, "# Heading (#1) in the middle", 1),
	).changes)
	hostile.ext.Package.Name = "Example [x](https://example.org)"
	show("strangers' titles", hostile, firstChanges)
	for _, m := range []core.Msg{msgChangesNone(), msgChangesLater(), msgChangesUnavailable()} {
		a := answerWith(nil)
		a.refused = m
		show("no list", a, firstChanges)
	}
	nowhere := answerWith(nil)
	nowhere.found.path, nowhere.refused = "", msgChangesNone()
	show("no folder", nowhere, firstChanges)
	show("no source", &changesAnswer{refused: msgChangesUnavailable()}, firstChanges)

	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(want) {
		t.Errorf("answers differ from %s (GOLDEN_UPDATE=1 writes it):\n%s", file, b.String())
	}
}

// TestChangesLimits: the longest list is within Discord's limits with every line linked and named.
func TestChangesLimits(t *testing.T) {
	t.Parallel()
	repo := strings.Repeat("o", 39) + "/" + strings.Repeat("r", 100)
	for _, char := range []string{"*", "😀", "a"} {
		cs := make([]githubapi.Commit, 20)
		for i := range cs {
			cs[i] = commit(1, i, strings.Repeat(char, 5000), 1)
		}
		a := answerWith(ownFolder(cs...).changes)
		a.ext.Package.Name, a.ext.Package.Version = strings.Repeat("*", 300), strings.Repeat("*", 100)
		a.found.source, a.found.path = repo, "src/"+strings.Repeat("l", 100)+"/"+strings.Repeat("n", 97)
		for _, text := range []func(core.Msg) string{core.Msg.English, i18ntest.Pseudo(t).Text} {
			e := changesEmbed(text, &a.ext, &a.found, maxChanges)
			if u := discordfmt.Units(e.Description); u > maxChangesText || discordfmt.Units(e.Title) > maxTitle {
				t.Errorf("%s: %d units, title %d", char, u, discordfmt.Units(e.Title))
			}
			for _, l := range strings.Split(e.Description, "\n")[2:] {
				if !strings.Contains(l, "https://github.com/"+repo) || !strings.Contains(l, strings.ToUpper(char)) {
					t.Errorf("line %q", l)
				}
			}
			if n := strings.Count(e.Description, "\n"); n != maxChanges+1 {
				t.Errorf("%d line breaks", n)
			}
		}
	}
}

// TestChangesPseudo: every text of the list is from the catalog.
func TestChangesPseudo(t *testing.T) {
	t.Parallel()
	p := i18ntest.Pseudo(t)
	a := answerWith(ownFolder(commits(1, 1, 7, "%d%d")...).changes)
	a.ext.Package.Name, a.ext.Package.Version = "1", "1"
	mu := a.update(p.Text, firstChanges)
	seed, gone := a.ext, a.ext
	seed.VersionAt, gone.RemovedAt = nil, a.ext.VersionAt
	i18ntest.NoEnglish(t, buttonsOf(*mu.Components)[0].Label, buttonsOf(*mu.Components)[1].Label,
		strings.Split((*mu.Embeds)[0].Description, "\n")[0],
		strings.Split(changesEmbed(p.Text, &seed, &a.found, 1).Description, "\n")[0],
		strings.Split(changesEmbed(p.Text, &gone, &a.found, 1).Description, "\n")[0],
		p.Text(msgChangesButton()), p.Text(msgChangesNone()), p.Text(msgChangesLater()), p.Text(msgChangesUnavailable()))
}
