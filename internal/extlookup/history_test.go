package extlookup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
)

// fakeGitHub is GitHub as the module asks it: a history for each path, an empty one for any other.
type fakeGitHub struct {
	mu       sync.Mutex
	at       map[string]githubapi.History
	fail     map[string]error // by path
	rejected bool
	asked    []string // "repo path", and "+build" when build files were asked for
	// hold, when set, is received from before an answer.
	hold chan struct{}
}

func newFakeGitHub() *fakeGitHub {
	return &fakeGitHub{at: map[string]githubapi.History{}, fail: map[string]error{}}
}

func (g *fakeGitHub) TokenOK(context.Context) bool { return !g.TokenRejected() }

func (g *fakeGitHub) TokenRejected() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.rejected
}

func (g *fakeGitHub) History(ctx context.Context, repo, path string, files ...string) (githubapi.History, error) {
	g.mu.Lock()
	ask := repo + " " + path
	if len(files) > 0 {
		ask += "+build"
	}
	g.asked = append(g.asked, ask)
	h, err, hold := g.at[path], g.fail[path], g.hold
	g.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return githubapi.History{}, githubapi.ErrTimeout
		}
	}
	if err != nil {
		return githubapi.History{}, err
	}
	h.Repo = repo
	if len(h.Files) == 0 {
		h.Files = make([]string, len(files))
	}
	return h, nil
}

// put sets path's history, with build as its build file.
func (g *fakeGitHub) put(path, build string, cs ...githubapi.Commit) {
	g.mu.Lock()
	defer g.mu.Unlock()
	h := githubapi.History{Commits: cs}
	if build != "" {
		h.Files = []string{build, ""}
	}
	g.at[path] = h
}

func (g *fakeGitHub) set(path string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail[path] = err
}

// queries are the queries since the last call.
func (g *fakeGitHub) queries() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.asked
	g.asked = nil
	return out
}

// fakeCatalog is the index's extensions.
type fakeCatalog []extmatch.Extension

func (c fakeCatalog) Extensions(context.Context) (exts []extmatch.Extension, cut bool, err error) {
	for _, e := range c {
		exts = append(exts, extmatch.Extension{Pkg: e.Pkg, Names: slices.Clone(e.Names)})
	}
	return exts, false, nil
}

func testHistory(g *fakeGitHub) (*history, *clock) {
	clk := &clock{t: changesNow()}
	return newHistory(g, fakeCatalog{}, clk.now, slog.New(slog.DiscardHandler)), clk
}

func pkg(name, id string) *extindex.Package { return &extindex.Package{Name: name, Pkg: id} }

const examplePkg = "org.test.extension.en.examplescans"

// TestHistoryThemed: one query for the folder and one for its theme, each kept 10 minutes; a theme that
// can't be read is left out and asked for again.
func TestHistoryThemed(t *testing.T) {
	t.Parallel()
	g := newFakeGitHub()
	h, clk := testHistory(g)
	g.put(examplePath, "theme = \"exampletheme\"", commit(1, 2, "Own", 1), commit(1, 30, "Add source", 1))
	g.put("lib-multisrc/exampletheme", "", commit(2, 1, "ExampleTheme: paging", 9))
	g.set("lib-multisrc/exampletheme", githubapi.ErrTimeout)
	ask := func(want ...string) {
		t.Helper()
		got, err := h.changes(t.Context(), source, pkg("Example Scans", examplePkg), false)
		if err != nil || !slices.Equal(titles(got.list), want) || got.path != examplePath || got.source != source {
			t.Errorf("%+v, %v; want %q", got, err, want)
		}
	}
	const own, theme = source + " " + examplePath + "+build", source + " lib-multisrc/exampletheme"
	queries := func(want ...string) {
		t.Helper()
		if got := g.queries(); !slices.Equal(got, want) {
			t.Errorf("queries %q, want %q", got, want)
		}
	}
	ask("Own", "Add source")
	queries(own, theme)
	g.set("lib-multisrc/exampletheme", nil)
	ask("Paging", "Own", "Add source")
	queries(theme)
	clk.t = clk.t.Add(folderKept - time.Second)
	ask("Paging", "Own", "Add source")
	queries()
	clk.t = clk.t.Add(time.Second)
	ask("Paging", "Own", "Add source")
	queries(own, theme)
}

// TestHistoryMoved: a listed extension without a build file where its package says is looked for under its
// name, and shown only when the build file there names the package; never the old folder's list.
func TestHistoryMoved(t *testing.T) {
	t.Parallel()
	old := []githubapi.Commit{commit(1, 50, "Old", 1)}
	for name, c := range map[string]struct {
		shown, build string
		path         string   // "" not found
		queries      []string // beyond the old folder's
	}{
		"found":             {"New Néme", "pkgName = \"en.examplescans\"", "src/en/newneme", []string{"src/en/newneme+build"}},
		"another extension": {"New Néme", "name = \"New Neme\"", "", []string{"src/en/newneme+build"}},
		"another package":   {"New Néme", "pkgName = \"es.examplescans\"", "", []string{"src/en/newneme+build"}},
		"not there":         {"New Néme", "", "", []string{"src/en/newneme+build"}},
		"the same folder":   {"Example Scans", "", "", nil},
		"no folder's name":  {"新しい", "", "", nil},
	} {
		g := newFakeGitHub()
		h, _ := testHistory(g)
		g.put(examplePath, "", old...)
		g.put("src/en/newneme", c.build, commit(2, 1, "New Neme: moved", 1))
		got, err := h.changes(t.Context(), source, pkg(c.shown, examplePkg), false)
		want := []string{}
		if c.path != "" {
			want = []string{"Moved"}
		}
		if err != nil || got.path != c.path || got.source != source || !slices.Equal(titles(got.list), want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		asked := []string{source + " " + examplePath + "+build"}
		for _, q := range c.queries {
			asked = append(asked, source+" "+q)
		}
		if q := g.queries(); !slices.Equal(q, asked) {
			t.Errorf("%s: queries %q, want %q", name, q, asked)
		}
		// Removed, its folder is gone and its history is the answer.
		if got, err := h.changes(t.Context(), source, pkg(c.shown, examplePkg), true); err != nil || !slices.Equal(titles(got.list), []string{"Old"}) {
			t.Errorf("%s, removed: %+v, %v", name, got, err)
		}
	}
}

// TestHistoryPackage: a package whose parts can't be a folder's asks nothing.
func TestHistoryPackage(t *testing.T) {
	t.Parallel()
	g := newFakeGitHub()
	h, _ := testHistory(g)
	for _, p := range []string{"", "one", "org..x", "org.en.a/b", "org.en.a-b", "org.é.x", "org.en."} {
		if got, err := h.changes(t.Context(), source, pkg("X", p), false); err != nil || got.path != "" || len(got.list) != 0 {
			t.Errorf("%q: %+v, %v", p, got, err)
		}
	}
	if q := g.queries(); len(q) != 0 {
		t.Errorf("queries %q", q)
	}
}

// TestHistoryManyAsk: a thousand at once send one query and share its outcome, an error too; the one who
// asked first may leave.
func TestHistoryManyAsk(t *testing.T) {
	t.Parallel()
	for _, fail := range []error{nil, githubapi.ErrTimeout} {
		synctest.Test(t, func(t *testing.T) {
			g := newFakeGitHub()
			g.hold = make(chan struct{})
			h, _ := testHistory(g)
			g.put(examplePath, "name = 1", commit(1, 1, "Own", 1))
			g.set(examplePath, fail)
			var first error
			ctx, leave := context.WithCancel(t.Context())
			go func() { _, first = h.changes(ctx, source, pkg("Example Scans", examplePkg), false) }()
			synctest.Wait()
			errs := make([]error, 1000)
			for i := range errs {
				go func() { _, errs[i] = h.changes(t.Context(), source, pkg("Example Scans", examplePkg), false) }()
			}
			synctest.Wait()
			leave()
			synctest.Wait()
			if !errors.Is(first, context.Canceled) {
				t.Errorf("the first: %v", first)
			}
			close(g.hold)
			synctest.Wait()
			for _, err := range errs {
				if !errors.Is(err, fail) {
					t.Fatalf("%v, want %v", err, fail)
				}
			}
			if n := len(g.queries()); n != 1 {
				t.Errorf("%d queries", n)
			}
		})
	}
}

// TestHistoryLimit: the 31st query within a minute isn't sent; what is kept still answers.
func TestHistoryLimit(t *testing.T) {
	t.Parallel()
	g := newFakeGitHub()
	h, clk := testHistory(g)
	ask := func(i int) error {
		_, err := h.changes(t.Context(), source, pkg("X", fmt.Sprintf("org.en.x%d", i)), true)
		return err
	}
	for i := range maxQueries {
		if err := ask(i); err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
		clk.t = clk.t.Add(time.Second)
	}
	if err := ask(30); !errors.Is(err, errBusy) {
		t.Errorf("the 31st: %v", err)
	}
	if err := ask(3); err != nil {
		t.Errorf("one kept: %v", err)
	}
	if n := len(g.queries()); n != maxQueries {
		t.Errorf("%d queries", n)
	}
	clk.t = changesNow().Add(queryWindow)
	if err := ask(30); err != nil {
		t.Errorf("a minute after the first: %v", err)
	}
	if err := ask(31); !errors.Is(err, errBusy) {
		t.Errorf("within a minute of the second: %v", err)
	}
}

// TestHistoryUnsent: a query the client never sent doesn't count, one that failed does.
func TestHistoryUnsent(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		err    error
		counts bool
	}{
		"queued":            {githubapi.ErrQueued, false},
		"held back":         {&githubapi.RateLimitError{Until: changesNow().Add(time.Hour)}, false},
		"refused, no time":  {&githubapi.RateLimitError{Until: changesNow().Add(time.Hour), Code: 403}, true},
		"timed out in send": {githubapi.ErrTimeout, true},
	} {
		g := newFakeGitHub()
		h, _ := testHistory(g)
		g.set(examplePath, c.err)
		for range 2 * maxQueries {
			_, _ = h.changes(t.Context(), source, pkg("Example Scans", examplePkg), true)
		}
		want := 2 * maxQueries
		if c.counts {
			want = maxQueries
		}
		if n := len(g.queries()); n != want {
			t.Errorf("%s: %d queries, want %d", name, n, want)
		}
	}
}

// TestHistoryWarns: presses that fail are one line in the log a minute.
func TestHistoryWarns(t *testing.T) {
	t.Parallel()
	g := newFakeGitHub()
	h, clk := testHistory(g)
	var out strings.Builder
	h.log = slog.New(slog.NewTextHandler(&out, nil))
	g.set(examplePath, githubapi.ErrTimeout)
	for _, want := range []int{1, 2} {
		for range 2 * maxQueries {
			_, _ = h.changes(t.Context(), source, pkg("Example Scans", examplePkg), true)
		}
		if n := strings.Count(out.String(), "\n"); n != want {
			t.Errorf("%d lines, want %d", n, want)
		}
		clk.t = clk.t.Add(warnEvery)
	}
}

// TestHistoryKept: 200 folders are kept, the least recently used dropped first.
func TestHistoryKept(t *testing.T) {
	t.Parallel()
	g := newFakeGitHub()
	h, _ := testHistory(g)
	key := func(i int) string { return fmt.Sprint(i) }
	for i := range foldersKept {
		h.keep(key(i), &folder{})
	}
	h.get(key(0))
	h.keep(key(foldersKept), &folder{})
	if h.get(key(0)) == nil || h.get(key(1)) != nil || h.get(key(foldersKept)) == nil || len(h.kept) != foldersKept || h.used.Len() != foldersKept {
		t.Errorf("%d kept, %d in the list", len(h.kept), h.used.Len())
	}
}

// TestRefusal: what a member is told of each error.
func TestRefusal(t *testing.T) {
	t.Parallel()
	limit := func(d time.Duration) error { return &githubapi.RateLimitError{Until: changesNow().Add(d)} }
	const later, unavailable = "Try again in a minute.", "Not available right now."
	for _, c := range []struct {
		err  error
		want string
	}{
		{errBusy, later},
		{githubapi.ErrTimeout, later},
		{githubapi.ErrQueued, later},
		{&githubapi.StatusError{Code: 502}, later},
		{context.DeadlineExceeded, later},
		{limit(2 * time.Minute), later},
		{limit(2*time.Minute + time.Second), unavailable},
		{githubapi.ErrTokenRejected, unavailable},
		{githubapi.ErrNoRepo, unavailable},
		{githubapi.ErrRepoRefused, unavailable},
	} {
		if got := refusal(fmt.Errorf("wrapped: %w", c.err), changesNow()).English(); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}

// press presses the button id of mc as by and returns what the bot did: the edits of its answer, and its
// follow-ups.
func (e *extEnv) press(mc *discord.MessageCreate, id string) (deferred discord.InteractionResponseType, edits []discord.MessageUpdate, followUps []string) {
	e.t.Helper()
	before, calls := len(e.rest.Edits()), len(e.rest.Calls())
	ev, got := postheretest.Press(e.t, e.client, &postheretest.Click{
		Message: postheretest.Shown(mc), Button: id, By: 6, Channel: extChannel, Perms: sendPerms, App: postheretest.CanWrite,
	})
	e.host.OnEvent(ev)
	all := got.All()
	if len(all) != 1 {
		e.t.Fatalf("responses = %+v, want one defer", all)
	}
	if c, ok := all[0].Data.(discord.MessageCreate); ok && !isEphemeral(c) {
		e.t.Error("the answer isn't private")
	}
	for _, c := range e.rest.Calls()[calls:] {
		if c.Method == discordtest.MethodCreateFollowupMessage {
			if !isEphemeral(*c.Message) {
				e.t.Error("the follow-up isn't private")
			}
			followUps = append(followUps, c.Message.Content)
		}
	}
	return all[0].Type, e.rest.Edits()[before:], followUps
}

// withSource gives repoA a source.
func (e *extEnv) withSource(change func(s *extindex.Settings)) {
	s := extSettings()
	s.Repositories[0].Source = source
	if change != nil {
		change(&s)
	}
	e.set.set(s)
}

// TestRecentChanges goes through the button on /ext's answer: who gets it, the list, More, and each way it
// can't answer.
func TestRecentChanges(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.seedExt()
	labels := func(mc *discord.MessageCreate) []string {
		buttons := buttonsOf(mc.Components)
		out := make([]string, len(buttons))
		for i := range buttons {
			out[i] = buttons[i].Label
		}
		return out
	}
	mc := e.ext(extOpts{name: "night reader"})
	if got := labels(&mc); !slices.Equal(got, []string{"Post here"}) {
		t.Errorf("without a source: %q", got)
	}
	e.withSource(nil)
	mc = e.ext(extOpts{name: "night reader"})
	if got := labels(&mc); !slices.Equal(got, []string{"Recent changes", "Post here"}) || len(mc.Components) != 1 {
		t.Fatalf("with a source: %q in %d rows", got, len(mc.Components))
	}
	for _, name := range []string{"example scans", "other thing"} { // a list, and a repository without a source
		if other := e.ext(extOpts{name: name}); !slices.Equal(labels(&other), []string{"Post here"}) {
			t.Errorf("%s: %q", name, labels(&other))
		}
	}
	button := buttonsOf(mc.Components)[0].CustomID
	list := func(id string) *discord.MessageUpdate {
		t.Helper()
		_, edits, followUps := e.press(&mc, id)
		if len(edits) != 1 || len(followUps) != 0 {
			t.Fatalf("%s: edits %+v, follow-ups %q", id, edits, followUps)
		}
		return &edits[0]
	}
	says := func(name, want string) {
		t.Helper()
		if got := shownAnswer(list(button)); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	const folderURL = "[Full history] https://github.com/example-org/app/commits/HEAD/src/en/nightreader\n"
	const later = "Try again in a minute.\n" + folderURL
	const repoURL = "[Full history] https://github.com/example-org/app\n"

	e.gh.set("src/en/nightreader", githubapi.ErrTimeout)
	says("an error", later)
	e.gh.set("src/en/nightreader", &githubapi.RateLimitError{Until: e.clk.t.Add(time.Hour)})
	says("a long wait", "Not available right now.\n"+folderURL)
	e.gh.set("src/en/nightreader", githubapi.ErrNoRepo)
	says("no repository", "Not available right now.\n")
	if h := e.m.Health(t.Context()); len(h.Problems) != 1 || h.Problems[0].Text.English() != "Source not found" {
		t.Errorf("health %+v", h)
	}
	e.gh.set("src/en/nightreader", nil)
	says("no folder", "No changes found.\n"+repoURL)
	if h := e.m.Health(t.Context()); len(h.Problems) != 0 {
		t.Errorf("health after a good read %+v", h)
	}
	e.clk.t = e.clk.t.Add(folderKept)
	e.gh.put("src/en/nightreader", "name = 1", commit(1, 1, "Clean up", 900))
	says("nothing to show", "No changes found.\n"+folderURL)
	e.clk.t = e.clk.t.Add(folderKept)

	e.gh.put("src/en/nightreader", "name = 1", commits(1, 1, 40, "Change %d (#%d)")...)
	e.gh.queries()
	first := list(button)
	if text := shownAnswer(first); strings.Count(text, "/pull/") != firstChanges || !strings.HasPrefix(text, "Night Reader\nVersion 1.4.1\n\n[Change 1]") {
		t.Errorf("list %s", text)
	}
	more := buttonsOf(*first.Components)[0]
	if more.Label != "More" || more.CustomID != button+"/more" {
		t.Fatalf("buttons %+v", *first.Components)
	}
	kind, edits, followUps := e.press(&mc, more.CustomID)
	if kind != discord.InteractionResponseTypeDeferredUpdateMessage || len(edits) != 1 || len(followUps) != 0 ||
		strings.Count((*edits[0].Embeds)[0].Description, "/pull/") != maxChanges || len(buttonsOf(*edits[0].Components)) != 1 {
		t.Errorf("More: kind %d, %+v, %q", kind, edits, followUps)
	}
	if q := e.gh.queries(); len(q) != 1 {
		t.Errorf("queries %q, want one for both", q)
	}
	// More that fails leaves the list.
	e.clk.t = e.clk.t.Add(folderKept)
	e.gh.set("src/en/nightreader", githubapi.ErrTimeout)
	if _, edits, followUps := e.press(&mc, more.CustomID); len(edits) != 0 || !slices.Equal(followUps, []string{"Try again in a minute."}) {
		t.Errorf("failed More: %+v, %q", edits, followUps)
	}
	e.gh.set("src/en/nightreader", nil)

	e.gh.queries()
	e.withSource(func(s *extindex.Settings) { s.Content = extindex.ContentHideNSFW })
	says("hidden", "Not found.\n")
	e.withSource(func(s *extindex.Settings) { s.Repositories[0].Source = "" })
	says("source removed", "Not available right now.\n")
	e.withSource(nil)
	e.gh.rejected = true
	says("token rejected", "Not available right now.\n"+folderURL)
	if q := e.gh.queries(); len(q) != 0 {
		t.Errorf("queries %q", q)
	}
	e.gh.rejected = false

	// A removed extension has the button, and its folder's history without its theme's.
	e.gh.put("src/en/oldexample", "", commit(3, 5, "Remove Old Example (#77)", 12))
	mc = e.ext(extOpts{name: "old example"})
	if got := labels(&mc); !slices.Equal(got, []string{"Recent changes", "Post here"}) {
		t.Fatalf("removed: %q", got)
	}
	button = buttonsOf(mc.Components)[0].CustomID
	want := "Old Example\nRemoved <t:1765000000:R>.\n\n[Remove Old Example](https://github.com/example-org/app/pull/77) · <t:1765568000:R>\n" +
		"[Full history] https://github.com/example-org/app/commits/HEAD/src/en/oldexample\n"
	says("removed", want)
}

// TestRecentChangesPosted: the button is on a posted answer too, for anyone.
func TestRecentChangesPosted(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.seedExt()
	e.withSource(nil)
	mc := e.ext(extOpts{name: "night reader"})
	ev, _ := postheretest.Press(t, e.client, &postheretest.Click{
		Message: postheretest.Shown(&mc), By: 5, Channel: extChannel, Perms: sendPerms, App: postheretest.CanWrite,
	})
	e.host.OnEvent(ev)
	posts := e.rest.Created()
	if len(posts) != 1 {
		t.Fatalf("%d posts", len(posts))
	}
	left := buttonsOf(posts[0].Message.Components)
	if len(left) != 1 || left[0].Label != "Recent changes" {
		t.Fatalf("the post's buttons %+v", left)
	}
	if kind, edits, _ := e.press(posts[0].Message, left[0].CustomID); kind != discord.InteractionResponseTypeDeferredCreateMessage || len(edits) != 1 {
		t.Errorf("pressed by another: kind %d, %+v", kind, edits)
	}
}

// TestRecentChangesNoToken: without a token there is no button, and an old one asks nothing.
func TestRecentChangesNoToken(t *testing.T) {
	t.Parallel()
	e := newExtEnv(t)
	e.seedExt()
	e.withSource(nil)
	mc := e.ext(extOpts{name: "night reader"})
	e.m.history = nil
	if now := e.ext(extOpts{name: "night reader"}); len(buttonsOf(now.Components)) != 1 {
		t.Errorf("buttons %+v", now.Components)
	}
	if _, edits, _ := e.press(&mc, buttonsOf(mc.Components)[0].CustomID); len(edits) != 1 || *edits[0].Content != "Not available right now." || len(e.gh.queries()) != 0 {
		t.Errorf("an old button: %+v", edits)
	}
}

// TestHealth: what keeps the recent changes from being read.
func TestHealth(t *testing.T) {
	t.Parallel()
	report := func(change func(m *Module, s *extindex.Settings, g *fakeGitHub)) core.Health {
		g, s := newFakeGitHub(), extSettings()
		s.Repositories[0].Source, s.Repositories[1].Source = source, "example-org/other"
		log := slog.New(slog.DiscardHandler)
		m := New(Deps{Issues: extissues.New(), GitHub: g, Token: "tok", Now: time.Now, Log: log})
		change(m, &s, g)
		m.idx = extindex.New(core.Fixed(s), nil, nil, testGuild, nil, time.Now, log)
		return m.Health(t.Context())
	}
	healthtest.Golden(t, []healthtest.Case{
		{Name: "well", Health: report(func(*Module, *extindex.Settings, *fakeGitHub) {})},
		{Name: "no token", Health: report(func(m *Module, _ *extindex.Settings, _ *fakeGitHub) { m.history = nil })},
		{Name: "no token, no source", Health: report(func(m *Module, s *extindex.Settings, _ *fakeGitHub) {
			m.history = nil
			*s = extSettings()
		})},
		{Name: "token rejected", Health: report(func(_ *Module, _ *extindex.Settings, g *fakeGitHub) { g.rejected = true })},
		{Name: "a source not found, and one no longer set", Health: report(func(m *Module, _ *extindex.Settings, _ *fakeGitHub) {
			m.history.mark("example-org/other", githubapi.ErrNoRepo)
			m.history.mark("example-org/gone", githubapi.ErrNoRepo)
		})},
		{Name: "a source refused", Health: report(func(m *Module, _ *extindex.Settings, _ *fakeGitHub) {
			m.history.mark(source, githubapi.ErrRepoRefused)
			m.history.mark(source, githubapi.ErrTimeout) // says nothing about it
		})},
	})
}
