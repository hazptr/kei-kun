package github

import (
	"log/slog"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/healthtest"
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
			m := New(core.Fixed(tt.s), nil, testGuild, nil, tt.token, nil, extissues.New(), Discord{}, nil, newClock().now, slog.New(slog.DiscardHandler))
			if got := m.Health(t.Context()); healthtest.Problems(&got) != tt.problem || healthtest.Figure(&got, "Repositories") != tt.repositories {
				t.Errorf("Health = %s", healthtest.Text(&got))
			}
		})
	}
}

// Filing's job runs without GITHUB_TOKEN: it has an account of its own.
func TestFilingJobs(t *testing.T) {
	t.Parallel()
	m := New(core.Fixed(DefaultSettings()), nil, testGuild, nil, "", nil, extissues.New(), Discord{}, filing.New(filing.Deps{}), time.Now, slog.New(slog.DiscardHandler))
	if jobs := m.Jobs(); len(jobs) != 2 || jobs[0].Name != "filing" || jobs[1].Name != "filing-send" {
		t.Errorf("jobs without GITHUB_TOKEN: %v", jobs)
	}
	m.inShadow = true
	if jobs := m.Jobs(); len(jobs) != 1 || jobs[0].Name != "filing" {
		t.Errorf("jobs in Shadow: %v", jobs)
	}
}
