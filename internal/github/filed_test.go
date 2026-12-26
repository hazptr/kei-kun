package github

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const (
	filerA snowflake.ID = 1215000000000000201
	filerB snowflake.ID = 1215000000000000202
)

// filed stores that member filed issues of repository repo.
func (h *syncHarness) filed(repo int64, member snowflake.ID, issues ...int) {
	h.t.Helper()
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO github_filings (guild_id, number, draft_id, user_id, repo_id, repo, file, form, account_id, title,
			labels, assignees, issue_type, mark, repeat_hash, submitted_at, next_at, status, issue, finished_at)
		SELECT $1, $2::bigint * 100000 + n, $2::text || '-' || n, $3, $2, 'a/b', 'f.yml', 'Form', 1, 'Title', '{}', '{}', '',
			decode(md5($2::text || '-' || n), 'hex'), '', $4, $4, 'filed', n, $4
		FROM unnest($5::int[]) AS n`, testGuild, repo, member, h.clk.Now().Add(-400*24*time.Hour), issues); err != nil {
		h.t.Fatal(err)
	}
}

// setIssue makes issue n of the app repository closed as reason by closer, or open without a reason, now.
func (h *syncHarness) setIssue(n int, reason, closer string) {
	h.t.Helper()
	it := ghItem{number: n, title: "Report", reason: reason, closer: closer, updated: h.clk.Now()}
	if reason != "" {
		it.state = "closed"
	}
	h.gh.put(appID, it)
}

// look polls GitHub and runs the job once.
func (h *syncHarness) look() {
	h.t.Helper()
	h.run(pollEvery)
	h.job()
}

func (h *syncHarness) job() {
	h.t.Helper()
	if err := h.m.fixesJob(h.ctx); err != nil {
		h.t.Fatal(err)
	}
}

func (h *syncHarness) wantFixed(what string, member snowflake.ID, want int) {
	h.t.Helper()
	got, err := filing.CountFixed(h.ctx, h.pool, testGuild, member)
	if err != nil {
		h.t.Fatal(err)
	}
	if got != want {
		h.t.Errorf("%s: %d fixed, want %d", what, got, want)
	}
}

// wantQueries checks how many queries GitHub got so far.
func (h *syncHarness) wantQueries(what string, want int) {
	h.t.Helper()
	h.gh.mu.Lock()
	defer h.gh.mu.Unlock()
	if h.gh.queries != want {
		h.t.Errorf("%s: %d queries, want %d", what, h.gh.queries, want)
	}
}

// TestFiledFixed: only a merged pull request or a commit fixes an issue, of its filer alone, with fixed
// replies off. All are filed long ago, and one request answers for them, once.
func TestFiledFixed(t *testing.T) {
	t.Parallel()
	for i, tt := range []struct {
		name, reason, closer string
		want                 int
	}{
		{"open", "", "", 0},
		{"pull request", "completed", "pr", 1},
		{"commit", "completed", "commit", 1},
		{"by hand", "completed", "", 0},
		{"pull request not merged", "completed", "unmerged", 0},
		{"not planned", "not_planned", "", 0},
		{"not planned, by a pull request", "not_planned", "pr", 0},
		{"duplicate", "duplicate", "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newSyncHarness(t)
			n := i + 1
			h.setIssue(n, tt.reason, tt.closer)
			h.filed(appID, filerA, n)
			h.clk.Advance(300 * 24 * time.Hour) // long past what fixed replies look at
			for range 3 {
				h.look()
			}
			h.wantFixed("the filer", filerA, tt.want)
			h.wantFixed("another member", filerB, 0)
			asked := 0
			if tt.reason == "completed" {
				asked = 1
			}
			h.wantQueries("after three looks", asked)
		})
	}
}

// TestFiledReopened: a reopened issue isn't fixed until a change closes it again; closed by hand it stays unfixed.
func TestFiledReopened(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.filed(appID, filerA, 1, 2)
	for _, step := range []struct {
		name, reason, closer string
		want                 int
	}{
		{"fixed", "completed", "pr", 1},
		{"reopened", "", "", 0},
		{"fixed again", "completed", "commit", 1},
		{"closed again by hand, the reopening not seen", "completed", "", 0},
		{"fixed once more", "completed", "pr", 1},
		{"changed to not planned", "not_planned", "", 0},
		{"changed back", "completed", "pr", 1},
	} {
		h.setIssue(1, step.reason, step.closer)
		h.look()
		h.wantFixed(step.name, filerA, step.want)
	}
}

// TestFiledRemoved: an issue staff removed isn't asked about, and doesn't count once it was.
func TestFiledRemoved(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.filed(appID, filerA, 1, 2)
	remove := func(n int) {
		t.Helper()
		if _, err := h.pool.Exec(h.ctx, `UPDATE github_filings SET removed_at = now(), removed_by = 1 WHERE issue = $1`, n); err != nil {
			t.Fatal(err)
		}
	}
	remove(1)
	h.setIssue(1, "completed", "pr")
	h.look()
	h.wantFixed("removed before", filerA, 0)
	h.wantQueries("removed before", 0)
	h.setIssue(2, "completed", "pr")
	h.look()
	h.wantFixed("another", filerA, 1)
	remove(2)
	h.wantFixed("removed after", filerA, 0)
}

// TestFiledRepositoryGone: a repository that isn't indexed any more keeps what it had, and so does one GitHub
// has no more.
func TestFiledRepositoryGone(t *testing.T) {
	t.Parallel()
	for name, gone := range map[string]func(h *syncHarness){
		"not configured": func(h *syncHarness) {
			s := h.set.Current()
			s.Repositories = nil
			h.set.set(s)
		},
		"deleted": func(h *syncHarness) { h.gh.remove(appID) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newSyncHarness(t)
			h.filed(appID, filerA, 1)
			h.setIssue(1, "completed", "pr")
			h.look()
			h.wantFixed("indexed", filerA, 1)
			gone(h)
			h.clk.Advance(checkEvery)
			for range 3 {
				h.look()
			}
			h.wantFixed(name, filerA, 1)
			h.wantQueries(name, 1)
		})
	}
}

// TestFiledUnreachable: while GitHub doesn't answer the count stays, a failing request is made again only at the
// next look, and what closed meanwhile is asked about afterwards. So too after a rate limit, which is no failure.
// A rejected token stops the requests.
func TestFiledUnreachable(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.filed(appID, filerA, 1, 2)
	h.setIssue(1, "completed", "pr")
	h.look()
	h.setIssue(2, "completed", "pr")
	h.gh.setFail("/graphql", http.StatusBadGateway)
	before := h.queryRequests()
	for range 5 {
		h.look()
		h.job()
		h.job()
		h.wantFixed("down", filerA, 1)
	}
	if n := h.queryRequests() - before; n != 5 {
		t.Errorf("%d requests in five looks, want 5", n)
	}
	h.wantProblem("down", true)
	h.gh.setFail("/graphql", 0)
	h.look()
	h.wantFixed("back", filerA, 2)
	h.wantProblem("back", false)

	limited := true
	h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/graphql" || !limited {
			return false
		}
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusForbidden)
		return true
	})
	h.setIssue(1, "completed", "")
	h.look()
	limited = false
	if r := h.m.filed.repos[appID]; r != nil && r.fails != 0 {
		t.Error("a rate limit counts as a failure")
	}
	h.wantFixed("limited", filerA, 2)
	h.look()
	h.wantFixed("after the limit", filerA, 1)

	h.gh.setFail("/graphql", http.StatusUnauthorized)
	h.setIssue(2, "completed", "")
	h.look()
	if !h.c.TokenRejected() {
		t.Error("a 401 doesn't reject the token")
	}
	before = h.queryRequests()
	for range 3 {
		h.clk.Advance(filedEvery)
		h.job()
	}
	if n := h.queryRequests() - before; n != 0 {
		t.Errorf("%d requests with a rejected token", n)
	}
	h.wantFixed("token rejected", filerA, 1)
}

// queryRequests is how many closing queries were sent, refused ones too.
func (h *syncHarness) queryRequests() int {
	n := 0
	for _, u := range h.gh.requests() {
		if u.Path == "/graphql" {
			n++
		}
	}
	return n
}

// wantProblem checks whether health says that the query about filed issues fails.
func (h *syncHarness) wantProblem(what string, want bool) {
	h.t.Helper()
	got := slices.ContainsFunc(h.m.Health(h.ctx).Problems, func(p core.Problem) bool {
		return p.Text.English() == msgHealthFixedQuery().English()
	})
	if got != want {
		h.t.Errorf("%s: a problem in health: %v, want %v", what, got, want)
	}
}

// TestFiledBehind: an answer from before the closing the index has isn't stored while that is recent, and what
// GitHub says afterwards counts. After an hour it is stored whatever it is, and not asked about again.
func TestFiledBehind(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		shown  func(now time.Time) *ghItem
		closer string
		want   int // once GitHub knows
		late   int // when it still doesn't after an hour
	}{
		"still open":                   {func(time.Time) *ghItem { return &ghItem{} }, "pr", 1, 0},
		"an older closing by hand":     {func(now time.Time) *ghItem { return closedAt(now.Add(-time.Hour), "") }, "pr", 1, 0},
		"an older closing by a change": {func(now time.Time) *ghItem { return closedAt(now.Add(-time.Hour), "pr") }, "", 0, 1},
		"reopened after an older closing": {func(now time.Time) *ghItem {
			return &ghItem{state: "closed", closer: "pr", updated: now.Add(-time.Hour)}
		}, "pr", 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, late := range []bool{false, true} {
				h := newSyncHarness(t)
				h.filed(appID, filerA, 1)
				h.setIssue(1, "completed", tt.closer)
				h.gh.edit(appID, func(r *ghRepo) { r.items[1].shown = tt.shown(h.clk.Now()) })
				h.look()
				h.look()
				h.wantFixed("behind", filerA, 0)
				h.wantQueries("behind", 2)
				if late {
					h.clk.Advance(filedRecent)
					h.look()
					h.wantFixed("behind for an hour", filerA, tt.late)
					h.look()
					h.wantQueries("behind for an hour", 3)
					continue
				}
				h.gh.edit(appID, func(r *ghRepo) { r.items[1].shown = nil })
				h.look()
				h.wantFixed("known", filerA, tt.want)
				h.look()
				h.wantQueries("known", 3)
			}
		})
	}
}

func closedAt(at time.Time, closer string) *ghItem {
	return &ghItem{state: "closed", reason: "completed", closer: closer, updated: at}
}

// TestFiledReasonOnly: an issue changed to not planned and back with the closing it had is asked about again.
func TestFiledReasonOnly(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.filed(appID, filerA, 1)
	h.setIssue(1, "completed", "pr")
	h.look()
	reason := func(s string) {
		t.Helper()
		if _, err := h.pool.Exec(h.ctx, `UPDATE github_items SET state_reason = $1`, s); err != nil {
			t.Fatal(err)
		}
		h.clk.Advance(filedEvery)
		h.job()
	}
	reason("not_planned")
	h.wantFixed("not planned", filerA, 0)
	reason("completed")
	h.wantFixed("completed again", filerA, 1)
}

// TestFiledRepoState: the rows of a repository whose state doesn't use them take nothing back and are not asked
// about.
func TestFiledRepoState(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.filed(appID, filerA, 1, 2)
	h.setIssue(1, "completed", "pr")
	h.look()
	if _, err := h.pool.Exec(h.ctx, `UPDATE github_repos SET state = 'not_found'`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(h.ctx, `UPDATE github_items SET state = 'open', state_reason = ''`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO github_items (guild_id, repo, number, is_pr, title, state, state_reason, created_at, updated_at, closed_at)
		VALUES ($1, $2, 2, false, 'Report', 'closed', 'completed', $3, $3, $3)`, testGuild, appRepo, h.clk.Now()); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(filedEvery)
	h.job()
	h.wantFixed("not in use", filerA, 1)
	h.wantQueries("not in use", 1)
}

// TestFiledBadIssue: one issue GitHub answers with an error for costs the others of its repository little time
// and another repository none, wherever it is among them, and a day at most 20 requests more than there would
// be; it is counted once GitHub answers for it.
func TestFiledBadIssue(t *testing.T) {
	t.Parallel()
	const n, other = 30, 6
	for _, bad := range []int{1, 11, 25, n} { // the newest closing is asked about first: n
		t.Run(strconv.Itoa(bad), func(t *testing.T) {
			t.Parallel()
			h := newSyncHarness(t)
			h.m.perPage = 100
			h.gh.add(other, "example-org/other")
			s := h.set.Current()
			s.Repositories = append(s.Repositories, Repository{Repo: "example-org/other", Match: MatchOff})
			h.set.set(s)
			issues := make([]int, n)
			for i := range issues {
				issues[i] = i + 1
				h.setIssue(i+1, "completed", "pr")
				h.clk.Advance(time.Second)
			}
			h.gh.edit(appID, func(r *ghRepo) { r.items[bad].broken = true })
			h.filed(appID, filerA, issues...)
			h.filed(other, filerB, 1)
			h.run(0)
			h.gh.put(other, ghItem{number: 1, title: "Report", state: "closed", reason: "completed", closer: "pr", updated: h.clk.Now()})
			h.run(pollEvery)
			day := func(looks int) int {
				before := h.queryRequests()
				for range looks {
					h.clk.Advance(filedEvery)
					h.job()
				}
				return h.queryRequests() - before
			}
			day(2)
			h.wantFixed("another repository", filerB, 1)
			looks := int(24 * time.Hour / filedEvery)
			got := day(30)
			h.wantFixed("within the hour", filerA, n-1)
			got += day(looks - 32)
			if got > 20 {
				t.Errorf("%d requests in the first day, want at most 20", got)
			}
			h.wantProblem("set aside", false)
			if got = day(looks); got > 10 {
				t.Errorf("%d requests in the next day, want at most 10", got)
			}
			h.gh.edit(appID, func(r *ghRepo) { r.items[bad].broken = false })
			day(looks)
			h.wantFixed("answered", filerA, n)
		})
	}
}

// TestFiledFailingRepository: a repository nothing can be asked about costs at most 40 requests a day, and its
// failures are its own: another's answers don't hide them, and the log has a few lines.
func TestFiledFailingRepository(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.m.perPage = 100
	issues := make([]int, 60)
	for i := range issues {
		issues[i] = i + 1
		h.setIssue(i+1, "completed", "pr")
	}
	const other = 6
	h.gh.add(other, "example-org/other")
	s := h.set.Current()
	s.Repositories = append(s.Repositories, Repository{Repo: "example-org/other", Match: MatchOff})
	h.set.set(s)
	h.filed(appID, filerA, issues...)
	h.filed(other, filerB, 1)
	h.run(0)
	if _, err := h.pool.Exec(h.ctx, `UPDATE github_repos SET full_name = 'example-org/gone' WHERE repo = $1`, appRepo); err != nil {
		t.Fatal(err)
	}
	failed := 0
	for i := range int(24 * time.Hour / filedEvery) {
		// The other repository has something to ask about at every look.
		if _, err := h.pool.Exec(h.ctx, `INSERT INTO github_items (guild_id, repo, number, is_pr, title, state, state_reason, created_at, updated_at, closed_at)
			VALUES ($1, 'example-org/other', 1, false, 'Report', 'closed', 'completed', $2, $2, $2)
			ON CONFLICT (guild_id, repo, number) DO UPDATE SET closed_at = EXCLUDED.closed_at`, testGuild, h.clk.Now().Add(-2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		h.clk.Advance(filedEvery)
		before := h.gh.queries
		h.job()
		if h.gh.queries > before && h.m.filed.last == appID {
			failed++
		}
		if i == 20 {
			h.wantProblem("beside a busy repository", true)
		}
	}
	if failed < 10 || failed > 40 {
		t.Errorf("%d requests for the failing repository in a day, want 10 to 40", failed)
	}
}

// TestFiledAlwaysRefused: a repository whose query GitHub always refuses for a rate limit without a time fails
// by it, and keeps neither another's filed issues nor the fixed replies from theirs; nor do the fixed replies'
// refused queries keep the filed issues waiting.
func TestFiledAlwaysRefused(t *testing.T) {
	t.Parallel()
	for _, replies := range []bool{false, true} { // fixed replies ask about the refused repository, too
		t.Run(strconv.FormatBool(replies), func(t *testing.T) {
			t.Parallel()
			h := newFixHarness(t)
			const otherID, other = 6, "example-org/other"
			h.gh.add(otherID, other)
			h.edit(func(s *Settings) {
				s.Repositories = append(slices.Clone(s.Repositories), Repository{Repo: other, Match: MatchOn, FormFields: "Extension name"})
			})
			h.gh.put(otherID, ghItem{number: 901, title: "Example Scans: broken", updated: h.clk.Now()})
			h.run(pollEvery)
			h.filed(appID, filerA, 1)
			h.filed(otherID, filerB, 901)
			if replies {
				h.say(hintChan, fixA, "#1")
			}
			h.setHook(func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/graphql" {
					return false
				}
				body, err := io.ReadAll(r.Body)
				if err != nil || bytes.Contains(body, []byte(`"name":"app"`)) {
					w.WriteHeader(http.StatusTooManyRequests)
					return true
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
				return false
			})
			h.closeIssue(1, "completed", "pr")
			run := func(d time.Duration) {
				for range int(d / fixesTick) {
					h.clk.Advance(fixesTick)
					h.job()
				}
			}
			run(2 * time.Hour)
			h.wantProblem("refused", true)
			h.say(hintChan, fixA, "https://github.com/"+other+"/issues/901")
			h.gh.edit(otherID, func(r *ghRepo) {
				it := r.items[901]
				it.state, it.reason, it.closer, it.updated = "closed", "completed", "pr", h.clk.Now()
			})
			h.run(pollEvery)
			run(3 * time.Hour) // the client waits up to an hour after a refusal
			h.wantFixed("the other repository", filerB, 1)
			if h.state(901) != "waiting" {
				t.Errorf("fixed reply's row %q, want waiting", h.state(901))
			}
			h.wantFixed("refused", filerA, 0)
		})
	}
}

// TestFiledSpread: a year of filings is asked about 20 at a time, one request every two minutes, the
// repositories in turn, one that fails too; a restart goes on where it was.
func TestFiledSpread(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.m.perPage = 100
	const other = 6
	h.gh.add(other, "example-org/other")
	s := h.set.Current()
	s.Repositories = append(s.Repositories, Repository{Repo: "example-org/other", Match: MatchOff})
	h.set.set(s)
	var issues []int
	for n := 1; n <= 2*githubapi.MaxClosings+1; n++ {
		issues = append(issues, n)
		h.setIssue(n, "completed", "pr")
		h.clk.Advance(time.Second)
	}
	h.gh.put(other, ghItem{number: 1, title: "Report", state: "closed", reason: "completed", closer: "pr", updated: h.clk.Now()})
	h.filed(appID, filerA, issues...)
	h.filed(other, filerB, 1)
	h.run(0)

	h.job()
	h.wantFixed("first look", filerA, githubapi.MaxClosings)
	for range 3 { // the job's other runs until the next look
		h.clk.Advance(filedEvery / 4)
		h.job()
	}
	h.wantQueries("within two minutes", 1)
	h.clk.Advance(filedEvery / 4)
	h.job()
	h.wantFixed("second look, the other repository's turn", filerB, 1)
	h.wantFixed("second look", filerA, githubapi.MaxClosings)
	h.restart()
	h.job()
	h.wantFixed("after a restart", filerA, 2*githubapi.MaxClosings)
	h.gh.mu.Lock()
	if got := h.gh.asked[0]; !slices.Contains(got, len(issues)) || slices.Contains(got, 1) {
		t.Errorf("asked about %v first, want the newest closings", got)
	}
	h.gh.mu.Unlock()
	h.clk.Advance(filedEvery)
	h.job()
	h.wantFixed("last look", filerA, len(issues))
	for range 5 {
		h.clk.Advance(filedEvery)
		h.job()
	}
	h.wantQueries("in all", 4)
}

// TestFiledDeletedMember: Delete data takes the count with it, and an answer that comes after it brings
// nothing back.
func TestFiledDeletedMember(t *testing.T) {
	t.Parallel()
	h := newSyncHarness(t)
	h.filed(appID, filerA, 1, 2)
	h.filed(appID, filerB, 3)
	h.setIssue(1, "completed", "pr")
	h.setIssue(3, "completed", "pr")
	h.look()
	h.wantFixed("before", filerA, 1)
	h.setIssue(2, "completed", "pr")
	h.setHook(func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/graphql" {
			if err := filing.DeleteMember(h.ctx, h.pool, filerA, false); err != nil {
				t.Error(err)
			}
		}
		return false
	})
	h.look()
	h.wantFixed("deleted", filerA, 0)
	h.wantFixed("another member", filerB, 1)
	if n := h.count(`SELECT count(*) FROM github_filings WHERE user_id = 0 AND fixed_at IS NULL AND closing_asked IS NULL`); n != 2 {
		t.Errorf("%d emptied filings, want 2 without what became of them", n)
	}
	h.look()
	h.wantQueries("an emptied filing isn't asked about", 2)
}

// TestFiledBesideFixes: filed issues are looked at with fixed replies on, when those fail and in Shadow.
func TestFiledBesideFixes(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	h.m.EnterShadow()
	h.filed(appID, filerA, 1)
	h.say(hintChan, fixA, "#1")
	h.closeIssue(1, "completed", "pr")
	h.job()
	h.publish(updated(scansPkg, "Example Scans", 9))
	h.cat.logErr = errors.New("down")
	h.m.filed.at = time.Time{}
	if _, err := h.pool.Exec(h.ctx, `UPDATE github_filings SET fixed_at = NULL, closing_asked = NULL`); err != nil {
		t.Fatal(err)
	}
	if err := h.m.fixesJob(h.ctx); err == nil {
		t.Error("the fixed replies' error is lost")
	}
	h.wantFixed("fixed replies failing", filerA, 1)
}

// scaleFiledBudget bounds each statement of a look, which runs every two minutes.
const scaleFiledBudget = 500 * time.Millisecond

// TestScaleFiled times a look's statements, and a card's count, on 50 000 items and 20 000 filed issues: a year
// at the default limit of 50 a day. Before the first look, and when all were asked about.
func TestScaleFiled(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	h := newSyncHarness(t)
	h.run(0)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := h.pool.Exec(h.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO github_items (guild_id, repo, number, is_pr, title, state, state_reason, merged, author, labels, comments, created_at, updated_at, closed_at)
		SELECT $1, $2, n, false, 'Report ' || n, 'closed', 'completed', false, 'someone', '{}', 0, $3, $3, $3 FROM generate_series(1, 50000) AS n`,
		testGuild, appRepo, h.clk.Now())
	issues := make([]int, 20_000)
	for i := range issues {
		issues[i] = 2*i + 1
	}
	h.filed(appID, filerA, issues...)
	exec(`ANALYZE github_items, github_filings`)
	timed := func(name string, fn func() error) {
		t.Helper()
		start := time.Now()
		if err := fn(); err != nil {
			t.Fatal(err)
		}
		took := time.Since(start)
		t.Logf("%s: %v", name, took)
		if took > scaleFiledBudget {
			t.Errorf("%s took %v, budget %v", name, took, scaleFiledBudget)
		}
	}
	for _, when := range []string{"before", "after"} {
		timed(when+", reopened", func() error { return filing.ForgetReopened(h.ctx, h.pool, testGuild) })
		timed(when+", unasked", func() error {
			_, err := filing.UnaskedClosings(h.ctx, h.pool, testGuild, filing.Skips{}, githubapi.MaxClosings)
			return err
		})
		timed(when+", count", func() error {
			_, err := filing.CountFixed(h.ctx, h.pool, testGuild, filerA)
			return err
		})
		exec(`UPDATE github_filings SET fixed_at = $1, closing_asked = $1`, h.clk.Now())
	}
}
