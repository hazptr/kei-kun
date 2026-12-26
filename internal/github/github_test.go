package github

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The states that read nothing; the rest are in TestSyncHealth.
func TestHealthOff(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name         string
		s            Settings
		token        string
		problem      string
		repositories string
	}{
		{"no repositories, no token", DefaultSettings(), "", "", "None"},
		{"no repositories, token", DefaultSettings(), "x", "", "None"},
		{"repositories, no token", validSettings(), "", "No GitHub token. Set GITHUB_TOKEN", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := New(Deps{
				Settings: core.Fixed(tt.s), GuildID: testGuild, Token: tt.token, Issues: extissues.New(), Would: &shadowlogtest.Log{},
				Now: newClock().Now, Log: slog.New(slog.DiscardHandler),
			})
			if got := m.Health(t.Context()); healthtest.Problems(&got) != tt.problem || healthtest.Figure(&got, "Repositories") != tt.repositories {
				t.Errorf("Health = %s", healthtest.Text(&got))
			}
		})
	}
}

// Filing's job runs without GITHUB_TOKEN: it has an account of its own.
func TestFilingJobs(t *testing.T) {
	t.Parallel()
	m := New(Deps{
		Settings: core.Fixed(DefaultSettings()), GuildID: testGuild, Issues: extissues.New(), Filing: filing.New(filing.Deps{}),
		Would: &shadowlogtest.Log{}, Now: time.Now, Log: slog.New(slog.DiscardHandler),
	})
	if jobs := m.Jobs(); len(jobs) != 2 || jobs[0].Name != "filing" || jobs[1].Name != "filing-send" {
		t.Errorf("jobs without GITHUB_TOKEN: %v", jobs)
	}
	m.inShadow = true
	if jobs := m.Jobs(); len(jobs) != 1 || jobs[0].Name != "filing" {
		t.Errorf("jobs in Shadow: %v", jobs)
	}
}

// Fix notices and filing in one module: the jobs, routes and health of both.
func TestFixedWithFiling(t *testing.T) {
	t.Parallel()
	h := newFixHarness(t)
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO github_filing_account
		(guild_id, account_id, login, connected_by, connected_at, checked_at)
		VALUES ($1, 7, 'issue-bot', 1, now(), now())`, int64(testGuild)); err != nil {
		t.Fatal(err)
	}
	h.m.filing = filing.New(filing.Deps{Pool: h.pool, GuildID: testGuild, Now: h.clk.Now, Log: slog.New(slog.DiscardHandler)})

	names := make([]string, 0, 6)
	for _, j := range h.m.Jobs() {
		names = append(names, j.Name)
	}
	if got := strings.Join(names, " "); got != "filing filing-send sync actions catalog fixes" {
		t.Errorf("jobs = %s", got)
	}
	sec, err := webapi.Collect(h.m)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{PathFixes, filing.PathAccount, filing.PathForms} {
		if !slices.ContainsFunc(sec.Endpoints, func(e webapi.Endpoint) bool { return e.Path == path }) {
			t.Errorf("no route %s", path)
		}
	}
	h.edit(func(s *Settings) { s.Fixed = FixedTrial })
	got := h.m.Health(h.ctx)
	if healthtest.Figure(&got, "Filing account") != "@issue-bot" || !slices.Contains(got.Silent, "github.fixed") ||
		!slices.ContainsFunc(got.Groups, func(g core.Group) bool { return g.Title != nil && healthtest.Value(g.Title) == "Fix notices" }) {
		t.Errorf("health = %s, silent %v", healthtest.Text(&got), got.Silent)
	}
}
