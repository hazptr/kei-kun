package filing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// numberOf is the filing of that title.
func (e *env) numberOf(title string) int64 {
	e.t.Helper()
	var n int64
	if err := e.pool.QueryRow(e.t.Context(), `SELECT number FROM github_filings WHERE title = $1`, title).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// at is "METHOD path" with the filing or user it names.
func at(path string, id any) string {
	return strings.NewReplacer("{number}", fmt.Sprint(id), "{user}", fmt.Sprint(id)).Replace(path)
}

// filed files an issue and returns its filing's number.
func (e *env) filed(title string) int64 {
	e.t.Helper()
	e.file(alice, title)
	e.workFor(5 * time.Second)
	e.wantState(title, "filed")
	return e.numberOf(title)
}

// failed has an issue GitHub refuses and returns its filing's number.
func (e *env) failed(title string) int64 {
	e.t.Helper()
	e.gh.edit(func() { e.gh.plan = append(e.gh.plan, "!422") })
	e.file(alice, title)
	e.workFor(5 * time.Second)
	e.wantState(title, "failed refused")
	return e.numberOf(title)
}

// writes are the requests that change something on GitHub, without their token.
func (e *env) writes() []string {
	var out []string
	for _, r := range e.gh.requests() {
		if !strings.HasPrefix(r, "GET ") {
			out = append(out, r[:strings.LastIndexByte(r, ' ')])
		}
	}
	return out
}

// TestOwnIssuesOnly: Close and Remove reach only an issue the connected account opened for that filing.
func TestOwnIssuesOnly(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		tamper func(e *env, n int64)
		want   string
	}{
		{"another author", func(e *env, _ int64) { e.gh.made[0].author = e.gh.tokens[tokenC] }, "Edited on GitHub: can't tell that it's the bot's. Act on GitHub."},
		{"a pull request", func(e *env, _ int64) { e.gh.made[0].pull = true }, "Edited on GitHub: can't tell that it's the bot's. Act on GitHub."},
		{"the mark gone", func(e *env, _ int64) { e.gh.made[0].in.Body = "Mine now" }, "Edited on GitHub: can't tell that it's the bot's. Act on GitHub."},
		{"another filing's issue", func(e *env, n int64) {
			e.gh.made = append(e.gh.made, e.gh.made[0])
			e.gh.made[1].number = 555
			e.gh.made[1].in.Body = issueform.Mark{9}.Line() + "\nx"
			e.sql(`UPDATE github_filings SET issue = 555 WHERE number = $1`, n)
		}, "Edited on GitHub: can't tell that it's the bot's. Act on GitHub."},
		{"another issue under the name", func(e *env, _ int64) { e.gh.repos[0].id = 77 }, "Another repository has this name now. Save the repositories again."},
		{"gone", func(e *env, _ int64) { e.gh.made = nil }, "Not found on GitHub: deleted or moved."},
		{"another account's", func(e *env, n int64) { e.sql(`UPDATE github_filings SET account_id = 5 WHERE number = $1`, n) }, "Filed by another GitHub account. Act on GitHub."},
		{"a repository not connected", func(e *env, n int64) { e.sql(`UPDATE github_filings SET repo_id = $2 WHERE number = $1`, n, docsRepo) }, "Repository not connected. Act on GitHub."},
		{"not filed", func(e *env, n int64) {
			e.sql(`UPDATE github_filings SET status = 'failed', issue = NULL WHERE number = $1`, n)
		}, "No issue on GitHub."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			n := e.filed("Broken")
			e.gh.edit(func() { tt.tamper(e, n) })
			e.gh.requests()
			for _, action := range []string{PathClose, PathRemove} {
				body := map[string]any{}
				if action == PathClose {
					body["comment"] = "No."
				}
				status, code, texts := e.refused("POST "+at(action, n), body)
				if status != http.StatusConflict || code != CodeRefused || texts[""] != tt.want {
					t.Errorf("%s: %d %s %q", action, status, code, texts)
				}
			}
			if w := e.writes(); len(w) != 0 {
				t.Errorf("sent %q", w)
			}
		})
	}
}

func TestClose(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	n := e.filed("Broken")
	f, summary := call[Filing](e, "POST "+at(PathClose, n), CloseFiling{Comment: "/close @someone"})
	if !f.Closed || f.Comment != CommentStateSent || *f.ClosedBy != adminID || !slices.Equal(f.Actions, []string{ActionRemove}) ||
		summary != fmt.Sprintf("close issue F-%d", n) {
		t.Errorf("%+v, %q", f, summary)
	}
	i := e.gh.made[0]
	if i.closed != issueNotPlanned || len(i.comments) != 1 || !strings.Contains(i.comments[0], "\n> ") || strings.Contains(i.comments[0], "@someone") {
		t.Errorf("issue %+v", i)
	}
	e.gh.requests()
	if _, _, texts := e.refused("POST "+at(PathClose, n), CloseFiling{Comment: "Again"}); texts[""] != "Already closed." || len(e.writes()) != 0 {
		t.Errorf("closed again: %q", texts)
	}
	// One GitHub has closed is only recorded: its reason stays.
	n = e.filed("Second")
	e.gh.edit(func() { e.gh.made[1].closed = "completed" })
	if f, _ = call[Filing](e, "POST "+at(PathClose, n), CloseFiling{}); !f.Closed || e.gh.made[1].closed != "completed" {
		t.Errorf("%+v", f)
	}
	if _, code, _ := e.refused("POST "+at(PathClose, n), CloseFiling{Comment: strings.Repeat("a", MaxComment+1)}); code != webapi.CodeBadRequest {
		t.Errorf("a long comment: %s", code)
	}
	if status, _, _ := e.refused("POST "+at(PathClose, 999), CloseFiling{}); status != http.StatusNotFound {
		t.Errorf("no such filing: %d", status)
	}
}

// TestCloseLost: a lost answer to Close is a try again, and one to its comment never a second comment.
func TestCloseLost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	n := e.filed("Broken")
	path := fmt.Sprintf("/repos/Example/App/issues/%d", e.gh.made[0].number)
	e.gh.edit(func() { e.gh.lose = path })
	if status, code, _ := e.refused("POST "+at(PathClose, n), CloseFiling{Comment: "No."}); status != http.StatusServiceUnavailable || code != CodeGitHubUnavailable {
		t.Errorf("%d %s", status, code)
	}
	e.gh.edit(func() { e.gh.lose = "/comments" })
	f, _ := call[Filing](e, "POST "+at(PathClose, n), CloseFiling{Comment: "No."})
	if !f.Closed || f.Comment != CommentStateUnclear || slices.Contains(f.Actions, ActionClose) {
		t.Errorf("%+v", f)
	}
	e.refused("POST "+at(PathClose, n), CloseFiling{Comment: "No."})
	if got := e.gh.made[0].comments; len(got) != 1 {
		t.Errorf("comments %q", got)
	}
	n = e.filed("Second")
	e.gh.edit(func() { e.gh.lose = ""; e.gh.status[path[:len(path)-3]+"101/comments"] = http.StatusForbidden })
	if f, _ = call[Filing](e, "POST "+at(PathClose, n), CloseFiling{Comment: "No."}); !f.Closed || f.Comment != CommentStateFailed {
		t.Errorf("a refused comment: %+v", f)
	}
}

// TestPageClosed: a page closed while GitHub works doesn't cut Close or Remove short: all of it is done
// once, and stored.
func TestPageClosed(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		action string
		body   any
		stored string
		writes int
	}{
		{PathClose, CloseFiling{Comment: "No."}, `closed_at IS NOT NULL AND closed_by = 7 AND comment = 'sent'`, 2},
		{PathRemove, map[string]any{}, `removed_at IS NOT NULL AND removed_by = 7 AND body IS NULL`, 1},
	} {
		t.Run(tt.action, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			n := e.filed("Broken")
			e.gh.requests()
			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			e.gh.edit(func() {
				e.gh.hold = func(r *http.Request) {
					if r.Method == http.MethodPatch {
						leave()
					}
				}
			})
			_, summary := e.serveIn(ctx, "POST "+at(tt.action, n), tt.body)
			if summary == "" {
				t.Error("no audit summary")
			}
			if w := e.writes(); len(w) != tt.writes || e.gh.made[0].closed != issueNotPlanned {
				t.Errorf("sent %q", w)
			}
			var ok bool
			if err := e.pool.QueryRow(t.Context(), `SELECT `+tt.stored+` FROM github_filings WHERE number = $1`, n).Scan(&ok); err != nil || !ok {
				t.Errorf("not stored: %v", err)
			}
			if status, _, _ := e.refused("POST "+at(tt.action, n), tt.body); status != http.StatusConflict || len(e.writes()) != 0 {
				t.Errorf("done again: %d", status)
			}
		})
	}
}

// TestRoutes: what each route is, needs and may take.
func TestRoutes(t *testing.T) {
	t.Parallel()
	sec, err := webapi.Collect(provider{newEnv(t).s})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(sec.Endpoints))
	for i := range sec.Endpoints {
		e := &sec.Endpoints[i]
		got[i] = fmt.Sprintf("%s %s: %s, %s, %s", e.Method, e.Path, e.Kind, e.Cap, e.Timeout)
		if e.BodyLimit != 0 || e.Files || e.Multipart {
			t.Errorf("%s: other options than its time limit", got[i])
		}
	}
	want := []string{
		"GET /account: read, settings.view, 0s",
		"GET /forms: read, settings.view, 0s",
		"POST /account/check: query, github.connect, 2m0s",
		"POST /account: change, github.connect, 2m0s",
		"POST /account/targets: change, github.connect, 2m0s",
		"POST /account/test: change, github.connect, 2m0s",
		"POST /account/disconnect: change, github.connect, 0s",
		"POST /account/revocation/dismiss: change, github.connect, 0s",
		"POST /forms/refresh: change, settings.filing, 2m0s",
		"POST /button: change, settings.filing, 0s",
		"GET /filings: read, github.filing, 0s",
		"GET /filings/{number}: read, github.filing, 0s",
		"POST /filings/{number}/retry: change, github.filing, 0s",
		"POST /filings/{number}/close: change, github.filing, 2m0s",
		"POST /filings/{number}/remove: change, github.filing, 2m0s",
		"GET /blocks: read, github.filing, 0s",
		"POST /blocks: change, github.filing, 0s",
		"DELETE /blocks/{user}: change, github.filing, 0s",
	}
	if !slices.Equal(got, want) {
		t.Errorf("routes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRouteRequests: what each route asks of GitHub.
func TestRouteRequests(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const (
		who       = "GET /user"
		forms     = "/contents/.github/ISSUE_TEMPLATE"
		ownerRead = "GET /repos/example/.github" + forms
	)
	app := []string{"GET /repos/example/app", "POST /repos/Example/App/issues"}
	docs := []string{"GET /repos/example/docs", "POST /repos/example/docs/issues"}
	appForms, docsForms := "GET /repositories/11"+forms, "GET /repositories/12"+forms
	want := func(what string, reqs ...string) {
		t.Helper()
		got := e.gh.requests()
		for i := range got {
			got[i] = got[i][:strings.LastIndexByte(got[i], ' ')]
		}
		if !slices.Equal(got, reqs) {
			t.Errorf("%s: %q, want %q", what, got, reqs)
		}
	}
	e.serve("POST "+PathCheck, tokenBody(tokenA, 0, "example/app", "example/docs"))
	want("check", slices.Concat([]string{who}, app, docs)...)
	e.connect(tokenA, "example/app")
	want("connect", slices.Concat([]string{who}, app)...)
	e.refused("POST "+PathAccount, tokenBody(tokenC, botAccount, "example/app"))
	want("another account's token", who)
	e.serve("POST "+PathTargets, map[string]any{"targets": []string{"example/docs", "example/app"}, "accountId": botAccount})
	want("targets", slices.Concat([]string{who}, docs, app)...)
	e.serve("POST "+PathTest, map[string]any{})
	want("test", slices.Concat([]string{who}, docs, []string{"GET /repos/Example/App", app[1]},
		[]string{docsForms, ownerRead, appForms, "GET /repositories/11/git/blobs/" + sha(simpleForm)})...)
	e.serve("POST "+PathRefresh, map[string]any{})
	want("refresh", docsForms, ownerRead, appForms)
	e.serve("GET "+PathAccount, nil)
	e.serve("GET "+PathForms, nil)
	want("reading")
	e.serve("POST "+PathDisconnect, Disconnect{})
	want("disconnect")
	e.ready()
	n := e.filed("Broken")
	e.gh.requests()
	const issue = "/repos/Example/App/issues/100"
	e.serve("POST "+at(PathClose, n), CloseFiling{Comment: "No."})
	want("close", "GET /repos/Example/App", "GET "+issue, "PATCH "+issue, "POST "+issue+"/comments")
	e.serve("POST "+at(PathRemove, n), map[string]any{})
	want("remove", "GET /repos/Example/App", "GET "+issue, "PATCH "+issue)
}

func TestRemove(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	n := e.filed("My secret")
	if f, _ := call[Filing](e, "GET "+at(PathFiling, n), nil); !strings.Contains(f.Text, "It broke My secret") || strings.Contains(f.Text, "filing:") {
		t.Errorf("text %q", f.Text)
	}
	f, summary := call[Filing](e, "POST "+at(PathRemove, n), map[string]any{})
	if !f.Removed || !f.Closed || f.Text != "" || len(f.Actions) != 0 || strings.Contains(f.Title, "secret") || strings.Contains(summary, "secret") {
		t.Errorf("%+v, %q", f, summary)
	}
	i := e.gh.made[0]
	if i.closed != issueNotPlanned || strings.Contains(i.in.Title+i.in.Body, "secret") || !strings.HasPrefix(i.in.Body, "<!-- filing:") {
		t.Errorf("issue %+v", i)
	}
	var left int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM github_filings f WHERE f::text LIKE '%secret%'`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d rows keep the text, %v", left, err)
	}
	// Another member's issue of the same title isn't told about the removed one.
	if got := e.write(bob, "My secret", "x"); got.buttons["Send"] == "" {
		t.Errorf("a removed issue is a likely duplicate: %+v", got)
	}
	if _, _, texts := e.refused("POST "+at(PathRemove, n), map[string]any{}); texts[""] != "Text already removed." {
		t.Errorf("removed again: %q", texts)
	}
}

// TestRetry: a failed issue is filed once more and its member told once more; one that may exist is
// looked for first.
func TestRetry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	n := e.failed("Refused")
	e.dms.texts()
	if f, _ := call[Filing](e, "GET "+at(PathFiling, n), nil); f.Problem != "Not filed: refused by GitHub." || !slices.Equal(f.Actions, []string{ActionRetry}) {
		t.Errorf("%+v", f)
	}
	if f, _ := call[Filing](e, "POST "+at(PathRetry, n), map[string]any{}); f.State != StageWaiting || *f.RetriedBy != adminID {
		t.Errorf("%+v", f)
	}
	e.workFor(time.Minute)
	e.wantMade("Refused")
	if got := e.dms.texts(); len(got) != 1 || !strings.Contains(got[0], textSent) {
		t.Errorf("DMs %q", got)
	}
	if _, _, texts := e.refused("POST "+at(PathRetry, n), map[string]any{}); texts[""] != "Not a failed one." {
		t.Errorf("retried a filed one: %q", texts)
	}

	// Its issue was created after all, listed only later than the bot looked.
	e.gh.edit(func() { e.gh.plan, e.gh.lag = []string{"lost", "cut"}, 2*time.Hour })
	e.file(alice, "Late")
	e.workFor(time.Hour)
	e.wantState("Late", "failed unclear")
	e.clk.Advance(2 * time.Hour)
	call[Filing](e, "POST "+at(PathRetry, e.numberOf("Late")), map[string]any{})
	e.workFor(time.Hour)
	e.wantState("Late", "filed")
	e.wantMade("Refused", "Late")
}

func TestRetryRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	n := e.failed("Broken")
	e.file(alice, "Broken") // she tried again herself
	if _, _, texts := e.refused("POST "+at(PathRetry, n), map[string]any{}); texts[""] != "Submitted again since." {
		t.Errorf("%q", texts)
	}
	e.workFor(time.Minute)
	e.wantMade("Broken")
	n = e.failed("Old")
	e.sql(`UPDATE github_filings SET body = NULL WHERE number = $1`, n)
	if _, _, texts := e.refused("POST "+at(PathRetry, n), map[string]any{}); texts[""] != "Text no longer kept." {
		t.Errorf("%q", texts)
	}
}

// TestRetryLate: a text is refused as filed already however long ago the failed one was submitted, and
// a retry counts as submitting it.
func TestRetryLate(t *testing.T) {
	t.Parallel()
	t.Run("filed since", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.ready()
		n := e.failed("Broken")
		e.file(alice, "Broken")
		e.workFor(time.Minute)
		e.clk.Advance(8 * duration.Day)
		if _, _, texts := e.refused("POST "+at(PathRetry, n), map[string]any{}); texts[""] != "Submitted again since." {
			t.Errorf("%q", texts)
		}
		e.wantMade("Broken")
	})
	t.Run("retried since", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.ready()
		first, second := e.failed("Broken"), e.failed("broken")
		e.clk.Advance(9 * duration.Day)
		call[Filing](e, "POST "+at(PathRetry, first), map[string]any{})
		e.workFor(time.Minute)
		if _, _, texts := e.refused("POST "+at(PathRetry, second), map[string]any{}); texts[""] != "Submitted again since." {
			t.Errorf("%q", texts)
		}
		if got := e.press(bob, e.write(bob, "Broken", "It broke Broken").buttons["Send"]); !strings.Contains(got.text, "/issues/") {
			t.Errorf("submitted after the retry: %q", got.text)
		}
		e.wantMade("Broken")
	})
}

// TestViewerErrorDeadline: a request past its deadline ends as that, with its cause, for the dashboard
// to answer 503 timeout and log; a refusal stays one.
func TestViewerErrorDeadline(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, PathRetry, nil)
	cause := errors.New("commit")
	if err := e.s.viewerError(r, cause); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, cause) {
		t.Errorf("past the deadline: %v", err)
	}
	if we, ok := errors.AsType[*webapi.Error](e.s.viewerError(r, webapi.NotFound())); !ok || we.Code != webapi.CodeNotFound {
		t.Errorf("a refusal: %v", we)
	}
}

// TestRetryWaits: a retried issue has its 14 days from the retry.
func TestRetryWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	n := e.failed("Broken")
	e.clk.Advance(20 * duration.Day)
	e.set.Mode = ModeOff
	call[Filing](e, "POST "+at(PathRetry, n), map[string]any{})
	e.workFor(time.Hour)
	e.wantState("Broken", "queued off")
	if got := e.problems(); slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, "waiting for over") }) {
		t.Errorf("problems %q", got)
	}
}

// TestMayStillFile: whoever may no longer file when it is their issue's turn has nothing sent, and hears of
// it without the reason of a block.
func TestMayStillFile(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(e *env)
		state  string
		dm     string
	}{
		{"blocked", func(e *env) {
			call[Block](e, "POST "+PathBlocks, NewBlock{UserID: alice, Days: 7, Reason: "spam"})
		}, "rejected blocked", "**Your report was NOT sent:** you can't send reports here right now. Please tell the staff."},
		{"left, kicked or banned", func(e *env) { e.rest.Fail(discordtest.MethodGetMember, discordtest.ErrUnknownMember) }, "rejected left", "**Your report was NOT sent:** you left the server. Please tell the staff."},
		{"account deleted", func(e *env) {
			e.rest.Fail(discordtest.MethodGetMember, discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownUser))
		}, "rejected left", "**Your report was NOT sent:** you left the server. Please tell the staff."},
		{"not a selected member now", func(e *env) { e.set.Mode, e.acc.only = ModeTrusted, []snowflake.ID{bob} }, "rejected not_allowed", "**Your report was NOT sent:** you can't send reports here right now. Please tell the staff."},
		{"past the limits, not selected", func(e *env) { e.set.Mode, e.acc.trusted = ModeTrusted, []snowflake.ID{alice} }, "rejected not_allowed", "**Your report was NOT sent:** you can't send reports here right now. Please tell the staff."},
		{"Discord doesn't say", func(e *env) { e.rest.Fail(discordtest.MethodGetMember, errors.New("503")) }, "queued discord", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.file(alice, "Broken")
			e.clk.Advance(20 * time.Minute) // past the card
			tt.change(e)
			e.work()
			e.wantState("Broken", tt.state)
			e.wantMade()
			got := strings.Join(e.dms.texts(), "\n")
			if want := tt.dm; (want == "") != (got == "") || !strings.Contains(got, want) || strings.Contains(got, "block") || strings.Contains(got, "spam") {
				t.Errorf("DMs %q, want %q", got, want)
			}
		})
	}
}

// TestDiscordSilent: only the issue whose member can't be read waits.
func TestDiscordSilent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	m := member(alice)
	m.RoleIDs = []snowflake.ID{404} // a role the bot doesn't know yet
	e.rest.SetMember(m)
	e.file(alice, "A")
	e.file(bob, "B")
	e.workFor(10 * time.Second)
	e.wantState("A", "queued discord")
	e.wantMade("B")
	e.rest.SetMember(member(alice))
	e.workFor(discordRetry)
	e.wantMade("B", "A")
}

// TestBlock: a block ends everything that waits, whatever keeps it waiting, and nothing more comes in.
func TestBlock(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.set.ServerHourly = 1
	e.file(alice, "First")
	e.file(alice, "Second")
	e.file(bob, "Third")
	draft := e.write(alice, "Draft", "x")
	b, summary := call[Block](e, "POST "+PathBlocks, NewBlock{UserID: alice, Days: 30, Reason: " spam "})
	if b.Reason != "spam" || b.By != adminID || !b.Until.Equal(e.clk.Now().Add(30*duration.Day)) || summary != "block "+alice.String()+" from filing issues for 30 days" {
		t.Errorf("%+v, %q", b, summary)
	}
	for _, title := range []string{"First", "Second"} { // before the job ran
		e.wantState(title, "rejected blocked")
	}
	e.workFor(time.Minute)
	e.wantMade("Third")
	for what, got := range map[string]shown{
		"/issue new": e.command(alice, "new", ""), "submit": e.press(alice, draft.buttons["Send"]), "the button": e.pressPosted(alice),
	} {
		if got.text != "You can't send reports here right now." {
			t.Errorf("%s: %q", what, got.text)
		}
	}
	if got := e.command(alice, "mine", ""); !strings.Contains(got.text, "Not sent: you can't send reports here right now.") || strings.Contains(got.text, "block") {
		t.Errorf("mine %q", got.text)
	}

	l, _ := call[Blocks](e, "GET "+PathBlocks+"?user="+alice.String(), nil)
	if len(l.Items) != 1 || l.Items[0].Reason != "spam" {
		t.Errorf("%+v", l)
	}
	if _, summary = call[struct{}](e, "DELETE "+at(PathBlock, alice), nil); summary != "unblock "+alice.String()+" from filing issues" {
		t.Errorf("summary %q", summary)
	}
	if got := e.command(alice, "new", ""); got.text == "You can't send reports here right now." {
		t.Error("still blocked")
	}

	// One for a time ends by itself and is gone from the list.
	call[Block](e, "POST "+PathBlocks, NewBlock{UserID: alice, Days: 7})
	e.clk.Advance(7 * duration.Day)
	if got := e.command(alice, "new", ""); got.text == "You can't send reports here right now." {
		t.Error("blocked past its end")
	}
	if l, _ = call[Blocks](e, "GET "+PathBlocks, nil); len(l.Items) != 0 {
		t.Errorf("%+v", l)
	}
	for _, bad := range []NewBlock{{Days: 7}, {UserID: alice, Days: 8}, {UserID: alice, Reason: strings.Repeat("a", MaxBlockReason+1)}} {
		if _, code, _ := e.refused("POST "+PathBlocks, bad); code != webapi.CodeBadRequest {
			t.Errorf("%+v: %s", bad, code)
		}
	}
}

// TestBlockWhileSending: a block while the issue's request is prepared still stops it, and one whose
// request ran is looked for, but not sent again.
func TestBlockWhileSending(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	var once sync.Once
	e.gh.edit(func() {
		e.gh.hold = func(*http.Request) {
			once.Do(func() { call[Block](e, "POST "+PathBlocks, NewBlock{UserID: alice}) })
		}
	})
	e.work()
	e.wantMade()
	e.wantState("Broken", "rejected blocked")

	e.file(bob, "Cut")
	e.gh.edit(func() { e.gh.hold, e.gh.plan = nil, []string{"cut"} })
	e.workFor(5 * time.Second)
	call[Block](e, "POST "+PathBlocks, NewBlock{UserID: bob})
	e.wantState("Cut", "unclear")
	e.workFor(time.Hour)
	e.wantMade()
	e.wantState("Cut", "rejected blocked")
}

// TestBlockRace: of a block and submits at the same time nothing of the member's stays queued.
func TestBlockRace(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	id := e.write(alice, "Broken", "x").buttons["Send"]
	var wg sync.WaitGroup
	wg.Go(func() { e.press(alice, id) })
	wg.Go(func() {
		if err := e.s.block(t.Context(), &Block{UserID: alice, By: adminID, At: e.clk.Now()}); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	if got := e.states()["Broken"]; got != "" && got != "rejected blocked" {
		t.Errorf("state %q", got)
	}
}

// TestBlockWaits: a block waits for a submit under way, whose filing it would miss.
func TestBlockWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	tx, err := e.s.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background()) //nolint:errcheck // after a failure
	if err := lockFilings(t.Context(), tx, testGuild); err != nil {
		t.Fatal(err)
	}
	var holder int
	if err := tx.QueryRow(t.Context(), "SELECT pg_backend_pid()").Scan(&holder); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.s.block(t.Context(), &Block{UserID: alice, By: adminID, At: e.clk.Now()}) }()
	for waits := false; !waits; {
		select {
		case err := <-done:
			t.Fatalf("blocked meanwhile: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
		// Not in tx, which would see the same activity each time.
		const q = "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1 = ANY (pg_blocking_pids(pid)))"
		if err := e.pool.QueryRow(t.Context(), q, holder).Scan(&waits); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// TestNothingPersonal: no request to GitHub names the member, who acted, or why they were blocked.
func TestNothingPersonal(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	first, second := e.filed("Broken"), e.filed("Other")
	call[Filing](e, "POST "+at(PathClose, first), CloseFiling{Comment: "No."})
	call[Filing](e, "POST "+at(PathRemove, second), map[string]any{})
	call[Filing](e, "POST "+at(PathRetry, e.failed("Third")), map[string]any{})
	call[Block](e, "POST "+PathBlocks, NewBlock{UserID: alice, Reason: "block reason"})
	e.workFor(time.Minute)
	e.gh.mu.Lock()
	sent := strings.Join(e.gh.bodies, "\n") + strings.Join(e.gh.reqs, "\n")
	e.gh.mu.Unlock()
	if !strings.Contains(sent, "Closed from Discord") || !strings.Contains(sent, "Text removed") {
		t.Fatal("the actions weren't sent")
	}
	for _, private := range []string{alice.String(), "user10", "admin", adminID.String() + `"`, testGuild.String() + `"`, "block reason"} {
		if strings.Contains(sent, private) {
			t.Errorf("%q was sent", private)
		}
	}
}

// TestDMOnce: every try of one outcome's DM is the same message to Discord, a retry's outcome another.
func TestDMOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.dms.state = cases.DMFailed
	e.gh.edit(func() { e.gh.plan = []string{"!422"} })
	e.file(alice, "Broken")
	e.clk.Advance(20 * time.Minute)
	e.workFor(10 * time.Minute)
	n := e.numberOf("Broken")
	e.dms.state = cases.DMSent
	e.workFor(time.Hour)
	first := slices.Clone(e.dms.nonces)
	if len(first) < 3 || len(slices.Compact(first)) != 1 || first[0] == "" || len(first[0]) > maxNonce {
		t.Fatalf("nonces %q", e.dms.nonces)
	}
	call[Filing](e, "POST "+at(PathRetry, n), map[string]any{})
	e.workFor(time.Minute)
	if last := e.dms.nonces[len(e.dms.nonces)-1]; last == first[0] {
		t.Errorf("the retry's outcome has the failure's nonce %q", last)
	}
	long := untold{filing: filing{number: 1 << 40}, finished: e.clk.Now().Add(250 * 365 * duration.Day)}
	if got := nonceOf(&long); len(got) > maxNonce {
		t.Errorf("nonce %q", got)
	}
}

// pressPosted presses the button of the message staff posted.
func (e *env) pressPosted(user snowflake.ID) shown {
	e.t.Helper()
	e.public = true
	defer func() { e.public = false }()
	return e.interact(3, user, `{"custom_id":"/github/filing/start","component_type":2}`, true)
}

func TestButton(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	const help, voice, hidden = 31, 32, 33
	text := func(id snowflake.ID, typ discord.ChannelType, guild snowflake.ID) {
		raw := fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","name":"help"}`, id, typ, guild)
		var ch discord.UnmarshalChannel
		if err := json.Unmarshal(raw, &ch); err != nil {
			t.Fatal(err)
		}
		gc, ok := ch.Channel.(discord.GuildChannel)
		if !ok {
			t.Fatalf("%T", ch.Channel)
		}
		e.disc.Caches.AddChannel(gc)
	}
	text(help, discord.ChannelTypeGuildText, testGuild)
	text(voice, discord.ChannelTypeGuildVoice, testGuild)
	text(hidden, discord.ChannelTypeGuildText, 999)
	e.admin = true
	in := NewButton{Channel: help, Once: "a"}
	b, summary := call[Button](e, "POST "+PathButton, in)
	call[Button](e, "POST "+PathButton, in) // pressed twice
	if !strings.HasPrefix(b.URL, "https://discord.com/channels/100/31/") || summary != "post issue button in #help" {
		t.Errorf("%+v %q", b, summary)
	}
	sent := e.rest.Created()
	if len(sent) != 2 || sent[0].Message.Nonce == "" || sent[0].Message.Nonce != sent[1].Message.Nonce || !sent[0].Message.EnforceNonce ||
		len(sent[0].Message.Nonce) > maxNonce || sent[0].Message.AllowedMentions == nil {
		t.Errorf("sent %+v", sent)
	}
	for _, id := range []snowflake.ID{voice, hidden, 34, 0} {
		if _, _, texts := e.refused("POST "+PathButton, NewButton{Channel: id, Once: "b"}); texts["channel"] != "Pick a text channel." {
			t.Errorf("channel %d: %q", id, texts)
		}
	}
	e.admin = false // who can't see the channel
	if _, _, texts := e.refused("POST "+PathButton, NewButton{Channel: help, Once: "c"}); texts["channel"] != "Pick a text channel." {
		t.Errorf("a hidden channel: %q", texts)
	}
	e.admin = true
	e.rest.Fail(discordtest.MethodCreateMessage, &rest.Error{Code: rest.JSONErrorCodeLackPermissionsToPerformAction})
	if _, _, texts := e.refused("POST "+PathButton, NewButton{Channel: help, Once: "d"}); texts["channel"] != "The bot can't post there." {
		t.Errorf("no permission: %q", texts)
	}

	// The message stays: what follows is the member's own.
	m := e.pressPosted(alice)
	if m.modal == nil {
		t.Fatalf("pressed: %+v", m)
	}
	e.public = true
	got := e.fill(alice, m.modal, true, "Broken", "x")
	e.public = false
	if got.kind != discord.InteractionResponseTypeCreateMessage || got.buttons["Send"] == "" {
		t.Errorf("the page from the button: %+v", got)
	}
	if got := e.pressPosted(alice); got.kind != discord.InteractionResponseTypeCreateMessage || !strings.HasPrefix(got.text, textLeft) {
		t.Errorf("pressed with a draft: %+v", got)
	}
}

// TestShadow: in Shadow nothing changes on Discord or GitHub from the dashboard either.
func TestShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	filed, failed := e.filed("Broken"), e.failed("Other")
	e.s.EnterShadow()
	e.gh.requests()
	for route, body := range map[string]any{
		at(PathClose, filed): CloseFiling{}, at(PathRemove, filed): struct{}{}, at(PathRetry, failed): struct{}{}, PathButton: NewButton{Channel: 31, Once: "a"},
	} {
		if _, _, texts := e.refused("POST "+route, body); texts[""] != "GitHub is in Shadow." {
			t.Errorf("%s: %q", route, texts)
		}
	}
	if len(e.writes()) != 0 || len(e.rest.Created()) != 0 {
		t.Error("something was written")
	}
	if f, _ := call[Filing](e, "GET "+at(PathFiling, filed), nil); len(f.Actions) != 0 {
		t.Errorf("actions %q", f.Actions)
	}
}

func TestFilings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.set.MemberDaily = 20
	for _, title := range []string{"A", "B", "C"} {
		e.filed(title)
	}
	e.failed("D")
	e.set.Mode = ModeTrusted
	e.acc.only = []snowflake.ID{bob}
	e.file(bob, "E")
	e.set.Mode = ModeOff
	e.work()
	list := func(query string) (titles string, l Filings) {
		t.Helper()
		l, _ = call[Filings](e, "GET "+PathFilings+query, nil)
		for i := range l.Items {
			titles += l.Items[i].Title
		}
		return titles, l
	}
	for query, want := range map[string]string{
		"": "EDCBA", "?state=filed": "CBA", "?state=failed": "D", "?state=waiting": "E", "?member=" + bob.String(): "E", "?form=Bug&state=filed": "CBA", "?form=None": "",
	} {
		if got, _ := list(query); got != want {
			t.Errorf("%s: %s, want %s", query, got, want)
		}
	}
	got, l := list("?limit=2")
	if got != "ED" || l.Items[0].Problem != "Waiting: filing is off." || l.Items[1].State != StageFailed || !slices.Equal(l.Forms, []string{"Bug"}) {
		t.Errorf("%s %+v", got, l)
	}
	if got, l = list("?limit=2&before=" + l.Next); got != "CB" {
		t.Errorf("page 2 %s", got)
	}
	if got, l = list("?limit=2&before=" + l.Next); got != "A" || l.Next != "" || l.Items[0].URL != "https://github.com/Example/App/issues/100" {
		t.Errorf("page 3 %s %+v", got, l)
	}
	for _, bad := range []string{"?state=x", "?member=x", "?x=1", "?before=x", "?form=a&form=b", "?form=%00"} {
		if status, _, _ := e.refused("GET "+PathFilings+bad, nil); status != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, status)
		}
	}
	for _, bad := range []string{"0", "x", "99"} {
		if status, _, _ := e.refused("GET "+at(PathFiling, bad), nil); status != http.StatusNotFound {
			t.Errorf("%s: %d", bad, status)
		}
	}
}

// TestBlockPages: blocks of the same moment stay apart over the pages.
func TestBlockPages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	want := []snowflake.ID{}
	for id := snowflake.ID(1); id <= 5; id++ {
		call[Block](e, "POST "+PathBlocks, NewBlock{UserID: id})
		want = append([]snowflake.ID{id}, want...)
	}
	got := make([]snowflake.ID, 0, len(want))
	next := ""
	for range 3 {
		l, _ := call[Blocks](e, "GET "+PathBlocks+"?limit=2"+next, nil)
		for _, b := range l.Items {
			got = append(got, b.UserID)
		}
		next = "&before=" + l.Next
	}
	if !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// TestTestEachRepository: one that GitHub doesn't answer for keeps none of the others from being cleared.
func TestTestEachRepository(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusUnavailableForLegalReasons, http.StatusBadGateway} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.connect(tokenA, "example/app", "example/docs")
			e.sql(`UPDATE github_filing_targets SET state = 'refused'`)
			e.gh.edit(func() { e.gh.status["/repos/example/app"], e.gh.status["/repos/Example/App"] = status, status })
			c, _ := call[Checked](e, "POST "+PathTest, map[string]any{})
			if c.OK || c.Targets[0].Problem != "GitHub isn't answering" || c.Targets[1].Problem != "" || c.Targets[1].Opens != OpensYes {
				t.Errorf("%+v", c)
			}
			a, _ := call[Account](e, "GET "+PathAccount, nil)
			if a.Targets[0].Problem == "" || a.Targets[1].Problem != "" {
				t.Errorf("stored %+v", a.Targets)
			}
			// What is entered has to be known.
			if s, _, _ := e.refused("POST "+PathCheck, tokenBody(tokenA, 0, "example/app", "example/docs")); s != http.StatusServiceUnavailable {
				t.Errorf("check: %d", s)
			}
		})
	}
	t.Run("can't tell whether issues open", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.connect(tokenA, "example/app")
		e.sql(`UPDATE github_filing_targets SET state = 'refused'`)
		e.gh.edit(func() { e.gh.issues = http.StatusBadGateway })
		if c, _ := call[Checked](e, "POST "+PathTest, map[string]any{}); c.OK || c.Targets[0].Problem == "" {
			t.Errorf("%+v", c)
		}
		if a, _ := call[Account](e, "GET "+PathAccount, nil); a.Targets[0].Problem == "" {
			t.Error("cleared without an answer")
		}
	})
}

// TestStaffPseudo: every text of staff's answers comes from the catalog.
func TestStaffPseudo(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	n := e.failed("Broken")
	e.s.Locales = i18ntest.Fixed{Printer: i18ntest.Pseudo(t)}
	f, _ := call[Filing](e, "GET "+at(PathFiling, n), nil)
	i18ntest.NoEnglish(t, f.Problem)
	_, _, texts := e.refused("POST "+at(PathClose, n), CloseFiling{})
	i18ntest.NoEnglish(t, texts[""])
	mc := e.s.startMessage()
	row, _ := mc.Components[0].(discord.ActionRowComponent)
	button, _ := row.Components[0].(discord.ButtonComponent)
	i18ntest.NoEnglish(t, button.Label)
}
