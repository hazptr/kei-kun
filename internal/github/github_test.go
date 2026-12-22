package github

import (
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/github/filing"
)

// The states that read nothing; the rest are in TestSyncHealth.
func TestHealthOff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		s     Settings
		token string
		want  core.Health
	}{
		{"no repositories, no token", DefaultSettings(), "", core.Health{Detail: "Off"}},
		{"no repositories, token", DefaultSettings(), "x", core.Health{Detail: "Off"}},
		{"repositories, no token", validSettings(), "", core.Health{State: core.StateDegraded, Detail: "No token"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := New(core.Fixed(tt.s), nil, testGuild, nil, tt.token, nil, extissues.New(), Discord{}, nil, newClock().now, slog.New(slog.DiscardHandler))
			if got := m.Health(t.Context()); got.State != tt.want.State || got.Detail != tt.want.Detail || got.Fields != nil {
				t.Errorf("Health = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestFilingHealth: filing's health joins the index's; without GITHUB_TOKEN and repositories an
// account keeps the module from reading Off, and No token shows only for the index.
func TestFilingHealth(t *testing.T) {
	t.Parallel()
	account := core.Field{Name: "Filing account", Value: "@bot"}
	for name, c := range map[string]struct {
		index core.Health
		f     filing.Health
		idle  bool
		want  core.Health
	}{
		"nothing":   {core.Health{Detail: "Off"}, filing.Health{}, true, core.Health{Detail: "Off"}},
		"connected": {core.Health{Detail: "Off"}, filing.Health{Connected: true, Fields: []core.Field{account}}, true, core.Health{Fields: []core.Field{account}}},
		"problem": {
			core.Health{Detail: "Off"},
			filing.Health{Connected: true, Problems: []string{"a", "b"}},
			true,
			core.Health{State: core.StateDegraded, Detail: "a, b"},
		},
		"no token too": {
			core.Health{State: core.StateDegraded, Detail: "No token"},
			filing.Health{Connected: true, Problems: []string{"a"}},
			false,
			core.Health{State: core.StateDegraded, Detail: "No token, a"},
		},
		"settings invalid": {
			core.Health{Detail: "Off"}, filing.Health{Problems: []string{"a"}}, true, core.Health{State: core.StateDegraded, Detail: "a"},
		},
	} {
		withFiling(&c.index, c.f, c.idle)
		if !reflect.DeepEqual(c.index, c.want) {
			t.Errorf("%s: %+v, want %+v", name, c.index, c.want)
		}
	}
	m := New(core.Fixed(DefaultSettings()), nil, testGuild, nil, "", nil, extissues.New(), Discord{}, filing.New(filing.Deps{}), time.Now, slog.New(slog.DiscardHandler))
	if jobs := m.Jobs(); len(jobs) != 1 || jobs[0].Name != "filing" {
		t.Errorf("jobs without GITHUB_TOKEN: %v", jobs)
	}
}
