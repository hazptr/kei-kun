package extlookup

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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

// commit is one made days before changesNow, its hash made of days and seed, that left the version at version;
// -1 removed the build file.
func commit(seed, days int, title string, version int) githubapi.Commit {
	c := githubapi.Commit{Hash: fmt.Sprintf("%020x%020x", seed, days), At: changesNow().AddDate(0, 0, -days), Title: title}
	if version >= 0 {
		c.Build = &githubapi.Build{Version: strconv.Itoa(version)}
	}
	return c
}

// commits are n version bumps, a day apart from day from on.
func commits(seed, from, n int, format string) []githubapi.Commit {
	out := make([]githubapi.Commit, n)
	for i := range out {
		out[i] = commit(seed, from+i, fmt.Sprintf(format, i+1, 100+i), n-i)
	}
	return out
}

func ownQuery() *query { return &query{source: source, path: examplePath, name: "Example Scans"} }

func themeQuery() *query { return &query{source: source, path: themePath(themeName)} }

// ownFolder is Example Scans' folder, of the theme since its first commit, its whole history cs.
func ownFolder(cs ...githubapi.Commit) *folder { return newFolder(themed(themeName, cs), ownQuery()) }

// themed is the whole history cs of a build file that names theme.
func themed(theme string, cs []githubapi.Commit) *githubapi.History {
	for i := range cs {
		if cs[i].Build != nil {
			cs[i].Build.Theme = theme
		}
	}
	return &githubapi.History{Repo: source, Commits: cs, Whole: true}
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

// TestBumps: which commits are in the list, by the version each left.
func TestBumps(t *testing.T) {
	t.Parallel()
	bare := commit(1, 4, "No number", 0)
	bare.Build.Version = ""
	for name, c := range map[string]struct {
		cs   []githubapi.Commit
		part bool // older commits are missing
		want []string
	}{
		"none":         {nil, false, nil},
		"its first":    {[]githubapi.Commit{commit(1, 1, "Add", 1)}, false, []string{"Add"}},
		"and a change": {[]githubapi.Commit{commit(1, 1, "Clean up", 2), commit(1, 2, "Bump", 2), commit(1, 3, "Style", 1), commit(1, 9, "Add", 1)}, false, []string{"Bump", "Add"}},
		"a revert": {
			[]githubapi.Commit{commit(1, 1, "Again", 7), commit(1, 2, "Revert", 5), commit(1, 3, "Fix", 6), commit(1, 9, "Add", 5)},
			false,
			[]string{"Again", "Revert", "Fix", "Add"},
		},
		"older ones missing": {[]githubapi.Commit{commit(1, 1, "Bump", 3), commit(1, 2, "Bump two", 2), commit(1, 3, "Unknown", 1)}, true, []string{"Bump", "Bump two"}},
		"the same, missing":  {[]githubapi.Commit{commit(1, 1, "Style", 3), commit(1, 2, "Unknown", 3)}, true, nil},
		"removed":            {[]githubapi.Commit{commit(1, 1, "Remove", -1), commit(1, 2, "Style", 2), commit(1, 3, "Add", 2)}, false, []string{"Remove", "Add"}},
		"gone for a while":   {[]githubapi.Commit{commit(1, 1, "Bring back", 2), commit(1, 2, "Remove", -1), commit(1, 3, "Add", 2)}, false, []string{"Add"}},
		"a gap":              {[]githubapi.Commit{commit(1, 1, "Bump", 3), bare, commit(1, 5, "Add", 2)}, false, []string{"Bump", "Add"}},
		"a number later":     {[]githubapi.Commit{commit(1, 1, "Bump", 3), commit(1, 2, "Number", 2), bare}, false, []string{"Bump"}},
		"no number":          {[]githubapi.Commit{bare}, false, nil},
	} {
		h := themed("", c.cs)
		h.Whole = !c.part
		if got := titles(newFolder(h, ownQuery()).changes); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if f := ownFolder(commit(1, 1, "\u200b", 1)); !slices.Equal(titles(f.changes), []string{"0000000"}) {
		t.Errorf("without a title: %q", titles(f.changes))
	}
	if n := len(ownFolder(commits(1, 1, 40, "Change %d (#%d)")...).changes); n != maxChanges {
		t.Errorf("%d of 40 kept", n)
	}
}

// TestThemeBumps: a theme's bumps are the extension's too since it got the theme, in order, each once.
func TestThemeBumps(t *testing.T) {
	t.Parallel()
	shared := commit(9, 4, "ExampleTheme: in both (#8)", 4)
	theme := newFolder(themed("", []githubapi.Commit{
		commit(2, 1, "Add Other Scans (#1)", 6), commit(2, 2, "Clean up", 5), commit(2, 3, "[Example Theme] three", 5), shared,
		commit(2, 5, "exampletheme - Example Scans (EN): five", 3), commit(2, 90, "ExampleTheme: old", 2),
	}), themeQuery())
	if want := []string{"Add Other Scans", "Three", "In both", "Example Scans (EN): five", "Old"}; !slices.Equal(titles(theme.changes), want) {
		t.Fatalf("theme's = %q, want %q", titles(theme.changes), want)
	}
	joined := func(cs ...githubapi.Commit) *folder { // the last two are of another theme and of none
		h := themed(themeName, cs)
		cs[len(cs)-2].Build.Theme, cs[len(cs)-1].Build.Theme = "other", ""
		return newFolder(h, ownQuery())
	}
	for name, c := range map[string]struct {
		own  *folder
		want []string
	}{
		"older than some": {ownFolder(commit(1, 3, "Own", 2), commit(1, 60, "Add source", 1)), []string{"Add Other Scans", "Own", "Three", "In both", "Five", "Add source"}},
		"one in both":     {ownFolder(shared, commit(1, 60, "Add source", 1)), []string{"Add Other Scans", "Three", "In both", "Five", "Add source"}},
		"younger":         {ownFolder(commit(1, 4, "Add source", 1)), []string{"Add Other Scans", "Three", "Add source", "In both"}},
		"another before":  {joined(commit(1, 1, "Own", 5), commit(1, 3, "Move", 4), commit(1, 60, "Other", 3), commit(1, 70, "Add", 2)), []string{"Own", "Add Other Scans", "Move", "Three", "Other", "Add"}},
	} {
		if got := titles(merge(c.own, theme.changes)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if n := len(merge(ownFolder(commits(1, 0, 40, "Own %d (#%d)")...), theme.changes)); n != maxChanges {
		t.Errorf("%d shown", n)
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
	gone := answerWith(ownFolder(commit(1, 9, "Remove Example Scans (#12)", -1)).changes)
	gone.ext.RemovedAt = gone.ext.VersionAt
	show("removed", gone, firstChanges)
	hostile := answerWith(ownFolder(
		commit(1, 1, "@everyone **bold** <@5> `x` (#1)", 4), commit(1, 2, "join discord.gg/abc or https://example.org", 3),
		commit(1, 3, "x](https://example.org) [y", 2), commit(1, 4, "# Heading (#1) in the middle", 1),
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
			cs[i] = commit(1, i, strings.Repeat(char, 5000), len(cs)-i)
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
