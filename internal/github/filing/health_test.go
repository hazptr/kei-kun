package filing

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// TestLateFailure: health counts an issue by when it failed, not by when it was submitted.
func TestLateFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	e.set.Mode = ModeOff
	e.workFor(25 * time.Hour)
	e.set.Mode = ModeOn
	e.gh.edit(func() { e.gh.plan = []string{"!422"} })
	e.workFor(time.Minute)
	if got := e.problems(); !slices.Equal(got, []string{"1 issue not filed in the last day"}) {
		t.Errorf("problems %q", got)
	}
	e.clk.Advance(outcomesFor)
	if got := e.problems(); len(got) != 0 {
		t.Errorf("problems a day later %q", got)
	}
}

// TestCheckOneFails: a repository GitHub doesn't answer for is named, and the account and the other
// repositories are checked all the same.
func TestCheckOneFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready2()
	e.gh.edit(func() {
		e.gh.status["/repos/Example/App"] = http.StatusUnavailableForLegalReasons
		e.gh.repos[1].archived = true
	})
	e.clk.Advance(checkEvery)
	for range failingAfter {
		e.step()
		e.clk.Advance(retryEvery)
	}
	want := []string{"example/docs: Archived. Unarchive it.", "Example/App: GitHub isn't answering"}
	if got := e.problems(); !slices.Equal(got, want) {
		t.Errorf("problems %q, want %q", got, want)
	}
	ts, err := listTargets(t.Context(), e.pool, testGuild)
	if err != nil || len(ts) != 2 || ts[0].role != RoleTriage || ts[0].problem != "" {
		t.Errorf("stored %+v, %v, want the silent one as it was", ts, err)
	}
	e.gh.edit(func() { clear(e.gh.status) })
	e.step()
	if got := e.problems(); !slices.Equal(got, want[:1]) {
		t.Errorf("problems once it answers %q", got)
	}
}

// TestHealth: what filing adds to the module's health in each state of the account, its targets, its
// forms and the previous token.
func TestHealth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	none := e.health()
	e.connect(tokenA, "example/app", "example/docs")
	e.step()
	connected := e.health()
	e.set.Forms = []FormRef{{Form: "other/app/bug.yml"}, {Form: "example/app/gone.yml"}}
	forms := e.health()
	e.set.Forms = nil
	e.gh.edit(func() { e.gh.status["/repositories/11/contents/.github/ISSUE_TEMPLATE"] = http.StatusForbidden })
	for range failingAfter {
		e.clk.Advance(formsEvery)
		e.step()
	}
	unread := e.health()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var down core.Health
	e.s.Health(ctx, &down)

	filing := newEnv(t)
	filing.gh.repos[0].files["bug.yml"] = "labels: [Bug]\n" + simpleForm
	filing.gh.repos[0].role = "pull"
	filing.ready()
	filing.gh.edit(func() { filing.gh.plan, filing.gh.unlabels = []string{"!422", ""}, true })
	for _, title := range []string{"Refused", "Unlabelled", "Held"} {
		filing.file(alice, title)
	}
	filing.set.ServerHourly, filing.set.ServerDaily = 1, 1
	filing.workFor(time.Minute)
	filing.set.ServerHourly, filing.set.ServerDaily = 0, 0
	waiting := filing.health()
	filing.clk.Advance(waitsLong)
	late := filing.health()
	filing.set.Mode = ModeOff
	off := filing.health()

	account := func(state State, expires time.Duration, failures int) core.Health {
		s := New(Deps{Now: e.clk.Now})
		s.failures, s.failing = failures, &statusError{code: http.StatusBadGateway}
		var h core.Health
		s.accountHealth(&account{login: "project-bot", state: state, expires: e.clk.Now().Add(expires)}, &h)
		return h
	}
	previous := func(state RevocationState) core.Health {
		what, _ := revocationProblem(&revocation{login: "project-bot", state: state}, e.clk.Now())
		var h core.Health
		h.Add(pageProblem(core.Literal("@project-bot"), what))
		return h
	}
	targets := func() (h core.Health) {
		for _, p := range []problem{
			problemNotFound, problemForbidden, problemMoved, problemReplaced, problemPrivate, problemArchived,
			problemIssuesOff, problemRefused,
		} {
			h.Add(pageProblem(core.Literal("example/app"), p.msg()))
		}
		return h
	}
	healthtest.Golden(t, []healthtest.Case{
		{Name: "no account", Health: none},
		{Name: "connected", Health: connected},
		{Name: "forms not offered", Health: forms},
		{Name: "forms unread", Health: unread},
		{Name: "issues waiting", Health: waiting},
		{Name: "issues waiting long", Health: late},
		{Name: "filing off", Health: off},
		{Name: "database down", Health: down},
		{Name: "token rejected", Health: account(StateRejected, 0, 0)},
		{Name: "token unreadable", Health: account(StateUnreadable, 0, 0)},
		{Name: "token expiring", Health: account(StateOK, 24*time.Hour, 0)},
		{Name: "account check failing", Health: account(StateOK, 90*24*time.Hour, failingAfter)},
		{Name: "previous token late", Health: previous(RevocationStateRunning)},
		{Name: "previous token kept", Health: previous(RevocationStateFailed)},
		{Name: "previous token unreadable", Health: previous(RevocationStateUnreadable)},
		{Name: "targets unavailable", Health: targets()},
	})
}
