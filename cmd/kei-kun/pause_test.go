package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extannounce"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extlookup"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/githubapi"
	"github.com/hazptr/kei-kun/internal/healthtest"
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
	cfg.CLISocket = "" // none
	cfg.GitHubToken = "tok"
	set := defaultSettings(t)
	gs := github.DefaultSettings()
	gs.Repositories = []github.Repository{{Repo: "example-org/app"}}
	gs.References, gs.ReferenceChannels = true, []snowflake.ID{1215000000000000060}
	set.github.src = core.Fixed(gs)
	until := time.Date(2026, 12, 1, 13, 5, 0, 0, time.UTC)
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, testdb.Pool(t), i18ntest.Catalog(t), discordtest.Client(&discordtest.Rest{}),
		readyGateway{}, boundGuard(t, discordtest.GuildID), pendingReset{until}, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	h := built.host
	seen := map[string]bool{}
	for _, row := range h.Health(t.Context()) {
		if row.Module != "antispam" && row.Module != "github" {
			continue
		}
		seen[row.Module] = true
		if !slices.ContainsFunc(row.Health.Problems, func(p core.Problem) bool {
			return p.Text.English() == "Paused: Discord's rate limit" && p.Retry.Equal(until)
		}) {
			t.Errorf("%s: %s; want paused until %s", row.Module, healthtest.Text(&row.Health), until)
		}
	}
	if !seen["antispam"] || !seen["github"] {
		t.Errorf("rows seen %v, want antispam and github", seen)
	}
}

// repoDeps are the dependencies of the modules that follow repositories.
func repoDeps(t *testing.T, cfg Config, set botSettings, pool *pgxpool.Pool, client *bot.Client, issues *extissues.Service) featureDeps {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	return featureDeps{
		cfg: cfg, guild: discordtest.GuildID, set: set, pool: pool, client: client, acc: testAccess(t, discordtest.GuildID),
		idx: newIndex(cfg, discordtest.GuildID, set, testText(t), pool, log), issues: issues, github: newGitHub(cfg, log), global: pendingReset{},
		members: boundGuard(t, discordtest.GuildID), log: log,
	}
}

// TestRepoModulesIssues: /ext reads the open issues from the service github's catalog job
// publishes them to, and from the same one, empty, when github's group is invalid
// (settings.Unavailable stands in).
func TestRepoModulesIssues(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.GitHubToken = "tok"
	pool, client := testdb.Pool(t), discordtest.Client(&discordtest.Rest{})
	issues := extissues.New()
	set := defaultSettings(t)
	build := func() (lookup, gh built) {
		fb, d := testFeatureBuild(t, set, client, nil), repoDeps(t, cfg, set, pool, client, issues)
		return extlookupModule(fb, d), githubModule(fb, d)
	}
	lookup, gh := build()
	e, isLookup := lookup.module.(*extlookup.Module)
	g, isGitHub := gh.module.(*github.Module)
	if !isLookup || !isGitHub || gh.step == nil || gh.page == nil {
		t.Fatalf("extlookup %+v, github %+v", lookup, gh)
	}
	if e.IssueFinder() != extlookup.IssueFinder(issues) {
		t.Errorf("issue finder %#v, want the shared service", e.IssueFinder())
	}
	before := issues.Current()
	jobs := g.Jobs()
	at := slices.IndexFunc(jobs, func(j core.Job) bool { return j.Name == "catalog" })
	if at < 0 {
		t.Fatalf("jobs %v, want catalog", jobs)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- jobs[at].Run(ctx) }()
	for issues.Current() == before {
		select {
		case err := <-done:
			t.Fatalf("catalog job ended with nothing published: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("catalog job: %v", err)
	}
	set.github = group[github.Settings]{problems: []core.FieldError{core.ErrText("github.repositories", "invalid")}}
	lookup, gh = build()
	if e, isLookup = lookup.module.(*extlookup.Module); !isLookup || !isStandIn(gh.module) || gh.step != nil || gh.page != nil {
		t.Fatalf("with github invalid: extlookup %+v, github %+v", lookup, gh)
	}
	if e.IssueFinder() != extlookup.IssueFinder(issues) {
		t.Errorf("with github invalid: issue finder %#v, want the shared service", e.IssueFinder())
	}
}

// TestGitHubClientShared: with the github module Off, extlookup has the one client for GITHUB_TOKEN, which
// it reports on for an extension repository with a source.
func TestGitHubClientShared(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.GitHubToken = "tok"
	set := defaultSettings(t)
	set.modes = allModes(core.ModeOn)
	set.modes["github"] = core.ModeOff
	ex := extindex.DefaultSettings()
	ex.Repositories = []extindex.Repository{{URL: "https://repo.example.org/index.json", Link: extindex.LinkNone, Source: "example-org/app"}}
	set.extensions = group[extindex.Settings]{src: core.Fixed(ex)}
	client := discordtest.Client(&discordtest.Rest{})
	fb, d := testFeatureBuild(t, set, client, nil), repoDeps(t, cfg, set, nil, client, extissues.New())
	d.github = githubapi.NewClientAt(refusing{}, &url.URL{Scheme: "https", Host: "api.example.org"}, "tok", "test", time.Now, d.log)
	e, ok := extlookupModule(fb, d).module.(*extlookup.Module)
	if gh := githubModule(fb, d); !ok || !isStandIn(gh.module) {
		t.Fatalf("extlookup %v, github %+v", ok, gh)
	}
	if h := e.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("health before: %+v", h)
	}
	if _, err := d.github.Repo(t.Context(), "example-org/app", 0); !errors.Is(err, githubapi.ErrTokenRejected) {
		t.Fatalf("err = %v, want the token rejected", err)
	}
	if h := e.Health(t.Context()); h.Worst() != core.StateDegraded || h.Problems[0].Text.English() != "GitHub token rejected" {
		t.Errorf("health: %+v, want the token rejected", h)
	}
}

// refusing is GitHub refusing the token.
type refusing struct{}

func (refusing) Do(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: http.NoBody}, nil
}

// TestRepoModulesIndexAlwaysBuilt: the extension index is built and registered whatever its
// group's state, ahead of its consumers (ADR 0017 §3); extannounce stands down alone while its
// own group is invalid, and extlookup while its own is.
func TestRepoModulesIndexAlwaysBuilt(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	cfg.CLISocket = "" // none
	set := defaultSettings(t)
	set.extensions = group[extindex.Settings]{problems: []core.FieldError{core.ErrText("extensions.interval", "x")}}
	set.extannounce = group[extannounce.Settings]{problems: []core.FieldError{core.ErrText("extannounce.channel", "x")}}
	set.extlookup = group[extlookup.Settings]{problems: []core.FieldError{core.ErrText("extlookup.answers", "x")}}
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, testdb.Pool(t), i18ntest.Catalog(t), discordtest.Client(&discordtest.Rest{}),
		readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	mods := built.host.Modules()
	at := slices.IndexFunc(mods, func(m core.Module) bool { return m.Name() == "extensions" })
	if at < 0 || at+3 >= len(mods) {
		t.Fatalf("extensions at %d of %d modules", at, len(mods))
	}
	mods = mods[at : at+4]
	names := make([]string, len(mods))
	for i, m := range mods {
		names[i] = m.Name()
	}
	if want := []string{"extensions", "extannounce", "extlookup", "github"}; !slices.Equal(names, want) {
		t.Fatalf("modules %v, want %v", names, want)
	}
	idx, ok := mods[0].(*extindex.Service)
	if !ok {
		t.Fatalf("first module %T, want the index", mods[0])
	}
	if _, ok := mods[1].(*extannounce.Module); ok {
		t.Errorf("extannounce built with its group invalid")
	}
	if _, ok := mods[2].(*extlookup.Module); ok {
		t.Errorf("extlookup built with its group invalid")
	}
	if h := idx.Health(t.Context()); h.Worst() != core.StateDown {
		t.Errorf("index health %+v, want Down", h)
	}
}
