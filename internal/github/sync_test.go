package github

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const (
	testGuild = 42
	appRepo   = "example-org/app"
	appID     = 5
	issuesURL = "/repos/example-org/app/issues"
)

// liveSettings is a settings source a test changes between runs.
type liveSettings struct{ v atomic.Pointer[Settings] }

func (l *liveSettings) Current() Settings { return *l.v.Load() }
func (l *liveSettings) set(s Settings)    { l.v.Store(&s) }

// syncHarness is the module on a test database with the fake GitHub and a hand-moved clock.
type syncHarness struct {
	t    *testing.T
	m    *Module
	gh   *ghFake
	c    *githubapi.Client
	clk  *clocktest.Clock
	set  *liveSettings
	cat  *fakeCatalog
	pool *pgxpool.Pool
	ctx  context.Context //nolint:containedctx // the test's, for the helpers
}

// t0 is when the fake's items were updated, well before the test clock.
var t0 = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // a test constant time

func at(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }

// newSyncHarness is a module syncing example-org/app (GitHub ID 5, form field "Extension
// name"), two items a page, at most 500 pages.
func newSyncHarness(t *testing.T) *syncHarness {
	t.Helper()
	gh, c, clk := newGHFake(t)
	h := &syncHarness{t: t, gh: gh, c: c, clk: clk, set: &liveSettings{}, cat: &fakeCatalog{}, ctx: t.Context()}
	s := DefaultSettings()
	s.Repositories = []Repository{{Repo: appRepo, Match: MatchOn, FormFields: "Extension name"}}
	h.set.set(s)
	gh.add(appID, "example-org/app")
	h.pool = testdb.Pool(t)
	h.m = h.newModule()
	return h
}

func (h *syncHarness) newModule() *Module {
	m := New(Deps{
		Settings: h.set, Pool: h.pool, GuildID: testGuild, Client: h.c, Token: "tok", Catalog: h.cat, Issues: extissues.New(),
		Would: &shadowlogtest.Log{}, Now: h.clk.Now, Log: slog.New(slog.DiscardHandler),
	})
	m.perPage, m.minPerPage = 2, 1
	return m
}

// restart builds a new module on the same database, as a restart of the bot does.
func (h *syncHarness) restart() { h.m = h.newModule() }

// run moves the clock by d, then runs the job once.
func (h *syncHarness) run(d time.Duration) {
	h.t.Helper()
	h.clk.Advance(d)
	if err := h.m.sync(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

func (h *syncHarness) row(repo string) repoRow {
	h.t.Helper()
	rows, err := listRepos(h.ctx, h.m.pool, testGuild)
	if err != nil {
		h.t.Fatal(err)
	}
	for i := range rows {
		if rows[i].Repo == repo {
			return rows[i]
		}
	}
	h.t.Fatalf("no row for %s", repo)
	return repoRow{}
}

// ref is item number of repo as replies show it.
func (h *syncHarness) ref(repo string, number int) (Ref, bool, error) {
	h.t.Helper()
	r := h.row(repo)
	return getRef(h.ctx, h.m.pool, testGuild, &r, number)
}

func (h *syncHarness) count(sql string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.m.pool.QueryRow(h.ctx, sql, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *syncHarness) items(repo string) int {
	h.t.Helper()
	return h.count(`SELECT count(*) FROM github_items WHERE repo = $1`, repo)
}

// numbers are repo's stored item numbers, in order.
func (h *syncHarness) numbers(repo string) []int {
	h.t.Helper()
	rows, err := h.m.pool.Query(h.ctx, `SELECT number FROM github_items WHERE repo = $1 ORDER BY number`, repo)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *syncHarness) str(sql string, args ...any) string {
	h.t.Helper()
	var s string
	if err := h.m.pool.QueryRow(h.ctx, sql, args...).Scan(&s); err != nil {
		h.t.Fatal(err)
	}
	return s
}

// versions are the row versions of every github table row: unchanged when nothing was written.
func (h *syncHarness) versions() string {
	h.t.Helper()
	return h.str(`SELECT coalesce((SELECT string_agg(xmin::text, ',' ORDER BY repo) FROM github_repos), '') || ';' ||
		coalesce((SELECT string_agg(xmin::text, ',' ORDER BY repo, number) FROM github_items), '')`)
}

// requestsSince are the fake's requests after the first n, as path?query.
func (h *syncHarness) requestsSince(n int) []string {
	reqs := h.gh.requests()[n:]
	out := make([]string, 0, len(reqs))
	for _, u := range reqs {
		out = append(out, u.RequestURI())
	}
	return out
}

// stopAfter cuts every later run's budget during the (n+1)-th issues list request from now:
// that request is never answered.
func (h *syncHarness) stopAfter(n int) {
	var cancel atomic.Pointer[context.CancelFunc]
	h.m.budget = func(ctx context.Context) (context.Context, context.CancelFunc) {
		c, cl := context.WithCancel(ctx)
		cancel.Store(&cl)
		return c, cl
	}
	var seen atomic.Int32
	h.gh.mu.Lock()
	h.gh.hook = func(_ http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/issues") || seen.Add(1) != int32(n+1) {
			return false
		}
		(*cancel.Load())()
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
		return true
	}
	h.gh.mu.Unlock()
}

// seven are items 1 to 7, updated a minute apart, item 7 last.
func seven() []ghItem {
	out := make([]ghItem, 7)
	for i := range out {
		out[i] = ghItem{number: i + 1, title: "Issue " + string(rune('A'+i)), updated: at(i + 1)}
	}
	return out
}

func TestSyncBackfillAcrossRuns(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.stopAfter(2)
	h.run(0)
	r := h.row(appRepo)
	if r.State != stateOK || r.RepoID != appID || r.FullName != "example-org/app" || r.CheckedAt == nil {
		t.Errorf("row after the check = %+v", r)
	}
	if r.Cursor == "" || r.Pages != 2 || r.Since == nil || !r.Since.Equal(at(7)) || h.items(appRepo) != 4 {
		t.Fatalf("after run 1: cursor %q, pages %d, since %v, %d items", r.Cursor, r.Pages, r.Since, h.items(appRepo))
	}
	if !strings.Contains(r.Cursor, "/repositories/5/issues?") || !strings.Contains(r.Cursor, "page=3") {
		t.Errorf("cursor = %q, want the ID-based third page", r.Cursor)
	}
	// The next run carries on from the cursor, not from the first page, and makes no check.
	n := len(h.gh.requests())
	h.run(syncEvery)
	reqs := h.requestsSince(n)
	if len(reqs) < 2 || !strings.Contains(reqs[0], "page=3") || strings.HasPrefix(reqs[0], "/repos/example-org/app?") {
		t.Errorf("run 2 requests = %v", reqs)
	}
	r = h.row(appRepo)
	if r.Cursor != "" || r.Pages != 4 || r.Capped || !r.Since.Equal(at(7)) {
		t.Errorf("after run 2: %+v", r)
	}
	if got := h.numbers(appRepo); !slices.Equal(got, []int{1, 2, 3, 4, 5, 6, 7}) {
		t.Errorf("items = %v", got)
	}
}

func TestSyncBackfillCap(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.m.maxPages = 3
	h.gh.put(appID, seven()...)
	h.run(0)
	r := h.row(appRepo)
	if r.Cursor != "" || r.Pages != 3 || !r.Capped || !r.Since.Equal(at(7)) {
		t.Errorf("row = %+v", r)
	}
	// The newest six; the oldest is left out.
	if got := h.numbers(appRepo); !slices.Equal(got, []int{2, 3, 4, 5, 6, 7}) {
		t.Errorf("items = %v", got)
	}
	// Done: the next run polls from since rather than backfilling on, then the first open resync
	// lists the open items, the one left out included.
	n := len(h.gh.requests())
	h.run(syncEvery)
	reqs := h.requestsSince(n)
	if len(reqs) == 0 || !strings.Contains(reqs[0], "direction=asc") || !strings.Contains(reqs[0], "since=2026-11-01T00%3A07%3A00Z") {
		t.Errorf("requests after the cap = %v", reqs)
	}
	for _, u := range reqs[1:] {
		if !strings.Contains(u, "state=open") || strings.Contains(u, "direction=desc") {
			t.Errorf("request after the cap = %s, want the open resync", u)
		}
	}
	if got := h.numbers(appRepo); !slices.Equal(got, []int{1, 2, 3, 4, 5, 6, 7}) {
		t.Errorf("items after the resync = %v", got)
	}
}

func TestSyncEmptyRepository(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.run(0)
	if r := h.row(appRepo); r.Since == nil || !r.Since.Equal(time.Unix(0, 0)) || r.Cursor != "" {
		t.Fatalf("row = %+v", r)
	}
	h.gh.put(appID, ghItem{number: 1, title: "First", updated: at(1)})
	h.run(pollEvery)
	if got := h.numbers(appRepo); !slices.Equal(got, []int{1}) {
		t.Errorf("items = %v", got)
	}
}

func TestSyncIncrementalNotModified(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	// The first poll lists the boundary item again; since stays, so its page's ETag is kept.
	h.run(syncEvery)
	if r := h.row(appRepo); r.ETag == "" || !r.Since.Equal(at(7)) {
		t.Fatalf("row after the first poll = %+v", r)
	}
	// Not due before 2 minutes.
	n := len(h.gh.requests())
	h.run(syncEvery)
	if reqs := h.requestsSince(n); len(reqs) != 0 {
		t.Errorf("polled before 2 minutes: %v", reqs)
	}
	before := h.versions()
	h.run(pollEvery)
	if reqs := h.requestsSince(n); len(reqs) != 1 {
		t.Fatalf("requests = %v", reqs)
	}
	if got := h.versions(); got != before {
		t.Errorf("a 304 wrote rows: %s, then %s", before, got)
	}
}

func TestSyncKeysetPaging(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.run(syncEvery)
	// Five newer items, each a minute apart: full pages ask again with the new since.
	for i := 8; i <= 12; i++ {
		h.gh.put(appID, ghItem{number: i, title: "New", updated: at(i)})
	}
	n := len(h.gh.requests())
	h.run(pollEvery)
	reqs := h.gh.requests()[n:]
	sinces := make([]string, 0, len(reqs))
	for _, u := range reqs {
		sinces = append(sinces, u.Query().Get("since"))
		if u.Query().Get("page") != "" {
			t.Errorf("followed a next link without equal timestamps: %s", u)
		}
	}
	want := []string{
		"2026-11-01T00:07:00Z", "2026-11-01T00:08:00Z", "2026-11-01T00:09:00Z", "2026-11-01T00:10:00Z",
		"2026-11-01T00:11:00Z", "2026-11-01T00:12:00Z",
	}
	if !slices.Equal(sinces, want) {
		t.Errorf("sinces = %v, want %v", sinces, want)
	}
	// The poll ends on the short page: item 12 alone at since 00:12.
	if r := h.row(appRepo); !r.Since.Equal(at(12)) || h.items(appRepo) != 12 {
		t.Errorf("since %v, %d items", r.Since, h.items(appRepo))
	}
}

func TestSyncEqualTimestamps(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.run(syncEvery)
	// Five items of one updated_at, then one later: a full page ending on the since it was asked
	// with follows rel="next" instead of asking again, until a page ends later.
	for i := 8; i <= 12; i++ {
		h.gh.put(appID, ghItem{number: i, title: "Burst", updated: at(20)})
	}
	h.gh.put(appID, ghItem{number: 13, title: "After", updated: at(30)})
	n := len(h.gh.requests())
	h.run(pollEvery)
	reqs := h.requestsSince(n)
	type req struct{ since, page string }
	got := make([]req, 0, len(reqs))
	for _, u := range h.gh.requests()[n:] {
		got = append(got, req{u.Query().Get("since"), u.Query().Get("page")})
	}
	burst, after := "2026-11-01T00:20:00Z", "2026-11-01T00:30:00Z"
	want := []req{
		{"2026-11-01T00:07:00Z", ""}, // item 7, item 8: full, ends later
		{burst, ""},                  // items 8, 9: full, ends on since
		{burst, "2"},                 // items 10, 11
		{burst, "3"},                 // items 12, 13: full, ends later
		{after, ""},                  // item 13 alone: short, the poll ends
	}
	if !slices.Equal(got, want) {
		t.Errorf("requests = %v (%v), want %v", got, reqs, want)
	}
	if r := h.row(appRepo); !r.Since.Equal(at(30)) || h.items(appRepo) != 13 {
		t.Errorf("since %v, %d items", r.Since, h.items(appRepo))
	}
	// Followed pages are on the ID path.
	if !strings.HasPrefix(reqs[2], "/repositories/5/issues?") {
		t.Errorf("next page request = %s", reqs[2])
	}
}

func TestSyncBodyEditReparsed(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, ghItem{number: 1, title: "Broken", body: "### Extension name\n\nExample Scans\n\n### Version\n\n1", updated: at(1)})
	h.run(0)
	form := func() string { return h.str(`SELECT form_value FROM github_items WHERE number = 1`) }
	if got := form(); got != "Example Scans" {
		t.Errorf("form_value = %q", got)
	}
	h.gh.put(appID, ghItem{number: 1, title: "Broken", body: "### Extension name\r\n\r\nOther Scans", updated: at(2)})
	h.run(pollEvery)
	if got := form(); got != "Other Scans" {
		t.Errorf("form_value after the edit = %q", got)
	}
}

func TestSyncPrivate(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.gh.edit(appID, func(r *ghRepo) { r.private = true })
	// The poll's 404 asks for the check, which finds the repository private.
	h.run(pollEvery)
	r := h.row(appRepo)
	if r.State != statePrivate || r.Since != nil || r.Cursor != "" || h.items(appRepo) != 0 {
		t.Errorf("row = %+v, %d items", r, h.items(appRepo))
	}
	if got := h.m.Health(h.ctx); got.Worst() != core.StateDegraded || healthtest.Problems(&got) != "example-org/app: Private. Not read" {
		t.Errorf("health = %+v", got)
	}
	// Public again: the hourly check finds it, and the backfill starts over.
	h.gh.edit(appID, func(r *ghRepo) { r.private = false })
	h.run(30 * time.Minute)
	if h.row(appRepo).State != statePrivate {
		t.Errorf("checked again before an hour")
	}
	h.run(31 * time.Minute)
	if r := h.row(appRepo); r.State != stateOK || h.items(appRepo) != 7 {
		t.Errorf("after going public: %+v, %d items", r, h.items(appRepo))
	}
}

func TestSyncNotFound(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.gh.remove(appID)
	h.run(pollEvery)
	r := h.row(appRepo)
	if r.State != stateNotFound || r.StateSince == nil || h.items(appRepo) != 7 || r.Since == nil {
		t.Fatalf("row = %+v, %d items", r, h.items(appRepo))
	}
	since := *r.StateSince
	// Kept, not used.
	if _, ok, err := h.ref(appRepo, 1); err != nil || ok {
		t.Errorf("ref in not_found = %v, %v", ok, err)
	}
	if got := h.m.Health(h.ctx); healthtest.Problems(&got) != "example-org/app: Not found. Check the name" {
		t.Errorf("health = %+v", got)
	}
	// Checked hourly; the state keeps its start.
	n := len(h.gh.requests())
	h.run(time.Hour)
	if reqs := h.requestsSince(n); len(reqs) != 1 || reqs[0] != "/repos/example-org/app" {
		t.Errorf("hourly check = %v", reqs)
	}
	if r := h.row(appRepo); !r.StateSince.Equal(since) {
		t.Errorf("state_since moved: %v", r.StateSince)
	}
	// After 7 days in the state, the rows and the sync progress go.
	h.run(keepFor - time.Hour - time.Minute)
	if h.items(appRepo) != 7 {
		t.Errorf("deleted before 7 days")
	}
	h.run(2 * time.Minute)
	if r := h.row(appRepo); h.items(appRepo) != 0 || r.Since != nil || r.State != stateNotFound {
		t.Errorf("after 7 days: %+v, %d items", r, h.items(appRepo))
	}
}

func TestSyncIssuesDisabled(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.gh.edit(appID, func(r *ghRepo) { r.issuesOff = true })
	h.run(pollEvery)
	r := h.row(appRepo)
	if r.State != stateIssuesDisabled || h.items(appRepo) != 7 || r.Failures != 0 {
		t.Fatalf("row = %+v", r)
	}
	since := *r.StateSince
	if _, ok, _ := h.ref(appRepo, 1); ok {
		t.Errorf("rows used while issues are disabled")
	}
	// Nothing until the hourly check, then the check and one list, which keep the state.
	n := len(h.gh.requests())
	h.run(pollEvery)
	if reqs := h.requestsSince(n); len(reqs) != 0 {
		t.Errorf("requests before the hourly check: %v", reqs)
	}
	h.run(time.Hour)
	if reqs := h.requestsSince(n); len(reqs) != 2 {
		t.Errorf("hourly requests = %v", reqs)
	}
	if r := h.row(appRepo); r.State != stateIssuesDisabled || !r.StateSince.Equal(since) {
		t.Errorf("after the hourly check: %+v", r)
	}
	h.run(keepFor)
	if r := h.row(appRepo); h.items(appRepo) != 0 || r.Since != nil {
		t.Errorf("after 7 days: %+v, %d items", r, h.items(appRepo))
	}
	// Back on: a new backfill.
	h.gh.edit(appID, func(r *ghRepo) { r.issuesOff = false })
	h.run(time.Hour)
	if r := h.row(appRepo); r.State != stateOK || h.items(appRepo) != 7 {
		t.Errorf("after issues back: %+v, %d items", r, h.items(appRepo))
	}
}

func TestSyncRecoveryResumesFromSince(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.gh.edit(appID, func(r *ghRepo) { r.issuesOff = true })
	h.run(pollEvery)
	if h.row(appRepo).State != stateIssuesDisabled {
		t.Fatal("not issues_disabled")
	}
	h.run(3 * 24 * time.Hour)
	h.gh.edit(appID, func(r *ghRepo) { r.issuesOff = false })
	h.gh.put(appID, ghItem{number: 8, title: "Meanwhile", updated: at(8)})
	n := len(h.gh.requests())
	h.run(time.Hour)
	for _, u := range h.gh.requests()[n:] {
		if u.Query().Get("direction") == "desc" {
			t.Errorf("backfilled again: %s", u)
		}
	}
	if r := h.row(appRepo); r.State != stateOK || !r.Since.Equal(at(8)) || h.items(appRepo) != 8 {
		t.Errorf("after recovery: %+v, %d items", r, h.items(appRepo))
	}
	if _, ok, _ := h.ref(appRepo, 1); !ok {
		t.Errorf("rows not used after recovery")
	}
}

func TestSyncRenamed(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, ghItem{number: 1, title: "Issue", updated: at(1)}, ghItem{number: 2, title: "PR", pr: true, updated: at(2)})
	h.run(0)
	ref, ok, err := h.ref(appRepo, 2)
	if err != nil || !ok || ref.Repo != "example-org/app" || ref.Item.URL != "https://github.com/example-org/app/pull/2" {
		t.Errorf("ref before the rename = %+v, %v, %v", ref, ok, err)
	}
	h.gh.rename(appID, "Example-Org/App-Two")
	h.gh.put(appID, ghItem{number: 3, title: "After", updated: at(3)})
	// The poll lists by the stored ID, so it goes on before the daily check notices.
	h.run(pollEvery)
	if r := h.row(appRepo); r.State != stateOK || h.items(appRepo) != 3 {
		t.Errorf("after the rename: %+v, %d items", r, h.items(appRepo))
	}
	h.run(checkEvery)
	r := h.row(appRepo)
	if r.State != stateRenamed || r.FullName != "Example-Org/App-Two" || r.RepoID != appID {
		t.Fatalf("after the check: %+v", r)
	}
	if got := h.m.Health(h.ctx); got.Worst() != core.StateDegraded || healthtest.Problems(&got) != "example-org/app: Renamed to Example-Org/App-Two. Update the setting" {
		t.Errorf("health = %+v", got)
	}
	// Syncing goes on by ID; links and names come from the stored full_name.
	h.gh.put(appID, ghItem{number: 4, title: "Later", updated: at(4)})
	h.run(pollEvery)
	if h.items(appRepo) != 4 {
		t.Errorf("%d items after the rename", h.items(appRepo))
	}
	for _, tt := range []struct {
		number int
		url    string
	}{{1, "https://github.com/Example-Org/App-Two/issues/1"}, {2, "https://github.com/Example-Org/App-Two/pull/2"}} {
		ref, ok, err := h.ref(appRepo, tt.number)
		if err != nil || !ok || ref.Repo != "Example-Org/App-Two" || ref.Item.URL != tt.url {
			t.Errorf("ref #%d = %+v, %v, %v", tt.number, ref, ok, err)
		}
	}
}

func TestSyncMoved(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	// Configured under a name that redirects before any ID is stored: not followed.
	h.gh.add(7, "example-org/new")
	h.gh.mu.Lock()
	h.gh.moved["example-org/old"] = 7
	h.gh.mu.Unlock()
	s := h.set.Current()
	s.Repositories = []Repository{{Repo: "example-org/old", Match: MatchOn}}
	h.set.set(s)
	h.run(0)
	if r := h.row("example-org/old"); r.State != stateMoved || r.RepoID != 0 || r.Failures != 0 {
		t.Errorf("row = %+v", r)
	}
	if got := h.m.Health(h.ctx); healthtest.Problems(&got) != "example-org/old: Moved. Enter the new name" {
		t.Errorf("health = %+v", got)
	}
}

func TestSyncRecreated(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.gh.remove(appID)
	h.gh.add(9, "example-org/app")
	h.gh.put(9, ghItem{number: 1, title: "Fresh", updated: at(100)})
	h.run(checkEvery)
	r := h.row(appRepo)
	if r.RepoID != 9 || r.State != stateOK || !r.Since.Equal(at(100)) {
		t.Errorf("row = %+v", r)
	}
	if got := h.numbers(appRepo); !slices.Equal(got, []int{1}) {
		t.Errorf("items = %v", got)
	}
	if got := h.str(`SELECT title FROM github_items WHERE number = 1`); got != "Fresh" {
		t.Errorf("title = %q", got)
	}
}

func TestSyncRemovedRepository(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.add(6, "example-org/extensions")
	h.gh.put(6, ghItem{number: 1, title: "Ext", updated: at(1)})
	h.gh.put(appID, seven()...)
	s := h.set.Current()
	s.Repositories = append(s.Repositories, Repository{Repo: "example-org/extensions", Match: MatchOff})
	h.set.set(s)
	h.run(0)
	if h.items("example-org/extensions") != 1 || h.items(appRepo) != 7 {
		t.Fatalf("items %d, %d", h.items("example-org/extensions"), h.items(appRepo))
	}
	if _, err := h.m.pool.Exec(h.ctx, `INSERT INTO github_hint_threads (guild_id, thread_id, pkg, hinted_at, message_id, repo)
		VALUES ($1, 1, 'org.example.a', now(), 2, $2)`, testGuild, appRepo); err != nil {
		t.Fatal(err)
	}
	s.Repositories = s.Repositories[1:]
	h.set.set(s)
	h.run(syncEvery)
	if n := h.count(`SELECT count(*) FROM github_repos WHERE repo = $1`, appRepo); n != 0 || h.items(appRepo) != 0 {
		t.Errorf("removed repository kept: %d rows, %d items", n, h.items(appRepo))
	}
	if n := h.count(`SELECT count(*) FROM github_hint_threads`); n != 0 {
		t.Errorf("%d hint rows kept", n)
	}
	if ref, ok, err := h.ref("example-org/extensions", 1); err != nil || !ok || ref.Item.Title != "Ext" {
		t.Errorf("the other repository's item = %+v, %v, %v", ref, ok, err)
	}
}

func TestSyncBackoffAcrossRestart(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.setFail("/repos/example-org/app", 503)
	h.run(0)
	r := h.row(appRepo)
	if r.Failures != 1 || r.LastError != "HTTP 503" || r.NextAt == nil {
		t.Fatalf("row = %+v", r)
	}
	if d := r.NextAt.Sub(h.clk.Now()); d < 108*time.Second || d > 132*time.Second {
		t.Errorf("first backoff %v, want 2 min ± 10 %%", d)
	}
	next := *r.NextAt
	h.restart()
	n := len(h.gh.requests())
	h.run(time.Minute)
	if reqs := h.requestsSince(n); len(reqs) != 0 {
		t.Errorf("requested during the backoff after a restart: %v", reqs)
	}
	h.run(next.Sub(h.clk.Now()) + time.Second)
	if r := h.row(appRepo); r.Failures != 2 {
		t.Errorf("failures = %d", r.Failures)
	} else if d := r.NextAt.Sub(h.clk.Now()); d < 216*time.Second || d > 264*time.Second {
		t.Errorf("second backoff %v, want 4 min ± 10 %%", d)
	}
	h.gh.setFail("/repos/example-org/app", 0)
	h.run(5 * time.Minute)
	if r := h.row(appRepo); r.Failures != 0 || r.LastError != "" || r.NextAt != nil || r.State != stateOK {
		t.Errorf("after recovery: %+v", r)
	}
}

// TestSyncAlwaysRefused: a repository GitHub always refuses with a limit that names no time backs off and
// shows in health, and the other one syncs all the same, whichever comes first.
func TestSyncAlwaysRefused(t *testing.T) {
	t.Parallel()
	const refusedID, refusedRepo = 6, "example-org/refused"
	for _, refusedFirst := range []bool{true, false} {
		h := newSyncHarness(t)
		h.gh.add(refusedID, refusedRepo)
		h.gh.put(appID, seven()...)
		h.gh.setFail("/repos/"+refusedRepo, http.StatusTooManyRequests)
		s := h.set.Current()
		s.Repositories = append(slices.Clone(s.Repositories), Repository{Repo: refusedRepo, Match: MatchOn})
		if refusedFirst {
			slices.Reverse(s.Repositories)
		}
		h.set.set(s)
		for range 60 { // an hour of runs
			h.run(time.Minute)
		}
		if r := h.row(appRepo); h.items(appRepo) != 7 || r.Failures != 0 || r.NextAt != nil {
			t.Errorf("refused first %v: %d items, row %+v", refusedFirst, h.items(appRepo), r)
		}
		if r := h.row(refusedRepo); r.LastError != "HTTP 429" || r.NextAt == nil || r.Failures < 4 {
			t.Errorf("refused first %v: refused row %+v", refusedFirst, r)
		}
		refused := 0
		for _, u := range h.gh.requests() {
			if u.Path == "/repos/"+refusedRepo {
				refused++
			}
		}
		if refused > 6 { // after 2, 4, 8, 16 and 32 minutes, not each run
			t.Errorf("refused first %v: asked %d times in an hour", refusedFirst, refused)
		}
		if got := h.m.Health(h.ctx); got.Worst() == core.StateOK {
			t.Errorf("refused first %v: health = %s", refusedFirst, healthtest.Text(&got))
		}
	}
}

func TestSyncHintPurge(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.run(0)
	now := h.clk.Now()
	for i, d := range []time.Duration{91 * 24 * time.Hour, 89 * 24 * time.Hour} {
		if _, err := h.m.pool.Exec(h.ctx, `INSERT INTO github_hint_threads (guild_id, thread_id, pkg, hinted_at, message_id, repo)
			VALUES ($1, $2, 'p', $3, 1, $4)`, testGuild, i+1, now.Add(-d), appRepo); err != nil {
			t.Fatal(err)
		}
	}
	h.run(purgeEvery)
	if n := h.count(`SELECT count(*) FROM github_hint_threads`); n != 1 {
		t.Errorf("%d hint rows, want the recent one", n)
	}
}

func TestSyncHealth(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	if got := h.m.Health(h.ctx); got.Worst() != core.StateOK || healthtest.Figure(&got, "Last sync") != "never" {
		t.Errorf("health before the first run = %+v", got)
	}
	h.run(0)
	h.run(syncEvery)
	got := h.m.Health(h.ctx)
	synced := h.clk.Now().UTC().Format(time.RFC3339)
	if healthtest.Problems(&got) != "" || healthtest.Figure(&got, "Issues and PRs") != "7" || healthtest.Figure(&got, "Last sync") != synced {
		t.Errorf("health = %s, want 7 items synced at %s", healthtest.Text(&got), synced)
	}
}

func TestReposHealth(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	in := func(d time.Duration) *time.Time { t := now.Add(d); return &t }
	confs := []Repository{{Repo: "example-org/app"}}
	tests := []struct {
		name   string
		row    repoRow
		polled time.Time
		rate   *githubapi.Rate
		state  core.State
		detail string
		group  string
	}{
		{
			"ok",
			repoRow{Repo: "example-org/app", FullName: "Example-Org/App", RepoID: 1, CheckedAt: ago(time.Hour)},
			now.Add(-3 * time.Minute), nil, core.StateOK, "", "ok. Issues and PRs: 3, Last sync: 2026-12-12T11:57:00Z",
		},
		{
			"backfilling",
			repoRow{Repo: "example-org/app", RepoID: 1, CheckedAt: ago(0), Since: ago(0), Cursor: "x", Pages: 4},
			time.Time{},
			nil, core.StateOK, "", "ok. Issues and PRs: 3, Last sync: never, First read page: 5",
		},
		{
			"capped",
			repoRow{Repo: "example-org/app", RepoID: 1, CheckedAt: ago(0), Since: ago(0), Capped: true},
			time.Time{},
			nil, core.StateOK, "", "ok. Issues and PRs: 3, Last sync: never, First read: Cut short: too many issues",
		},
		{
			"one 503",
			repoRow{Repo: "example-org/app", Failures: 1, LastError: "HTTP 503", NextAt: in(2 * time.Minute)},
			time.Time{},
			nil, core.StateOK, "",
			"degraded. Issues and PRs: 3, Last sync: never, Error: Server error (HTTP 503), Failures in a row: 1, Next try: 2026-12-12T12:02:00Z",
		},
		{
			"three 503s",
			repoRow{Repo: "example-org/app", RepoID: 1, CheckedAt: ago(0), Failures: 3, LastError: "HTTP 503", NextAt: in(8 * time.Minute)},
			time.Time{},
			nil, core.StateDegraded, "example-org/app: Server error (HTTP 503)",
			"degraded. Issues and PRs: 3, Last sync: never, Error: Server error (HTTP 503), Failures in a row: 3, Next try: 2026-12-12T12:08:00Z",
		},
		{
			"a 403",
			repoRow{Repo: "example-org/app", RepoID: 1, CheckedAt: ago(0), Failures: 1, LastError: "HTTP 403"},
			time.Time{},
			nil, core.StateDegraded, "example-org/app: Access refused (HTTP 403)",
			"degraded. Issues and PRs: 3, Last sync: never, Error: Access refused (HTTP 403), Failures in a row: 1, Next try: never",
		},
		{
			"issues disabled",
			repoRow{Repo: "example-org/app", RepoID: 1, CheckedAt: ago(0), State: stateIssuesDisabled},
			time.Time{},
			nil, core.StateDegraded, "example-org/app: Issues are off on GitHub", "degraded. Issues and PRs: 3, Last sync: never",
		},
		{
			"rate limit",
			repoRow{Repo: "example-org/app", RepoID: 1, CheckedAt: ago(0)},
			time.Time{},
			&githubapi.Rate{Limit: 5000, Remaining: 4210, Reset: now.Add(12 * time.Minute)}, core.StateOK, "", "ok. Issues and PRs: 3, Last sync: never",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.row.State == "" {
				tt.row.State = stateOK
			}
			var got core.Health
			reposHealth(&got, confs, &indexState{
				rows: []repoRow{tt.row}, counts: map[string]int{"example-org/app": 3},
				polled: map[string]time.Time{"example-org/app": tt.polled}, rate: tt.rate,
			}, now)
			if got.Worst() != tt.state || healthtest.Problems(&got) != tt.detail {
				t.Errorf("health = %s", healthtest.Text(&got))
			}
			if g := groupText(&got.Groups[len(got.Groups)-1]); g != tt.group {
				t.Errorf("group = %q, want %q", g, tt.group)
			}
			if tt.rate != nil && (healthtest.Figure(&got, "Calls left") != "4210/5000" || healthtest.Figure(&got, "Limit resets") != "2026-12-12T12:12:00Z") {
				t.Errorf("rate = %s", healthtest.Text(&got))
			}
		})
	}
}

// groupText is g on one line: its state and its figures.
func groupText(g *core.Group) string {
	figures := make([]string, len(g.Figures))
	for i, f := range g.Figures {
		figures[i] = f.Label.English() + ": " + healthtest.Value(f.Value)
	}
	return g.State.String() + ". " + strings.Join(figures, ", ")
}

func TestJobs(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	if jobs := New(Deps{
		Settings: core.Fixed(validSettings()), GuildID: testGuild, Issues: extissues.New(), Would: &shadowlogtest.Log{},
		Now: time.Now, Log: log,
	}).Jobs(); len(jobs) != 0 {
		t.Errorf("jobs without a token = %v", jobs)
	}
	if jobs := New(Deps{
		Settings: core.Fixed(validSettings()), GuildID: testGuild, Token: "tok", Issues: extissues.New(),
		Would: &shadowlogtest.Log{}, Now: time.Now, Log: log,
	}).Jobs(); len(jobs) != 2 || jobs[0].Name != "sync" || jobs[1].Name != "actions" {
		t.Errorf("jobs with a token = %v", jobs)
	}
	jobs := New(Deps{
		Settings: core.Fixed(validSettings()), GuildID: testGuild, Token: "tok", Catalog: &fakeCatalog{},
		Issues: extissues.New(), Would: &shadowlogtest.Log{}, Now: time.Now, Log: log,
	}).Jobs()
	if len(jobs) != 4 || jobs[0].Name != "sync" || jobs[1].Name != "actions" || jobs[2].Name != "catalog" || jobs[3].Name != "fixes" {
		t.Errorf("jobs with a token and a catalog = %v", jobs)
	}
}

// setHook installs fn as the fake's hook.
func (h *syncHarness) setHook(fn func(w http.ResponseWriter, r *http.Request) bool) {
	h.gh.mu.Lock()
	defer h.gh.mu.Unlock()
	h.gh.hook = fn
}

func TestSyncCursorAcrossRestart(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.stopAfter(2)
	h.run(0)
	if r := h.row(appRepo); r.Cursor == "" || r.Pages != 2 {
		t.Fatalf("row = %+v", r)
	}
	h.restart()
	n := len(h.gh.requests())
	h.run(syncEvery)
	if reqs := h.requestsSince(n); len(reqs) == 0 || !strings.Contains(reqs[0], "page=3") {
		t.Errorf("requests after the restart = %v", reqs)
	}
	if r := h.row(appRepo); r.Cursor != "" || r.Pages != 4 || r.Capped || h.items(appRepo) != 7 {
		t.Errorf("row = %+v, %d items", r, h.items(appRepo))
	}
}

// A cursor an older version stored by name still ends in a complete index.
func TestSyncCursorByName(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.stopAfter(2)
	h.run(0)
	if _, err := h.m.pool.Exec(h.ctx, `UPDATE github_repos SET backfill_cursor = replace(backfill_cursor, '/repositories/5/', '/repos/example-org/app/')`); err != nil {
		t.Fatal(err)
	}
	h.restart()
	if r := h.row(appRepo); !strings.Contains(r.Cursor, "/repos/example-org/app/issues?") {
		t.Fatalf("cursor = %q", r.Cursor)
	}
	h.run(syncEvery)
	if r := h.row(appRepo); r.Cursor != "" || r.Capped || r.Restarted || r.Failures != 0 || !r.Since.Equal(at(7)) || h.items(appRepo) != 7 {
		t.Errorf("row = %+v, %d items", r, h.items(appRepo))
	}
}

// TestSyncRequests: every request of a repository's first runs, and none in a run with nothing due.
func TestSyncRequests(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()[:3]...)
	list := func(q string) string { return "/repositories/5/issues?" + q }
	const (
		newest = "direction=desc&per_page=2&sort=updated&state=all"
		since  = "direction=asc&per_page=2&since=2026-11-01T00%3A03%3A00Z&sort=updated&state=all"
	)
	for _, tt := range []struct {
		name string
		wait time.Duration
		want []string
		// unchanged is how many of them GitHub answers 304, which its limit doesn't count.
		unchanged int
	}{
		{"check and backfill", 0, []string{"/repos/example-org/app", list(newest), list("direction=desc&page=2&per_page=2&sort=updated&state=all")}, 0},
		{"poll and open resync", syncEvery, []string{list(since), list("per_page=2&state=open"), list("page=2&per_page=2&state=open")}, 0},
		{"nothing due", syncEvery, nil, 0},
		{"poll", pollEvery, []string{list(since)}, 1},
		{"daily check", checkEvery, []string{"/repos/example-org/app", list(since)}, 1},
	} {
		n := len(h.gh.requests())
		h.gh.edit(appID, func(*ghRepo) { h.gh.unchanged = 0 })
		h.run(tt.wait)
		if got := h.requestsSince(n); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
		h.gh.edit(appID, func(*ghRepo) {
			if h.gh.unchanged != tt.unchanged {
				t.Errorf("%s: %d answered 304, want %d", tt.name, h.gh.unchanged, tt.unchanged)
			}
		})
	}
}

func TestSyncExactlyMaxPages(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.m.maxPages = 4
	h.gh.put(appID, seven()...)
	h.run(0)
	if r := h.row(appRepo); r.Pages != 4 || r.Capped || r.Cursor != "" || h.items(appRepo) != 7 {
		t.Errorf("row = %+v, %d items", r, h.items(appRepo))
	}
}

// A burst of one updated_at longer than a page leaves no ETag that a later 304 could answer,
// so items updated after it are still found.
func TestSyncBurstThenLater(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.run(syncEvery)
	for i := 8; i <= 10; i++ {
		h.gh.put(appID, ghItem{number: i, title: "Burst", updated: at(20)})
	}
	h.run(pollEvery)
	if r := h.row(appRepo); !r.Since.Equal(at(20)) || r.ETag != "" || h.items(appRepo) != 10 {
		t.Fatalf("after the burst: %+v, %d items", r, h.items(appRepo))
	}
	h.run(pollEvery)
	h.gh.put(appID, ghItem{number: 11, title: "Later", updated: at(30)})
	h.run(pollEvery)
	if got := h.numbers(appRepo); len(got) != 11 {
		t.Errorf("items = %v", got)
	}
	if r := h.row(appRepo); !r.Since.Equal(at(30)) {
		t.Errorf("since = %v", r.Since)
	}
}

// A full page ending on the since it was asked with and no rel="next" ends the poll rather than
// asking the same URL again.
func TestSyncFullPageOnSinceWithoutNext(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.run(syncEvery)
	h.gh.put(appID, ghItem{number: 8, title: "Same second", updated: at(7)})
	n := len(h.gh.requests())
	h.run(pollEvery)
	if reqs := h.requestsSince(n); len(reqs) != 1 {
		t.Errorf("requests = %v, want one", reqs)
	}
	if r := h.row(appRepo); !r.Since.Equal(at(7)) || r.ETag != "" || h.items(appRepo) != 8 {
		t.Errorf("row = %+v, %d items", r, h.items(appRepo))
	}
}

// refuseCursors answers 422 to issues requests with a page parameter, at most limit times.
func (h *syncHarness) refuseCursors(limit int32) *atomic.Int32 {
	var refused atomic.Int32
	h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("page") == "" || refused.Load() >= limit {
			return false
		}
		refused.Add(1)
		w.WriteHeader(http.StatusUnprocessableEntity)
		return true
	})
	return &refused
}

func TestSyncRefusedCursor(t *testing.T) {
	t.Parallel()
	t.Run("restarted once, then complete", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.gh.put(appID, seven()...)
		h.stopAfter(1)
		h.run(0)
		if r := h.row(appRepo); r.Cursor == "" || r.Pages != 1 {
			t.Fatalf("row = %+v", r)
		}
		refused := h.refuseCursors(1)
		h.run(syncEvery)
		r := h.row(appRepo)
		if refused.Load() != 1 || r.Restarted || r.Capped || r.Cursor != "" || r.Pages != 4 || r.Failures != 0 ||
			!r.Since.Equal(at(7)) || h.items(appRepo) != 7 {
			t.Errorf("row = %+v, %d items, %d refused", r, h.items(appRepo), refused.Load())
		}
	})
	t.Run("refused twice: ended as capped", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.gh.put(appID, seven()...)
		h.stopAfter(1)
		h.run(0)
		h.refuseCursors(2)
		h.run(syncEvery)
		r := h.row(appRepo)
		// The open resync that follows lists the open items the backfill left out.
		if r.Restarted || !r.Capped || r.Cursor != "" || r.Failures != 0 || !r.Since.Equal(at(7)) || h.items(appRepo) != 7 {
			t.Fatalf("row = %+v, %d items", r, h.items(appRepo))
		}
		// The incremental poll runs.
		h.gh.put(appID, ghItem{number: 8, title: "New", updated: at(8)})
		h.run(pollEvery)
		if got := h.numbers(appRepo); !slices.Contains(got, 8) {
			t.Errorf("items after the poll = %v", got)
		}
	})
	t.Run("next link refused", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.gh.put(appID, seven()...)
		h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasSuffix(r.URL.Path, "/issues") || r.URL.Query().Get("direction") != "desc" {
				return false
			}
			w.Header().Set("Link", `<https://elsewhere.example/repositories/5/issues?page=2>; rel="next"`)
			writeJSON(w, []any{})
			return true
		})
		h.run(0)
		r := h.row(appRepo)
		// Refused on page 1 twice, nothing ever listed: a failure with its backoff, the backfill
		// kept (not capped), its marker kept for the next try.
		if r.Capped || !r.Restarted || r.Since != nil || r.Failures != 1 || r.LastError != githubapi.ErrNext.Error() ||
			r.NextAt == nil || h.items(appRepo) != 0 {
			t.Errorf("row = %+v, %d items", r, h.items(appRepo))
		}
		h.run(r.NextAt.Sub(h.clk.Now()) + time.Second)
		if r := h.row(appRepo); r.Failures != 2 || r.Capped || r.Since != nil {
			t.Errorf("after the backoff: %+v", r)
		}
		// GitHub's links are fine again: the backfill completes and clears the marker.
		h.setHook(nil)
		h.run(10 * time.Minute)
		if r := h.row(appRepo); r.Failures != 0 || r.Restarted || r.Capped || h.items(appRepo) != 7 {
			t.Errorf("after recovery: %+v, %d items", r, h.items(appRepo))
		}
	})
}

// Once the ID is stored, issues are listed by ID: a repository that takes the name between
// checks can't write into the index until the check sees the new ID and starts over.
func TestSyncListsByID(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.gh.rename(appID, "example-org/app-two")
	h.gh.mu.Lock()
	delete(h.gh.moved, "example-org/app")
	h.gh.mu.Unlock()
	h.gh.add(9, "example-org/app")
	h.gh.put(9, ghItem{number: 1, title: "Intruder", updated: at(100)})
	h.run(pollEvery)
	title := func() string { return h.str(`SELECT title FROM github_items WHERE number = 1`) }
	if got := title(); got != "Issue A" {
		t.Errorf("title after the takeover = %q", got)
	}
	for _, u := range h.gh.requests() {
		if strings.HasPrefix(u.Path, "/repos/") && strings.HasSuffix(u.Path, "/issues") {
			t.Errorf("listed by name: %s", u)
		}
	}
	h.run(checkEvery)
	if r := h.row(appRepo); r.RepoID != 9 || title() != "Intruder" || h.items(appRepo) != 1 {
		t.Errorf("after the check: %+v, %d items", r, h.items(appRepo))
	}
}

func TestSyncMovedHidesRows(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.gh.put(appID, seven()...)
	h.run(0)
	h.gh.remove(appID)
	h.gh.add(7, "example-org/elsewhere")
	h.gh.mu.Lock()
	h.gh.moved["example-org/app"] = 7
	h.gh.mu.Unlock()
	h.run(pollEvery)
	if r := h.row(appRepo); r.State != stateMoved || r.RepoID != appID || h.items(appRepo) != 7 {
		t.Fatalf("row = %+v, %d items", r, h.items(appRepo))
	}
	if _, ok, _ := h.ref(appRepo, 1); ok {
		t.Errorf("rows used while moved")
	}
	h.run(keepFor - time.Minute)
	if h.items(appRepo) != 7 {
		t.Errorf("deleted before 7 days")
	}
	h.run(2 * time.Minute)
	if r := h.row(appRepo); h.items(appRepo) != 0 || r.Since != nil {
		t.Errorf("after 7 days: %+v, %d items", r, h.items(appRepo))
	}
}

func TestSyncPageTooLarge(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", 9<<20)
	t.Run("asked again with smaller pages", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.gh.put(appID, ghItem{number: 1, title: "A", body: big, updated: at(1)}, ghItem{number: 2, title: "B", body: big, updated: at(2)})
		h.run(0)
		if r := h.row(appRepo); r.Failures != 0 || r.Cursor != "" || h.items(appRepo) != 2 {
			t.Errorf("row = %+v, %d items", r, h.items(appRepo))
		}
		var sizes []string
		for _, u := range h.gh.requests() {
			if strings.HasSuffix(u.Path, "/issues") {
				sizes = append(sizes, u.Query().Get("per_page"))
			}
		}
		if !slices.Equal(sizes, []string{"2", "1", "1"}) {
			t.Errorf("per_page = %v", sizes)
		}
	})
	t.Run("one item over the cap fails", func(t *testing.T) {
		t.Parallel()
		h := newSyncHarness(t)
		h.gh.put(appID, ghItem{number: 1, title: "A", body: big + big, updated: at(1)})
		h.run(0)
		if r := h.row(appRepo); r.Failures != 1 || r.LastError != githubapi.ErrTooLarge.Error() {
			t.Errorf("row = %+v", r)
		}
	})
}

func TestStoredDedupes(t *testing.T) {
	t.Parallel()
	m := &Module{}
	got := m.stored([]githubapi.Item{
		{Number: 1, Title: "old", Updated: at(1)},
		{Number: 2, Title: "b", Updated: at(1)},
		{Number: 1, Title: "new", Updated: at(2)},
		{Number: 1, Title: "older", Updated: at(0)},
		{Number: 0, Title: "bad"},
	}, nil)
	if len(got) != 2 || got[0].Number != 1 || got[0].Title != "new" || got[1].Number != 2 {
		t.Errorf("stored = %+v", got)
	}
}

// A page the database refuses is the repository's failure, not the run's.
func TestSyncUnstorablePage(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.run(0)
	r := h.row(appRepo)
	before := r
	r.Cursor = "changed"
	ok, err := h.m.store(h.ctx, &r, &before, []storedItem{{Number: 0, Title: "x", State: "open", Labels: []string{}}}, true, h.clk.Now())
	if ok || err != nil {
		t.Fatalf("store = %v, %v", ok, err)
	}
	got := h.row(appRepo)
	if got.Failures != 1 || got.LastError != "Not storable: SQLSTATE 23514" || got.Cursor != "" || got.NextAt == nil {
		t.Errorf("row = %+v", got)
	}
	if hl := h.m.Health(h.ctx); hl.Worst() != core.StateDegraded {
		t.Errorf("health = %+v", hl)
	}
}
