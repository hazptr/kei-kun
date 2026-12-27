package main

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/autoresp"
	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/clisock"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingscli"
	"github.com/hazptr/kei-kun/internal/sticky"
	"github.com/hazptr/kei-kun/internal/tags"
)

// startSocketHost is the host main builds, without a web server, on the database and socket get names:
// auto responses, tags, stickies, levels and more On, a channel and a role, the stored settings registered as at a start.
func startSocketHost(t *testing.T, get func(string) string, more ...string) *shadowHost {
	t.Helper()
	m := base()
	m["DATABASE_URL"], m["CLI_SOCKET"] = get("DATABASE_URL"), get("CLI_SOCKET")
	cfg, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	pool := openPool(t, cfg.DatabaseURL)
	s := &shadowHost{pool: pool, rest: &discordtest.Rest{}, logs: &logtest.Log{}}
	set := registeredSettings(t, pool, core.ModeOff)
	maps.Copy(set.modes, map[string]core.Mode{autoresp.Name: core.ModeOn, "tags": core.ModeOn, sticky.Name: core.ModeOn, "levels": core.ModeOn})
	for _, name := range more {
		set.modes[name] = core.ModeOn
	}
	s.client = discordtest.Client(s.rest)
	s.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}})
	s.client.Caches.AddChannel(textChannel(t, shadowChat))
	s.client.Caches.AddRole(discord.Role{ID: cliRole, GuildID: discordtest.GuildID, Name: "Mods", Position: 1})
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, pool, i18ntest.Catalog(t), s.client, readyGateway{},
		boundGuard(t, discordtest.GuildID), nil, slog.New(s.logs), testOps())
	if err != nil {
		t.Fatal(err)
	}
	s.h, s.posts, s.shadow = built.host, built.posts, built.shadow
	if err := s.h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !waitUpTo(10*time.Second, func() bool { _, err := os.Lstat(cfg.CLISocket); return err == nil }) {
		t.Fatal("no socket")
	}
	return s
}

// socketEnv is a migrated database bound to the test server with every group stored, auto responses and
// tags On, and a socket no bot is on.
func socketEnv(t *testing.T) func(string) string {
	t.Helper()
	pool, dsn := migratedDB(t)
	if _, _, err := binding.NewStore(pool).Bind(t.Context(), discordtest.GuildID); err != nil {
		t.Fatal(err)
	}
	registeredSettings(t, pool, core.ModeOff)
	get := env(map[string]string{"DATABASE_URL": dsn, "CLI_SOCKET": filepath.Join(t.TempDir(), "s", "cli.sock")})
	if code, out, errOut := cli(t, get, "set", "modules", autoresp.Name, "on", "tags", "on"); code != 0 || !strings.HasSuffix(out, settingscli.RestartHint+"\n") {
		t.Fatalf("modes = %d, %q, %q", code, out, errOut)
	}
	return get
}

// local sends in to POST path over the socket.
func local(t *testing.T, socket, path string, in any) {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://kei-kun"+path, strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	resp, err := clisock.Client(socket, 0).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s: %s", path, resp.Status)
	}
}

// answers is how many messages with content the bot sent, once the message steps had their time.
func (s *shadowHost) answers(content string) int {
	n := 0
	for _, c := range s.rest.Calls() {
		if c.Method == discordtest.MethodCreateMessage && c.Message.Content == content {
			n++
		}
	}
	return n
}

// TestCLIOnRunningBot: over the socket of the host main builds, the dashboard off, an auto response made
// by a request answers at once and is audited as the CLI's; `settings set` applies at once, says so only
// for what needs no restart, and works as without a bot once it stopped.
func TestCLIOnRunningBot(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	s := startSocketHost(t, get)
	socket := get("CLI_SOCKET")
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	local(t, socket, "/api/m/autoresp"+autoresp.PathRules, autoresp.RuleInput{
		Name: "help", MatchType: autoresp.MatchWord, Pattern: "help", Response: "See the guide", Cooldown: "10s", Enabled: true,
	})
	s.say(at, "help me")
	if !waitUpTo(10*time.Second, func() bool { return s.answers("See the guide") == 1 }) {
		t.Error("the new auto response doesn't answer")
	}
	var via, route string
	var status int
	if err := s.pool.QueryRow(t.Context(), `SELECT via, route, status FROM dashboard_audit`).Scan(&via, &route, &status); err != nil ||
		via != dashboard.AuditCLI || route != "/api/m/autoresp"+autoresp.PathRules || status != http.StatusOK {
		t.Errorf("audit %s %s %d, %v", via, route, status, err)
	}

	local(t, socket, "/api/m/tags"+tags.PathTags, tags.CreateTag{Name: "faq", Content: "Read this"})
	set := func(want string, args ...string) {
		t.Helper()
		code, out, errOut := cli(t, get, append([]string{"set"}, args...)...)
		if code != 0 || !strings.HasSuffix(out, "\n"+want+"\n") || errOut != "" {
			t.Errorf("set %v = %d, %q, %q; want %s", args, code, out, errOut, want)
		}
	}
	set(settingscli.Applied, "tags", "prefix", "?", "cooldown", "0s") // two calls in one channel follow
	s.say(at.Add(time.Minute), "?faq")
	if !waitUpTo(10*time.Second, func() bool { return s.answers("Read this") == 1 }) {
		t.Error("the new prefix isn't in use")
	}
	set(settingscli.Applied, "access", "staff_roles", "1215000000000000099")
	set(settingscli.Applied, "starboard", "reactions", "any")
	set(settingscli.RestartHint, "modules", "starboard", "on")
	if code, out, _ := cli(t, get, "history", "tags"); code != 0 || !strings.HasPrefix(out, "revision 2, cli at ") || strings.Contains(out, "revision 3") {
		t.Errorf("history = %d, %s", code, out)
	}
	var rows int
	if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM dashboard_audit`).Scan(&rows); err != nil || rows != 2 {
		t.Errorf("%d audit rows, %v; want the auto response's and the tag's", rows, err)
	}

	// Saved without the bot, then the same command again beside it.
	elsewhere := env(map[string]string{"DATABASE_URL": get("DATABASE_URL"), "CLI_SOCKET": filepath.Join(t.TempDir(), "s", "cli.sock")})
	if code, out, errOut := cli(t, elsewhere, "set", "tags", "prefix", "!"); code != 0 || !strings.HasSuffix(out, settingscli.RestartHint+"\n") {
		t.Errorf("without the bot = %d, %q, %q", code, out, errOut)
	}
	set(settingscli.Applied, "tags", "prefix", "!")
	s.say(at.Add(2*time.Minute), "!faq")
	if !waitUpTo(10*time.Second, func() bool { return s.answers("Read this") == 2 }) {
		t.Error("the prefix saved without the bot isn't in use after the second set")
	}

	stopHost(t, s.h, s.posts)
	set(settingscli.RestartHint, "tags", "prefix", "?")
	if errs := errorTexts(s.logs); len(errs) != 0 {
		t.Errorf("error records: %q", errs)
	}
}

// TestCLISocketRefused: a socket the command may not trust fails it after the change is saved, naming
// both; the bot's settings refuse a path that isn't absolute.
func TestCLISocketRefused(t *testing.T) {
	t.Parallel()
	get := socketEnv(t)
	if err := os.Mkdir(filepath.Dir(get("CLI_SOCKET")), 0o750); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := cli(t, get, "set", "tags", "prefix", "?")
	if code != settingscli.ExitFailed || !strings.HasPrefix(out, "tags saved: revision 2\n") || strings.Contains(out, "pplied") ||
		!strings.Contains(errOut, "tags saved, but not applied: ") || !strings.Contains(errOut, "mode 0750, want 0700") {
		t.Errorf("= %d, %q, %q", code, out, errOut)
	}
	if code, out, errOut = cli(t, get, "set", "tags", "prefix", "?"); code != settingscli.ExitFailed ||
		out != "tags unchanged (revision 2)\n" || !strings.Contains(errOut, "tags saved, but not applied: ") {
		t.Errorf("again = %d, %q, %q", code, out, errOut)
	}
	for _, path := range []string{"@kei-kun", "cli.sock", "./run/cli.sock"} {
		m := base()
		m["CLI_SOCKET"] = path
		if _, err := LoadConfig(env(m)); err == nil || err.Error() != "CLI_SOCKET: want an absolute path" {
			t.Errorf("%s: %v", path, err)
		}
		if _, err := LoadCLIConfig(env(m)); err == nil {
			t.Errorf("%s: the CLI takes it", path)
		}
	}
}

// TestInstallSettings: installing a group nobody has is ErrNoGroup.
func TestInstallSettings(t *testing.T) {
	t.Parallel()
	if _, err := installSettings([]*settings.Group{}, nil)(t.Context(), "x"); err != dashboard.ErrNoGroup { //nolint:errorlint // returned as it is
		t.Errorf("%v", err)
	}
}
