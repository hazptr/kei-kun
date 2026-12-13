package main

import (
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extrepos"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// pendingReset is a global reset that never passes.
type pendingReset struct{ until time.Time }

func (p pendingReset) Until() time.Time { return p.until }

// TestBuildHostGlobal: buildHost hands its global limit to every action queue, anti-spam's and
// github's replies: with a reset pending both report it paused. The host isn't started: health
// alone reads the queues.
func TestBuildHostGlobal(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	cfg.GitHubToken = "tok"
	set := defaultSettings()
	gs := github.DefaultSettings()
	gs.Repositories = []github.Repository{{Repo: "example-org/app"}}
	gs.References, gs.ReferenceChannels = true, []snowflake.ID{1215000000000000060}
	set.github.src = core.Fixed(gs)
	until := time.Date(2026, 12, 1, 13, 5, 0, 0, time.UTC)
	h, _, _, err := buildHost(cfg, discordtest.GuildID, set, testdb.Pool(t), i18ntest.Catalog(t), discordtest.Client(&discordtest.Rest{}),
		readyGateway{}, boundGuard(t, discordtest.GuildID), pendingReset{until}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	want := "until " + until.Format(time.RFC3339)
	seen := map[string]bool{}
	for _, row := range h.Health(t.Context()) {
		if row.Module != "antispam" && row.Module != "github" {
			continue
		}
		seen[row.Module] = true
		var paused string
		for _, f := range row.Health.Fields {
			if f.Name == "Paused" {
				paused = f.Value
			}
		}
		if paused != want || !strings.Contains(row.Health.Detail, "paused: global rate limit until ") {
			t.Errorf("%s: Paused %q, detail %q; want %q and paused", row.Module, paused, row.Health.Detail, want)
		}
	}
	if !seen["antispam"] || !seen["github"] {
		t.Errorf("rows seen %v, want antispam and github", seen)
	}
}

// TestRepoModulesIssueFinder: repoModules hands the github module to extrepos as /ext's issue
// finder, and an untyped nil when github's group is invalid (settings.Unavailable stands in).
func TestRepoModulesIssueFinder(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.GitHubToken = "tok"
	pool, client := testdb.Pool(t), discordtest.Client(&discordtest.Rest{})
	find := func(mods []core.Module) (*extrepos.Module, *github.Module) {
		var e *extrepos.Module
		var g *github.Module
		for _, m := range mods {
			switch m := m.(type) {
			case *extrepos.Module:
				e = m
			case *github.Module:
				g = m
			}
		}
		return e, g
	}
	set := defaultSettings()
	mods, step := repoModules(cfg, discordtest.GuildID, set, pool, client, pendingReset{}, slog.New(slog.DiscardHandler))
	e, g := find(mods)
	if e == nil || g == nil || step == nil {
		t.Fatalf("modules %v, step %v", mods, step)
	}
	if f, ok := e.IssueFinder().(*github.Module); !ok || f != g {
		t.Errorf("issue finder %#v, want the github module", e.IssueFinder())
	}
	set.github = group[github.Settings]{problems: []core.FieldError{core.ErrText("github.repositories", "invalid")}}
	mods, step = repoModules(cfg, discordtest.GuildID, set, pool, client, pendingReset{}, slog.New(slog.DiscardHandler))
	if e, g = find(mods); e == nil || g != nil || step != nil {
		t.Fatalf("with github invalid: modules %v, step %v", mods, step)
	}
	if f := e.IssueFinder(); f != nil {
		t.Errorf("with github invalid: issue finder %#v, want nil", f)
	}
}
