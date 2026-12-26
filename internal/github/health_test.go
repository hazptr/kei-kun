package github

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// refused is a client whose token GitHub rejected.
func refused(tb testing.TB) *githubapi.Client {
	tb.Helper()
	g, c, _ := newGHFake(tb)
	g.setFail("/repos/example-org/app", http.StatusUnauthorized)
	if _, err := c.Repo(tb.Context(), "example-org/app", 0); !errors.Is(err, githubapi.ErrTokenRejected) {
		tb.Fatalf("err = %v, want the token rejected", err)
	}
	return c
}

// TestHealth: the index, the hints and the replies in each state.
func TestHealth(t *testing.T) {
	t.Parallel()
	h := newHintsHarness(t)
	s := h.set.Current()
	s.References, s.ReferenceChannels = true, []snowflake.ID{hintChan}
	h.set.Set(s)
	well := h.m.Health(h.ctx)
	h.m.limits.pause(hintChan, h.clk.Now())
	accepted := h.m.client
	h.m.client = refused(t)
	rejected := h.m.Health(h.ctx)
	h.m.client = accepted
	s.Hints = HintsTrial
	h.set.Set(s)
	h.post(hintMsg(1, hintChan2, member, "Example Scans is broken"))
	trial := h.m.Health(h.ctx)
	fixedOn, fixedTrial, fixedBad := fixedHealth(t)
	ctx, cancel := context.WithCancel(h.ctx)
	cancel()
	down := h.m.Health(ctx)
	matched := s.Repositories
	s.Repositories = slices.Clone(matched)
	for i := range s.Repositories {
		s.Repositories[i].Match = MatchOff
	}
	h.set.Set(s)
	noMatch := h.m.Health(h.ctx)
	s.Hints = HintsOff
	h.set.Set(s)
	noHints := h.m.Health(h.ctx)
	s.Repositories = nil
	h.set.Set(s)
	none := h.m.Health(h.ctx)

	healthtest.Golden(t, []healthtest.Case{
		{Name: "well", Health: well},
		{Name: "token rejected, a channel paused", Health: rejected},
		{Name: "hints on trial", Health: trial},
		{Name: "fixed replies", Health: fixedOn},
		{Name: "fixed replies on trial", Health: fixedTrial},
		{Name: "fixed replies that can't work", Health: fixedBad},
		{Name: "database down", Health: down},
		{Name: "hints without extension issues", Health: noMatch},
		{Name: "no hints, no extension issues", Health: noHints},
		{Name: "no repositories", Health: none},
		{Name: "repositories", Health: repositoriesHealth(h.clk.Now())},
		{Name: "extension settings not valid", Health: hintsHealth(nil, 0, false)},
		{Name: "no extension repositories", Health: hintsHealth(nil, 0, true)},
		{Name: "no extensions", Health: hintsHealth(&catalogBuild{exts: extissues.NewCatalog(nil, nil)}, 1, true)},
	})
}

// fixedHealth is the health of fixed replies after one, on trial, and with everything wrong.
func fixedHealth(t *testing.T) (on, trial, bad core.Health) {
	t.Helper()
	h := newFixHarness(t)
	h.say(hintChan, fixA, "#1 #3")
	h.closeIssue(3, "completed", "pr")
	h.fixed()
	h.fixes(0)
	on = h.m.Health(h.ctx)
	h.edit(func(s *Settings) { s.Fixed = FixedTrial })
	trial = h.m.Health(h.ctx)
	h.edit(func(s *Settings) { s.Fixed, s.Repositories[0].Match = FixedOn, MatchOff })
	h.cat.configure(true, false)
	h.m.queryFails[appRepo] = queryFailsShown
	return on, trial, h.m.Health(h.ctx)
}

// repositoriesHealth is the health of a repository in each state.
func repositoriesHealth(now time.Time) core.Health {
	next := now.Add(time.Hour)
	in := &indexState{rate: &githubapi.Rate{Limit: 5000, Remaining: 4210, Reset: next}, resyncs: map[string]resyncFail{
		"example-org/check": {n: 3, reason: "HTTP 503", next: next, since: now.Add(-25 * time.Hour)},
	}}
	var confs []Repository
	add := func(r repoRow) {
		if r.State == "" {
			r.State = stateOK
		}
		confs, in.rows = append(confs, Repository{Repo: r.Repo}), append(in.rows, r)
	}
	add(repoRow{Repo: "example-org/new", State: stateRenamed, FullName: "Example-Org/Newer"})
	add(repoRow{Repo: "example-org/moved", State: stateMoved})
	add(repoRow{Repo: "example-org/private", State: statePrivate})
	add(repoRow{Repo: "example-org/gone", State: stateNotFound})
	add(repoRow{Repo: "example-org/quiet", State: stateIssuesDisabled})
	add(repoRow{Repo: "example-org/busy", Failures: 3, LastError: "HTTP 503", NextAt: &next})
	add(repoRow{Repo: "example-org/capped", Capped: true})
	add(repoRow{Repo: "example-org/first", Since: &now, Cursor: "x", Pages: 4})
	add(repoRow{Repo: "example-org/check"})
	var h core.Health
	reposHealth(&h, confs, in, now)
	return h
}

func hintsHealth(c *catalogBuild, n int, valid bool) core.Health {
	var h core.Health
	catalogHealth(c, n, valid, HintsOn, &h)
	return h
}
