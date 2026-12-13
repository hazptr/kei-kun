package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// fakeCatalog is the extension catalog a test sets, counting its calls.
type fakeCatalog struct {
	mu    sync.Mutex
	exts  []extmatch.Extension
	cut   bool
	err   error
	calls int
	// hook, when set, runs first in every call, outside the lock.
	hook func(ctx context.Context)
	// noRepos and invalid set Configured: no repository, or invalid settings; else one.
	noRepos, invalid bool
}

func (f *fakeCatalog) Configured() (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.invalid:
		return 0, false
	case f.noRepos:
		return 0, true
	default:
		return 1, true
	}
}

func (f *fakeCatalog) configure(noRepos, invalid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noRepos, f.invalid = noRepos, invalid
}

func (f *fakeCatalog) Extensions(ctx context.Context) ([]extmatch.Extension, bool, error) {
	f.mu.Lock()
	hook := f.hook
	f.mu.Unlock()
	if hook != nil {
		hook(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, false, f.err
	}
	return slices.Clone(f.exts), f.cut, nil
}

func (f *fakeCatalog) setHook(fn func(ctx context.Context)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hook = fn
}

func (f *fakeCatalog) set(exts ...extmatch.Extension) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exts = exts
}

func (f *fakeCatalog) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeCatalog) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func ext(pkg string, names ...string) extmatch.Extension {
	return extmatch.Extension{Pkg: pkg, Names: names}
}

const (
	scansPkg  = "example.scans"
	readerPkg = "example.reader"
)

// catalogFixture are two extensions: Example Scans and Other Reader.
func catalogFixture() []extmatch.Extension {
	return []extmatch.Extension{ext(scansPkg, "Example Scans"), ext(readerPkg, "Other Reader")}
}

// formBody is an issue-form body answering the harness's form field with value.
func formBody(value string) string {
	return "### Extension name\n\n" + value + "\n\n### Steps\n\nExample Scans is mentioned here in passing\n"
}

// catalog runs the catalog job once, the clock moved by d first.
func (h *syncHarness) catalog(d time.Duration) {
	h.t.Helper()
	h.clk.add(d)
	if err := h.m.catalogRun(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

// open is OpenIssues for pkg, as "count: #n #n …" or "not ok".
func (h *syncHarness) open(pkg string) string {
	h.t.Helper()
	is, ok, err := h.m.OpenIssues(h.ctx, ext(pkg))
	if err != nil {
		h.t.Fatal(err)
	}
	return issuesText(is, ok)
}

func issuesText(is extmatch.Issues, ok bool) string {
	if !ok {
		return "not ok"
	}
	parts := []string{fmt.Sprint(is.Count) + ":"}
	for _, t := range is.Top {
		parts = append(parts, fmt.Sprintf("%s#%d", t.Repo, t.Number))
	}
	return strings.Join(parts, " ")
}

// An issue is listed under the extensions its title or its form value names; a name in the
// body outside the field doesn't count. Pull requests and closed issues are left out. The top
// is newest updated first, with links built from the stored full_name.
func TestCatalogTitleAndFormField(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.edit(appID, func(r *ghRepo) { r.fullName = "Example-Org/App" })
	h.cat.set(catalogFixture()...)
	h.gh.put(appID,
		ghItem{number: 1, title: "Example Scans: pages blank", updated: at(1)},
		ghItem{number: 2, title: "Crash on open", body: formBody("Example Scans"), updated: at(2)},
		ghItem{number: 3, title: "Fix Example Scans", pr: true, updated: at(3)},
		ghItem{number: 4, title: "Example Scans broken", state: "closed", updated: at(4)},
		ghItem{number: 5, title: "Other Reader timeout", body: formBody("Other Reader"), updated: at(5)},
		ghItem{number: 6, title: "Settings", body: formBody("none"), updated: at(6)},
	)
	h.run(0)
	h.catalog(0)
	if got, want := h.open(scansPkg), "2: Example-Org/App#2 Example-Org/App#1"; got != want {
		t.Errorf("Example Scans = %q, want %q", got, want)
	}
	if got, want := h.open(readerPkg), "1: Example-Org/App#5"; got != want {
		t.Errorf("Other Reader = %q, want %q (one issue, named by title and field)", got, want)
	}
	if got, want := h.open("example.unknown"), "not ok"; got != want {
		t.Errorf("a package the map doesn't hold = %q, want %q", got, want)
	}
	is, _, _ := h.m.OpenIssues(h.ctx, ext(scansPkg))
	if top := is.Top[0]; top.URL != "https://github.com/Example-Org/App/issues/2" || top.Title != "Crash on open" ||
		!top.Updated.Equal(at(2)) {
		t.Errorf("top = %+v", top)
	}
}

// The top keeps the newest 3 of an extension's issues, a tie keeping the one met first; the
// count is every issue; an issue naming two extensions is listed under both; titles are kept
// to one rune past the 100 a hint shows.
func TestCatalogMapTop(t *testing.T) {
	t.Parallel()
	c := &catalogMap{matcher: extmatch.New(catalogFixture(), nil), byPkg: map[string]*pkgIssues{scansPkg: {}, readerPkg: {}}}
	long := "Example Scans " + strings.Repeat("é", 200)
	for _, it := range []openIssue{
		{Number: 1, Title: "Example Scans one", Updated: at(1)},
		{Number: 2, Title: "Example Scans two", Updated: at(5)},
		{Number: 3, Title: "Example Scans and Other Reader", Updated: at(3)},
		{Number: 4, Title: long, Updated: at(5)},
		{Number: 5, Title: "Nothing named", FormValue: "Other Reader", Updated: at(9)},
		{Number: 6, Title: "Example Scans old", Updated: at(0)},
	} {
		c.add(&matchRepo{key: "example-org/app", name: "example-org/app"}, &it)
	}
	got := issuesText(extmatch.Issues{Count: c.byPkg[scansPkg].count, Top: deref(c.byPkg[scansPkg].top)}, true)
	if want := "5: example-org/app#2 example-org/app#4 example-org/app#3"; got != want {
		t.Errorf("Example Scans = %q, want %q", got, want)
	}
	got = issuesText(extmatch.Issues{Count: c.byPkg[readerPkg].count, Top: deref(c.byPkg[readerPkg].top)}, true)
	if want := "2: example-org/app#5 example-org/app#3"; got != want {
		t.Errorf("Other Reader = %q, want %q", got, want)
	}
	if c.byPkg[scansPkg].top[2] != c.byPkg[readerPkg].top[1] {
		t.Error("an issue naming two extensions isn't shared")
	}
	if title := c.byPkg[scansPkg].top[1].title; title != string([]rune(long)[:maxMapTitle]) {
		t.Errorf("title kept = %d runes, want %d", len([]rune(title)), maxMapTitle)
	}
}

func deref(top []*mapIssue) []extmatch.Issue {
	out := make([]extmatch.Issue, len(top))
	for i, t := range top {
		out[i] = t.issue()
	}
	return out
}

// Repositories with match off, and those whose rows aren't in use, are left out; with none left
// OpenIssues has nothing to search.
func TestCatalogLeavesOutRepositories(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	const otherRepo, otherID = "example-org/other", 6
	h.gh.add(otherID, otherRepo)
	s := h.set.Current()
	s.Repositories = append(s.Repositories, Repository{Repo: otherRepo, Match: MatchOff})
	h.set.set(s)
	h.cat.set(catalogFixture()...)
	h.gh.put(appID, ghItem{number: 1, title: "Example Scans blank", updated: at(1)})
	h.gh.put(otherID, ghItem{number: 7, title: "Example Scans crash", updated: at(2)})
	h.run(0)
	h.catalog(0)
	if got, want := h.open(scansPkg), "1: example-org/app#1"; got != want {
		t.Errorf("Example Scans = %q, want %q", got, want)
	}

	h.gh.remove(appID) // not_found: its rows kept, not used
	h.run(checkEvery)
	if r := h.row(appRepo); r.State != stateNotFound {
		t.Fatalf("state = %s", r.State)
	}
	h.catalog(0)
	if got := h.open(scansPkg); got != "not ok" {
		t.Errorf("with the match repository not found = %q, want not ok", got)
	}
}

// OpenIssues has nothing to search without a token, before the first map, with no repository
// with match on, or before any such repository's backfill listed a page.
func TestOpenIssuesNotOK(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.gh.put(appID, ghItem{number: 1, title: "Example Scans blank", updated: at(1)})
	if got := h.open(scansPkg); got != "not ok" {
		t.Errorf("before the first map = %q", got)
	}
	h.catalog(0)
	if got := h.open(scansPkg); got != "not ok" {
		t.Errorf("before the repository's check = %q", got)
	}
	h.stopAfter(0) // the check runs, the first backfill page doesn't
	h.run(0)
	if r := h.row(appRepo); r.RepoID == 0 || r.Since != nil {
		t.Fatalf("row = %+v", r)
	}
	h.catalog(0)
	if got := h.open(scansPkg); got != "not ok" {
		t.Errorf("before the first backfill page = %q", got)
	}
	h.m.budget = func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, runBudget)
	}
	h.gh.mu.Lock()
	h.gh.hook = nil
	h.gh.mu.Unlock()
	h.run(time.Minute)
	h.catalog(0)
	if got := h.open(scansPkg); got != "1: example-org/app#1" {
		t.Errorf("indexed = %q", got)
	}

	s := h.set.Current()
	s.Repositories[0].Match = MatchOff
	h.set.set(s)
	h.catalog(0)
	if got := h.open(scansPkg); got != "not ok" {
		t.Errorf("match off = %q", got)
	}

	noToken := New(h.set, h.pool, testGuild, h.c, "", h.cat, Discord{}, h.clk.now, h.m.log)
	noToken.catalog.Store(h.m.catalog.Load())
	if is, ok, err := noToken.OpenIssues(h.ctx, ext(scansPkg)); ok || err != nil {
		t.Errorf("no token = %v, %v, %v", is, ok, err)
	}
}

// A rejected token (ADR 0011 §3) stops syncing, not reads: before any index OpenIssues has
// nothing to search (/ext leaves its field out), and once the map is built it goes on serving
// it, never an error.
func TestOpenIssuesTokenRejected(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.gh.put(appID, ghItem{number: 1, title: "Example Scans blank", updated: at(1)})
	var rejecting atomic.Bool
	rejecting.Store(true)
	h.setHook(func(w http.ResponseWriter, _ *http.Request) bool {
		if !rejecting.Load() {
			return false
		}
		w.WriteHeader(http.StatusUnauthorized)
		return true
	})
	h.run(0)
	if !h.m.tokenRejected() {
		t.Fatal("token not rejected")
	}
	h.catalog(0)
	if is, ok, err := h.m.OpenIssues(h.ctx, ext(scansPkg)); ok || err != nil {
		t.Errorf("rejected before any index = %v, %v, %v", is, ok, err)
	}
	rejecting.Store(false)
	h.run(probeEvery)
	h.catalog(catalogEvery)
	if got := h.open(scansPkg); got != "1: example-org/app#1" {
		t.Fatalf("indexed = %q", got)
	}
	rejecting.Store(true)
	h.gh.put(appID, ghItem{number: 2, title: "Example Scans crash", updated: at(2)})
	h.run(pollEvery)
	if !h.m.tokenRejected() {
		t.Fatal("token not rejected again")
	}
	h.catalog(catalogEvery)
	if got := h.open(scansPkg); got != "1: example-org/app#1" {
		t.Errorf("rejected after the index = %q, want the map served", got)
	}
}

// OpenIssues reads the published map while catalogRun rebuilds and publishes new ones (run
// under -race): readers take no lock, and every read sees a whole map.
func TestOpenIssuesDuringRebuild(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.gh.put(appID, ghItem{number: 1, title: "Example Scans blank", updated: at(1)},
		ghItem{number: 2, title: "Other Reader crash", updated: at(2)})
	h.run(0)
	h.catalog(0)
	const readers = 4
	done := make(chan struct{})
	errs := make(chan string, readers)
	var wg sync.WaitGroup
	for range readers {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				for _, p := range []string{scansPkg, readerPkg} {
					is, ok, err := h.m.OpenIssues(h.ctx, ext(p))
					if !ok || err != nil || is.Count != 1 || len(is.Top) != 1 {
						errs <- fmt.Sprintf("%s: %+v, %v, %v", p, is, ok, err)
						return
					}
				}
			}
		})
	}
	for range 20 {
		h.catalog(catalogEvery) // the catalog read again: a new map each run
	}
	close(done)
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}

// Over one fixture, OpenIssues gives an extension the same issues a hint picks for a message
// naming it (ADR 0011 §10: same names and matching as hints): both read the map by package.
func TestOpenIssuesAsHints(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.gh.put(appID,
		ghItem{number: 1, title: "Example Scans: pages blank", updated: at(1)},
		ghItem{number: 2, title: "Crash on open", body: formBody("Other Reader"), updated: at(2)},
		ghItem{number: 3, title: "examplescans and Other Reader time out", updated: at(3)},
		ghItem{number: 4, title: "Example Scans login", updated: at(4)},
		ghItem{number: 5, title: "Example Scans covers", updated: at(5)},
	)
	h.run(0)
	h.catalog(0)
	c := h.m.catalog.Load()
	for _, msg := range []string{"Example Scans is down", "other reader won't load"} {
		named := c.matcher.Find(hintText(msg, ""))
		if len(named) != 1 {
			t.Fatalf("%q names %v", msg, named)
		}
		picked := pickIssues(c, named)
		hinted := make([]string, 0, len(picked))
		for _, hi := range picked {
			hinted = append(hinted, fmt.Sprintf("%s#%d", hi.issue.Repo, hi.issue.Number))
		}
		is, ok, err := h.m.OpenIssues(h.ctx, ext(named[0]))
		if !ok || err != nil {
			t.Fatalf("%s: %v, %v", named[0], ok, err)
		}
		shown := make([]string, 0, len(is.Top))
		for _, it := range is.Top {
			shown = append(shown, fmt.Sprintf("%s#%d", it.Repo, it.Number))
		}
		if !slices.Equal(shown, hinted) || len(shown) == 0 {
			t.Errorf("%q: /ext shows %v, a hint %v", msg, shown, hinted)
		}
	}
}

// The map is rebuilt after a sync that changed an open issue (a new one, an edit, a close), and
// not after one that changed only closed issues or pull requests, nor with nothing changed.
func TestCatalogRebuiltAfterOpenChange(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.gh.put(appID,
		ghItem{number: 1, title: "Crash", updated: at(1)},
		ghItem{number: 2, title: "Old", state: "closed", updated: at(2)},
		ghItem{number: 3, title: "Example Scans fix", pr: true, updated: at(3)},
	)
	h.run(0)
	h.catalog(0)
	builds := h.cat.count()
	h.catalog(catalogTick)
	if n := h.cat.count(); n != builds {
		t.Errorf("rebuilt with nothing changed: %d builds, want %d", n, builds)
	}

	h.gh.put(appID, ghItem{number: 2, title: "Old, Example Scans", state: "closed", updated: at(10)},
		ghItem{number: 3, title: "Example Scans fix v2", pr: true, updated: at(11)})
	h.run(pollEvery)
	h.catalog(catalogTick)
	if n := h.cat.count(); n != builds {
		t.Errorf("rebuilt after closed issues and pull requests changed: %d builds, want %d", n, builds)
	}

	h.gh.put(appID, ghItem{number: 1, title: "Crash in Example Scans", updated: at(12)})
	h.run(pollEvery)
	h.catalog(catalogTick)
	if got := h.open(scansPkg); got != "1: example-org/app#1" {
		t.Errorf("after an edit = %q", got)
	}
	h.gh.put(appID, ghItem{number: 4, title: "Example Scans again", updated: at(13)})
	h.run(pollEvery)
	h.catalog(catalogTick)
	if got := h.open(scansPkg); got != "2: example-org/app#4 example-org/app#1" {
		t.Errorf("after a new issue = %q", got)
	}
	h.gh.put(appID, ghItem{number: 4, title: "Example Scans again", state: "closed", updated: at(14)})
	h.run(pollEvery)
	h.catalog(catalogTick)
	if got := h.open(scansPkg); got != "1: example-org/app#1" {
		t.Errorf("after a close = %q", got)
	}
}

// A settings change the map depends on (hint_ignore, a repository's match) rebuilds it on the
// next run; a change of the catalog shows after 10 minutes.
func TestCatalogRebuildTriggers(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.gh.put(appID, ghItem{number: 1, title: "Example Scans and New Source", updated: at(1)})
	h.run(0)
	h.catalog(0)

	h.cat.set(append(catalogFixture(), ext("example.new", "New Source"))...)
	h.catalog(catalogTick)
	if got := h.open("example.new"); got != "not ok" {
		t.Errorf("catalog change before 10 minutes = %q", got)
	}
	h.catalog(catalogEvery)
	if got := h.open("example.new"); got != "1: example-org/app#1" {
		t.Errorf("catalog change after 10 minutes = %q", got)
	}

	s := h.set.Current()
	s.HintIgnore = "example scans"
	h.set.set(s)
	h.catalog(catalogTick)
	if got := h.open(scansPkg); got != "0:" {
		t.Errorf("ignored = %q", got)
	}
}

// A failing catalog keeps the published map and the reason to rebuild; the job's error is the
// catalog's.
func TestCatalogErrorKeepsMap(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.gh.put(appID, ghItem{number: 1, title: "Example Scans", updated: at(1)})
	h.run(0)
	h.catalog(0)
	h.gh.put(appID, ghItem{number: 2, title: "Example Scans too", updated: at(2)})
	h.run(pollEvery)
	boom := errors.New("boom")
	h.cat.fail(boom)
	h.clk.add(catalogEvery) // the catalog is read again
	if err := h.m.catalogRun(h.ctx); !errors.Is(err, boom) {
		t.Fatalf("catalogRun = %v", err)
	}
	if got := h.open(scansPkg); got != "1: example-org/app#1" {
		t.Errorf("after a failure = %q", got)
	}
	h.cat.fail(nil)
	h.catalog(catalogTick)
	if got := h.open(scansPkg); got != "2: example-org/app#2 example-org/app#1" {
		t.Errorf("after recovery = %q", got)
	}
}

// Hints on (or trial) with an empty catalog is Degraded with the line naming Settings →
// Extensions; off, or before the first map, it isn't.
func TestCatalogHealth(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.run(0)
	s := h.set.Current()
	s.Hints, s.HintChannels = HintsOn, nil
	h.set.set(s)
	if got := h.m.Health(h.ctx); got.State != core.StateOK {
		t.Errorf("before the first map = %+v", got)
	}
	h.catalog(0)
	got := h.m.Health(h.ctx)
	if got.State != core.StateDegraded || got.Detail != hintsNoExts {
		t.Errorf("hints on, empty catalog = %+v", got)
	}
	s.Hints = HintsTrial
	h.set.set(s)
	if got := h.m.Health(h.ctx); got.Detail != hintsNoExts {
		t.Errorf("hints trial, empty catalog = %+v", got)
	}
	s.Hints = HintsOff
	h.set.set(s)
	if got := h.m.Health(h.ctx); got.State != core.StateOK {
		t.Errorf("hints off, empty catalog = %+v", got)
	}
	s.Hints = HintsOn
	h.set.set(s)
	h.cat.set(catalogFixture()...)
	h.catalog(catalogEvery)
	if got := h.m.Health(h.ctx); got.State != core.StateOK {
		t.Errorf("hints on with a catalog = %+v", got)
	}
}

// The extension settings invalid, or without a repository, are Degraded at once while hints
// run, each line naming Settings → Extensions (ADR 0017 §7); off, they aren't.
func TestCatalogHealthSettings(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name             string
		noRepos, invalid bool
		want             string
	}{
		{"invalid", false, true, "Hints: the extension settings are invalid. Fix them in Settings → Extensions."},
		{"no repositories", true, false, "Hints: no extension repositories. Add one in Settings → Extensions."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newSyncHarness(t)
			h.run(0)
			h.cat.configure(tt.noRepos, tt.invalid)
			s := h.set.Current()
			s.Hints, s.HintChannels = HintsOn, nil
			h.set.set(s)
			if got := h.m.Health(h.ctx); got.State != core.StateDegraded || got.Detail != tt.want {
				t.Errorf("before the first map = %+v, want %q", got, tt.want)
			}
			h.cat.set(catalogFixture()...)
			h.catalog(0)
			if got := h.m.Health(h.ctx); got.State != core.StateDegraded || got.Detail != tt.want {
				t.Errorf("with a catalog = %+v, want %q", got, tt.want)
			}
			s.Hints = HintsOff
			h.set.set(s)
			if got := h.m.Health(h.ctx); got.State != core.StateOK {
				t.Errorf("hints off = %+v", got)
			}
		})
	}
	if !strings.Contains(hintsNoExts, "Settings → Extensions") {
		t.Errorf("%q names no settings page", hintsNoExts)
	}
}

// A cut catalog shows in health.
func TestCatalogCutHealth(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.run(0)
	h.cat.set(catalogFixture()...)
	h.cat.mu.Lock()
	h.cat.cut = true
	h.cat.mu.Unlock()
	h.catalog(0)
	got := h.m.Health(h.ctx)
	if !slices.Contains(got.Fields, core.Field{Name: "Catalog", Value: "cut at 2 extensions"}) {
		t.Errorf("fields = %v", got.Fields)
	}
}

// A rebuild for an issue change or a repository change reuses the matcher without reading the
// catalog; the 10-minute read reuses it when the catalog and hint_ignore are unchanged, and
// builds a new one when either changed.
func TestCatalogMatcherReuse(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.gh.put(appID, ghItem{number: 1, title: "Example Scans", updated: at(1)})
	h.run(0)
	h.catalog(0)
	first := h.m.catalog.Load()
	h.gh.put(appID, ghItem{number: 2, title: "Example Scans again", updated: at(2)})
	h.run(pollEvery)
	h.catalog(catalogTick)
	c := h.m.catalog.Load()
	if c == first || c.matcher != first.matcher || h.cat.count() != 1 {
		t.Errorf("issue rebuild: new map %v, same matcher %v, catalog reads %d", c != first, c.matcher == first.matcher, h.cat.count())
	}
	h.catalog(catalogEvery)
	if c := h.m.catalog.Load(); c.matcher != first.matcher || h.cat.count() != 2 {
		t.Errorf("unchanged catalog: same matcher %v, catalog reads %d", c.matcher == first.matcher, h.cat.count())
	}
	h.cat.set(ext(scansPkg, "Example Scans", "Example Mirror"), ext(readerPkg, "Other Reader"))
	h.catalog(catalogEvery)
	if c := h.m.catalog.Load(); c.matcher == first.matcher {
		t.Error("changed catalog: matcher reused")
	}
	second := h.m.catalog.Load().matcher
	s := h.set.Current()
	s.HintIgnore = "nothing listed"
	h.set.set(s)
	h.catalog(catalogTick)
	if c := h.m.catalog.Load(); c.matcher == second || h.cat.count() != 4 {
		t.Errorf("changed hint_ignore: matcher reused %v, catalog reads %d", c.matcher == second, h.cat.count())
	}
}

// An issue change rebuilds the map no sooner than the floor after the last build: 30 s, or 3×
// the last build's time when that is longer; the change waits meanwhile.
func TestCatalogFloor(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.run(0)
	// The first build takes 20 s: the floor is a minute.
	h.cat.setHook(func(context.Context) { h.clk.add(20 * time.Second) })
	h.catalog(0)
	h.cat.setHook(nil)
	built := h.m.catalog.Load().built
	h.gh.put(appID, ghItem{number: 1, title: "Example Scans", updated: at(1)})
	h.run(0)
	h.catalog(30 * time.Second) // 50 s after the build started
	if c := h.m.catalog.Load(); !c.built.Equal(built) || !h.m.openChanged.Load() {
		t.Fatalf("rebuilt within the floor, or the change dropped: built %v, pending %v", c.built, h.m.openChanged.Load())
	}
	h.catalog(10 * time.Second)
	if got := h.open(scansPkg); got != "1: example-org/app#1" {
		t.Errorf("after the floor = %q", got)
	}
	if h.m.openChanged.Load() {
		t.Error("change still pending after the rebuild")
	}
	// A build taking no time: the floor is 30 s. A live lookup writes the new issue.
	h.gh.put(appID, ghItem{number: 2, title: "Example Scans too", updated: at(2)})
	if _, ok, err := h.m.Lookup(h.ctx, appRepo, 2); !ok || err != nil {
		t.Fatalf("lookup = %v, %v", ok, err)
	}
	h.catalog(29 * time.Second)
	if got := h.open(scansPkg); got != "1: example-org/app#1" {
		t.Errorf("within 30 s = %q", got)
	}
	h.catalog(time.Second)
	if got := h.open(scansPkg); got != "2: example-org/app#2 example-org/app#1" {
		t.Errorf("after 30 s = %q", got)
	}
}

// A run past its deadline ends with the context's error, the published map kept.
func TestCatalogDeadline(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.cat.set(catalogFixture()...)
	h.run(0)
	h.catalog(0)
	before := h.m.catalog.Load()
	h.m.catalogBudget = 50 * time.Millisecond
	h.cat.setHook(func(ctx context.Context) { <-ctx.Done() })
	h.cat.fail(context.DeadlineExceeded) // what a read cut by its context returns
	h.clk.add(catalogEvery)
	if err := h.m.catalogRun(h.ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("catalogRun = %v", err)
	}
	if h.m.catalog.Load() != before {
		t.Error("map replaced")
	}
}

// Each write that can change an open issue outside a sync page sets the reason to rebuild: a
// resync's deletion, dropped rows, a live lookup.
func TestCatalogOtherTriggers(t *testing.T) {
	t.Parallel()
	t.Run("resync deletion", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.synced()
		h.m.openChanged.Store(false)
		h.gh.drop(appID, 3)
		h.run(resyncEvery + resyncJitter)
		if got := h.numbers(appRepo); slices.Contains(got, 3) {
			t.Fatalf("items = %v, want 3 deleted", got)
		}
		if !h.m.openChanged.Load() {
			t.Error("not pending after a resync deletion")
		}
	})
	t.Run("dropped rows", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.synced()
		h.m.openChanged.Store(false)
		h.gh.remove(appID)
		h.gh.add(appID+1, appRepo) // another repository under the name: the rows are dropped
		h.run(checkEvery)
		if got := h.items(appRepo); got != 0 {
			t.Fatalf("items = %d", got)
		}
		if !h.m.openChanged.Load() {
			t.Error("not pending after dropped rows")
		}
	})
	t.Run("live lookup", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.synced()
		h.m.openChanged.Store(false)
		h.gh.put(appID, ghItem{number: 9, title: "Newer", pr: true, updated: at(9)})
		if _, ok, err := h.m.Lookup(h.ctx, appRepo, 9); !ok || err != nil {
			t.Fatalf("lookup = %v, %v", ok, err)
		}
		if h.m.openChanged.Load() {
			t.Error("pending after a pull request's lookup")
		}
		h.gh.put(appID, ghItem{number: 10, title: "Newest", updated: at(10)})
		if _, ok, err := h.m.Lookup(h.ctx, appRepo, 10); !ok || err != nil {
			t.Fatalf("lookup = %v, %v", ok, err)
		}
		if !h.m.openChanged.Load() {
			t.Error("not pending after an open issue's lookup")
		}
	})
}
