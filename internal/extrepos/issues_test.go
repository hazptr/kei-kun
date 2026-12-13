package extrepos

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// fakeFinder answers OpenIssues from a map by package, recording the extensions asked for.
type fakeFinder struct {
	mu     sync.Mutex
	issues map[string]extmatch.Issues // a package missing: ok false
	err    error
	asked  []extmatch.Extension
}

func (f *fakeFinder) OpenIssues(_ context.Context, e extmatch.Extension) (extmatch.Issues, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, e)
	if f.err != nil { // with ok and issues: the error alone must keep the field out
		return extmatch.Issues{Count: 1}, true, f.err
	}
	is, ok := f.issues[e.Pkg]
	return is, ok, nil
}

func (f *fakeFinder) calls() []extmatch.Extension {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// warnCounter counts the records logged at warn or above.
type warnCounter struct {
	mu    sync.Mutex
	warns []string
}

func (*warnCounter) Enabled(context.Context, slog.Level) bool { return true }

func (w *warnCounter) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.warns = append(w.warns, r.Message)
	}
	return nil
}

func (w *warnCounter) WithAttrs([]slog.Attr) slog.Handler { return w }
func (w *warnCounter) WithGroup(string) slog.Handler      { return w }

func (w *warnCounter) logged() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.warns)
}

// issue is issue n of example-org/app, updated n hours after a fixed time.
func issue(n int, title string) extmatch.Issue {
	return extmatch.Issue{
		Repo: "example-org/app", Number: n, Title: title, URL: fmt.Sprintf("https://github.com/example-org/app/issues/%d", n),
		Updated: time.Unix(1_765_000_000, 0).Add(time.Duration(n) * time.Hour),
	}
}

// TestIssueLines: the field's value for no, one and several issues, hostile titles and links.
func TestIssueLines(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", 300)
	cases := []struct {
		name string
		is   extmatch.Issues
		want string
	}{
		{"none", extmatch.Issues{}, "0"},
		{
			"one",
			extmatch.Issues{Count: 1, Top: []extmatch.Issue{issue(12, "Pages blank")}},
			"1\n[example-org/app#12](https://github.com/example-org/app/issues/12) Pages blank",
		},
		{"more than the top, at most 3 shown", extmatch.Issues{Count: 5, Top: []extmatch.Issue{
			issue(5, "e"), issue(4, "d"), issue(3, "c"), issue(2, "b"), issue(1, "a"),
		}}, "5\n[example-org/app#5](https://github.com/example-org/app/issues/5) e\n" +
			"[example-org/app#4](https://github.com/example-org/app/issues/4) d\n" +
			"[example-org/app#3](https://github.com/example-org/app/issues/3) c"},
		{"markdown, mentions, links and line breaks defused", extmatch.Issues{Count: 1, Top: []extmatch.Issue{
			issue(1, "**x** <@1> <@&2> @everyone @here [y](https://evil.example)\n# z `c` ||s|| > q"),
		}}, "1\n[example-org/app#1](https://github.com/example-org/app/issues/1) " +
			"\\*\\*x\\*\\* <@1\\> <@&2\\> @\u200beveryone @\u200bhere \\[y\\](https:\u200b//evil.example) # z \\`c\\` \\|\\|s\\|\\| \\> q"},
		{
			"a title cut to 100 runes",
			extmatch.Issues{Count: 1, Top: []extmatch.Issue{issue(1, long)}},
			"1\n[example-org/app#1](https://github.com/example-org/app/issues/1) " + strings.Repeat("é", 99) + "…",
		},
		{"a link elsewhere isn't made", extmatch.Issues{Count: 1, Top: []extmatch.Issue{
			{Repo: "example-org/app", Number: 1, Title: "t", URL: "https://evil.example/x"},
		}}, "1\nexample-org/app#1 t"},
		{"a link that would break out isn't made", extmatch.Issues{Count: 1, Top: []extmatch.Issue{
			{Repo: "example-org/app", Number: 1, Title: "t", URL: "https://github.com/x)[y](https://evil.example"},
		}}, "1\nexample-org/app#1 t"},
		{"a repository with markdown escaped", extmatch.Issues{Count: 1, Top: []extmatch.Issue{
			{Repo: "example_org/app_x", Number: 1, Title: "", URL: "https://github.com/example_org/app_x/issues/1"},
		}}, "1\n[example\\_org/app\\_x#1](https://github.com/example_org/app_x/issues/1)"},
	}
	for _, tc := range cases {
		if got := issueLines(core.Msg.English, &tc.is); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

// worstIssues are the field's worst case: the largest count, 3 issues of the longest repository
// name of characters the escapes double, the largest number, 256-rune titles of characters the
// escapes double and of characters outside the BMP, and links of maxIssueURL bytes.
func worstIssues() extmatch.Issues {
	repo := strings.Repeat("_", 39) + "/" + strings.Repeat("_", 100)
	u := githubLink + strings.Repeat("_", maxIssueURL-len(githubLink))
	return extmatch.Issues{Count: math.MaxInt, Top: []extmatch.Issue{
		{Repo: repo, Number: math.MaxInt, Title: strings.Repeat("*", 256), URL: u},
		{Repo: repo, Number: math.MaxInt, Title: strings.Repeat("😀", 256), URL: u},
		{Repo: repo, Number: math.MaxInt, Title: strings.Repeat("<@1>", 64), URL: u},
	}}
}

// hostileIssues are 3 issues of a real-sized repository with 256-rune titles of characters
// the escapes double, of characters outside the BMP and of mentions.
func hostileIssues() extmatch.Issues {
	return extmatch.Issues{Count: 600, Top: []extmatch.Issue{
		issue(99_999, strings.Repeat("*", 256)), issue(99_998, strings.Repeat("😀", 256)), issue(99_997, strings.Repeat("<@1>", 64)),
	}}
}

// TestIssueLinesLimits: the field within a field's 1024 units, in English and en-XA, with the
// worst package's embed within Discord's 6000 across the embed: for the worst field (every issue
// on its own line, references unlinked when the link doesn't fit) and for hostile titles in a
// real-sized repository (every issue linked).
func TestIssueLinesLimits(t *testing.T) {
	t.Parallel()
	for _, text := range []func(core.Msg) string{core.Msg.English, i18ntest.Pseudo(t).Text} {
		for _, c := range []struct {
			name   string
			is     extmatch.Issues
			linked int
		}{{"worst", worstIssues(), 0}, {"hostile titles", hostileIssues(), maxIssues}} {
			w := worstPackage()
			w.issues = &c.is
			em := packageEmbed(text, &w)
			last := em.Fields[len(em.Fields)-1]
			if last.Name != text(msgField(fieldIssues)) {
				t.Fatalf("%s: last field %q, want the open issues", c.name, last.Name)
			}
			if n := discordfmt.Units(last.Value); n > maxField || discordfmt.Units(last.Name) > maxIssueName {
				t.Errorf("%s: name %d, value %d units", c.name, discordfmt.Units(last.Name), n)
			}
			if got := strings.Count(last.Value, "\n"); got != maxIssues {
				t.Errorf("%s: %d lines after the count, want %d:\n%s", c.name, got, maxIssues, last.Value)
			}
			if got := strings.Count(last.Value, githubLink); got != c.linked {
				t.Errorf("%s: %d linked, want %d:\n%s", c.name, got, c.linked, last.Value)
			}
			total := discordfmt.Units(em.Title) + discordfmt.Units(em.Author.Name)
			for _, f := range em.Fields {
				total += discordfmt.Units(f.Name) + discordfmt.Units(f.Value)
			}
			if total > maxAnswerEmbeds || len(em.Fields) > 25 {
				t.Errorf("%s: embed %d units, %d fields", c.name, total, len(em.Fields))
			}
		}
	}
	// Rooms too small for a reference end the list; one too small for the link keeps the
	// reference unlinked.
	is := worstIssues()
	if got := issueLine(core.Msg.English, &is.Top[0], 10); got != "" {
		t.Errorf("a reference past the room = %q", got)
	}
	if got := issueLine(core.Msg.English, &is.Top[0], 320); strings.Contains(got, "](") || discordfmt.Units(got) > 320 {
		t.Errorf("a link past the room = %q", got)
	}
}

// TestIssueLinesPseudo: the field renders from the catalog in en-XA.
func TestIssueLinesPseudo(t *testing.T) {
	t.Parallel()
	p := i18ntest.Pseudo(t)
	is := extmatch.Issues{Count: 2, Top: []extmatch.Issue{issue(1, "Pages blank"), issue(2, "Crash")}}
	i18ntest.NoEnglish(t, p.Text(msgField(fieldIssues)), issueLines(p.Text, &is))
}

// TestExtOpenIssues: /ext's answer gains the open issues field last with 0, 1 and 5 matching
// issues; it is absent with a nil finder, when the finder has nothing to search (ok false, as
// with GitHub unconfigured, its token rejected before any index, or no sync yet) and when it
// fails (logged at warn, the answer still sent). Only an answer showing a listed package asks.
func TestExtOpenIssues(t *testing.T) {
	t.Parallel()
	const (
		scans = "org.test.en.examplescans"
		night = "org.test.en.nightreader"
		cafe  = "org.test.fr.cafemanga"
		other = "org.test.de.otherthing"
	)
	five := extmatch.Issues{Count: 5, Top: []extmatch.Issue{issue(5, "e"), issue(4, "d"), issue(3, "c")}}
	f := &fakeFinder{issues: map[string]extmatch.Issues{
		scans: {Count: 1, Top: []extmatch.Issue{issue(7, "Example Scans: pages blank")}},
		night: {},
		cafe:  five,
	}}
	logs := &warnCounter{}
	e := newExtEnvWith(t, f, slog.New(logs))
	e.seedExt()
	fieldName := msgField(fieldIssues).English()
	for _, tc := range []struct {
		name, typed string
		want        string // "" absent
	}{
		{"one issue", e.id(repoA, scans), "1\n[example-org/app#7](https://github.com/example-org/app/issues/7) Example Scans: pages blank"},
		{"no issue", "night reader", "0"},
		{"five issues", "cafe manga", "5\n[example-org/app#5](https://github.com/example-org/app/issues/5) e\n" +
			"[example-org/app#4](https://github.com/example-org/app/issues/4) d\n" +
			"[example-org/app#3](https://github.com/example-org/app/issues/3) c"},
		{"ok false", "other thing", ""},
	} {
		mc := e.ext(extOpts{name: tc.typed})
		if len(mc.Embeds) != 1 {
			t.Fatalf("%s: answer %+v", tc.name, mc)
		}
		fields := mc.Embeds[0].Fields
		got, last := fieldMap(mc.Embeds[0])[fieldName], fields[len(fields)-1]
		if got != tc.want || (tc.want != "" && last.Name != fieldName) || (tc.want == "" && last.Name == fieldName) {
			t.Errorf("%s: field %q (last %q), want %q", tc.name, got, last.Name, tc.want)
		}
	}
	if n := len(f.calls()); n != 4 {
		t.Errorf("finder asked %d times, want 4", n)
	}
	// A list, a removal and nothing found ask nothing.
	for _, v := range []string{"example scans", "old example", "zzz"} {
		e.ext(extOpts{name: v})
	}
	if n := len(f.calls()); n != 4 {
		t.Errorf("finder asked %d times after a list, a removal and nothing found, want 4", n)
	}
	if w := logs.logged(); len(w) != 0 {
		t.Errorf("warnings %q", w)
	}
	// A failing finder: the answer goes out without the field, logged at warn once.
	f.mu.Lock()
	f.err = errors.New("map unavailable")
	f.mu.Unlock()
	mc := e.ext(extOpts{name: e.id(repoA, scans)})
	if len(mc.Embeds) != 1 || fieldMap(mc.Embeds[0])[fieldName] != "" || mc.Embeds[0].Title != "Example Scans" {
		t.Errorf("failing finder: %+v", mc)
	}
	if w := logs.logged(); len(w) != 1 {
		t.Errorf("warnings %q, want one", w)
	}

	// A nil finder: no field.
	n := newExtEnv(t)
	n.seedExt()
	if mc := n.ext(extOpts{name: n.id(repoA, scans)}); fieldMap(mc.Embeds[0])[fieldName] != "" {
		t.Errorf("nil finder: %+v", mc.Embeds[0].Fields)
	}
}

// index makes f the GitHub module's map in small (ADR 0011 §8) over one fixture: each issue
// (newest first) listed under every package the catalog's matcher finds in its title, as hints
// find them; ok for every package the catalog holds.
func (f *fakeFinder) index(exts []extmatch.Extension, issues []extmatch.Issue) {
	m := extmatch.New(exts, nil)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issues = map[string]extmatch.Issues{}
	for _, e := range exts {
		f.issues[e.Pkg] = extmatch.Issues{}
	}
	for _, is := range issues {
		for _, p := range m.Find(is.Title) {
			e := f.issues[p]
			e.Count++
			if len(e.Top) < maxIssues {
				e.Top = append(e.Top, is)
			}
			f.issues[p] = e
		}
	}
}

// TestExtIssuesAsHints: over one fixture, /ext shows for each package the issues the catalog's
// matcher finds naming it, as a map keyed by pkg holds them: /ext asks by the pkg the catalog
// lists, and a package two repositories list shows the same issues from either. That the real
// map gives a package the issues a hint picks is github's TestOpenIssuesAsHints.
func TestExtIssuesAsHints(t *testing.T) {
	t.Parallel()
	f := &fakeFinder{}
	e := newExtEnvWith(t, f, slog.New(slog.DiscardHandler))
	e.seedExt()
	exts, cut, err := NewCatalog(e.pool, testGuild).Extensions(t.Context())
	if err != nil || cut {
		t.Fatalf("catalog: %v, cut %v", err, cut)
	}
	fixture := []extmatch.Issue{
		issue(6, "examplescans and Night Reader both blank"),
		issue(5, "Unrelated crash"),
		issue(4, "Alpha Comics login loop"),
		issue(3, "Example Anime: no episodes"),
		issue(2, "Cafe Manga covers missing"),
		issue(1, "Example Scans: pages blank"),
	}
	f.index(exts, fixture)
	fieldName := msgField(fieldIssues).English()
	cases := []struct{ name, url, pkg, want string }{
		{"by name and joined", repoA, "org.test.en.examplescans", "#6 #1"},
		{"the same pkg in another repository", repoB, "org.test.en.examplescans", "#6 #1"},
		{"by name", repoA, "org.test.en.nightreader", "#6"},
		{"by a source's name", repoA, "org.test.all.multisource", "#4"},
		{"by the part after App:", repoA, "org.test.all.exampleanime", "#3"},
		{"accents folded", repoA, "org.test.fr.cafemanga", "#2"},
		{"none", repoB, "org.test.de.otherthing", ""},
	}
	for _, tc := range cases {
		mc := e.ext(extOpts{name: e.id(tc.url, tc.pkg)})
		var nums []string
		for _, l := range strings.Split(fieldMap(mc.Embeds[0])[fieldName], "\n")[1:] {
			_, after, _ := strings.Cut(l, "#")
			nums = append(nums, "#"+strings.SplitN(after, "]", 2)[0])
		}
		if got := strings.Join(nums, " "); got != tc.want {
			t.Errorf("%s: issues %q, want %q", tc.name, got, tc.want)
		}
	}
	for _, x := range f.calls() {
		if !slices.ContainsFunc(exts, func(c extmatch.Extension) bool { return c.Pkg == x.Pkg }) {
			t.Errorf("asked for %q, which the catalog doesn't hold", x.Pkg)
		}
	}
}
