package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/welcome"
)

// readyGateway is a connected gateway for status and healthcheck.
type readyGateway struct{}

func (readyGateway) Latency() time.Duration { return 40 * time.Millisecond }
func (readyGateway) Status() gateway.Status { return gateway.StatusReady }

// TestCommand runs the healthcheck subcommand against reports a bot would leave.
func TestCommand(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		args   []string
		report string // "" = no report file
		code   int
		out    string
	}{
		{"healthy", []string{"healthcheck"}, `{"at":"2026-12-11T11:59:50Z","gateway":"Ready"}`, 0, "healthy\n"},
		{"no report", []string{"healthcheck"}, "", 1, "unhealthy: no health report (starting or stopped)\n"},
		{"stale", []string{"healthcheck"}, `{"at":"2026-12-11T11:58:00Z","gateway":"Ready"}`, 1, "unhealthy: health report stale: 2m0s old\n"},
		{"gateway down", []string{"healthcheck"}, `{"at":"2026-12-11T11:59:50Z","gateway":"Disconnected"}`, 1, "unhealthy: gateway: Disconnected\n"},
		{"relative health file", []string{"healthcheck"}, "", 1, "unhealthy: HEALTH_FILE: want an absolute path\n"},
		{"unknown", []string{"serve"}, "", 2, "unknown command \"serve\" (commands: access, bind, healthcheck, invite, levels, settings, tags, unbind)\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "health.json")
			if tt.report != "" {
				if err := os.WriteFile(path, []byte(tt.report), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var out, errOut strings.Builder
			if tt.name == "relative health file" {
				path = "rel"
			}
			code := command(t.Context(), tt.args, env(map[string]string{"HEALTH_FILE": path}), &out, &errOut, now)
			// healthcheck answers on stdout, failures included (the probe's output is what Docker
			// keeps); an unknown command is a usage error on stderr.
			wantOut, wantErr := tt.out, ""
			if tt.code == 2 {
				wantOut, wantErr = "", tt.out
			}
			if code != tt.code || out.String() != wantOut || errOut.String() != wantErr {
				t.Errorf("command = %d, %q, %q; want %d, %q, %q", code, out.String(), errOut.String(), tt.code, wantOut, wantErr)
			}
		})
	}
}

// capabilityLog is a slog handler keeping each module's capabilities from the host's "module
// registered" records.
type capabilityLog struct {
	mu     sync.Mutex
	caps   map[string]string
	module string // from WithAttrs; records of derived handlers go to the shared map
	shared *capabilityLog
}

func (l *capabilityLog) Enabled(context.Context, slog.Level) bool { return true }

func (l *capabilityLog) Handle(_ context.Context, r slog.Record) error {
	if r.Message != "module registered" {
		return nil
	}
	root := l
	if l.shared != nil {
		root = l.shared
	}
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "capabilities" {
			root.mu.Lock()
			if root.caps == nil {
				root.caps = map[string]string{}
			}
			root.caps[l.module] = a.Value.String()
			root.mu.Unlock()
		}
		return true
	})
	return nil
}

func (l *capabilityLog) WithAttrs(attrs []slog.Attr) slog.Handler {
	root := l
	if l.shared != nil {
		root = l.shared
	}
	d := &capabilityLog{module: l.module, shared: root}
	for _, a := range attrs {
		if a.Key == "module" {
			d.module = a.Value.String()
		}
	}
	return d
}

func (l *capabilityLog) WithGroup(string) slog.Handler { return l }

func (l *capabilityLog) of(module string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.caps[module]
}

// errorCounter is a slog handler collecting error-level records: each one's message and err.
type errorCounter struct {
	mu   sync.Mutex
	errs []string
}

func (l *errorCounter) Enabled(context.Context, slog.Level) bool { return true }

func (l *errorCounter) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelError {
		text := r.Message
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "err" {
				text += ": " + a.Value.String()
			}
			return true
		})
		l.mu.Lock()
		l.errs = append(l.errs, text)
		l.mu.Unlock()
	}
	return nil
}

func (l *errorCounter) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *errorCounter) WithGroup(string) slog.Handler      { return l }

func (l *errorCounter) errors() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.errs)
}

// stopHost shuts the host down (which drains anti-spam's actions), then closes the posts, as
// shutdown does.
func stopHost(tb testing.TB, h *host.Host, posts *logpost.Poster) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(tb.Context()), 30*time.Second)
	defer cancel()
	if err := h.Shutdown(ctx); err != nil {
		tb.Errorf("Shutdown = %v", err)
	}
	if err := posts.Close(ctx); err != nil {
		tb.Errorf("Close = %v", err)
	}
}

// TestBuildHost checks the wiring: every module registers with the intents the client asks
// for, the chain covers every trigger, and the host starts, runs its jobs and stops without an
// error record.
func TestBuildHost(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	logs := &errorCounter{}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	client := discordtest.Client(&discordtest.Rest{})
	joinGuild(client.Caches, discordtest.GuildID, requiredPermissions())
	var reportsChannel discord.GuildTextChannel
	if err = json.Unmarshal(fmt.Appendf(nil, `{"id":"7","type":0,"guild_id":"%d","name":"reports"}`, discordtest.GuildID), &reportsChannel); err != nil {
		t.Fatal(err)
	}
	client.Caches.AddChannel(reportsChannel)
	client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: 8}})
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, defaultSettings(), testdb.Pool(t), i18ntest.Catalog(t), client, readyGateway{},
		boundGuard(t, discordtest.GuildID), nil, slog.New(logs), testOps())
	if err != nil {
		t.Fatal(err)
	}
	h, posts, cs := built.host, built.posts, built.sync
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := cs.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The CLI's set (no modules built) is the host's, and the one setup.md documents.
	if p, cli := h.Permissions(), requiredPermissions(); p != cli || p != 573242037365910 {
		t.Errorf("Permissions = %d, requiredPermissions = %d, want 573242037365910", p, cli)
	}
	created := h.Commands()
	cmds := make([]string, 0, len(created))
	for _, c := range created {
		cmds = append(cmds, c.CommandName())
	}
	if want := []string{"tag", "tags", "ext", "issue", "rank", "leaderboard", "xp", "case", "history", "reason", "note", "warn", "timeout", "untimeout", "kick", "ban", "tempban", "softban", "unban", "purge", "slowmode", "lock", "unlock", "lockdown", "Purge to here", "emoji", "emoji-manage", "suggest-emoji", "Add emoji", "report", "Report to staff", "quotes", "Quote", "status"}; !slices.Equal(cmds, want) {
		t.Errorf("commands = %v, want %v", cmds, want)
	}
	rows := h.Health(t.Context())
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Module)
		// Welcome says that it has no channel and no tag.
		if want := map[string]core.State{welcome.Name: core.StateDegraded}[row.Module]; row.State != want {
			t.Errorf("%s: %+v", row.Module, row.Health)
		}
	}
	if want := []string{"binding", "logpost", "access", "imagetext", "shadowlog", "modlog", "antispam", "tags", "autoresp", "sticky", "welcome", "extensions", "extannounce", "extlookup", "github", "levels", "mod", "emoji", "reports", "quotes", "botprofile", "status", "healthcheck", "permissions", "cmdsync", "chain", "router"}; !slices.Equal(names, want) {
		t.Errorf("health rows = %v, want %v", names, want)
	}
	wantOrder(t, &built, []string{"antispam", "mod", "tags", "autoresp", "github", "imagetext", "levels"}, []string{"autoresp", "github"})
	stopHost(t, h, posts)
	if _, err := os.Stat(cfg.HealthFile); !os.IsNotExist(err) {
		t.Errorf("health report left after shutdown (stat: %v)", err)
	}
	if errs := logs.errors(); len(errs) != 0 {
		t.Errorf("error records: %q", errs)
	}
}

// wantOrder checks the order of the chain's steps and of the modules an image's text goes to.
func wantOrder(tb testing.TB, built *builtHost, chain, takers []string) {
	tb.Helper()
	name := func(v any) string {
		m, ok := v.(core.Module)
		if !ok {
			tb.Fatalf("%T is no module", v)
		}
		return m.Name()
	}
	steps, gets := make([]string, len(built.chain)), make([]string, len(built.takers))
	for i, s := range built.chain {
		steps[i] = name(s)
	}
	for i, t := range built.takers {
		gets[i] = name(t)
	}
	if !slices.Equal(steps, chain) || !slices.Equal(gets, takers) {
		tb.Errorf("chain %v, takers %v; want %v, %v", steps, gets, chain, takers)
	}
}

// TestBuildHostServerLocale: the built host reads shared.locale from the live settings source
// at each reply, so a change applies to the next one. A command no module has gets the host's
// own reply, in the server locale since the interaction names none.
func TestBuildHostServerLocale(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	client := discordtest.Client(&discordtest.Rest{})
	joinGuild(client.Caches, discordtest.GuildID, requiredPermissions())
	shared := i18ntest.NewSharedLocale("en")
	set := defaultSettings()
	set.shared.src = shared
	catalog := i18ntest.Translated(t, "de", map[string]string{"host.expired": "Abgelaufen."})
	logs := &errorCounter{}
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, testdb.Pool(t), catalog, client, readyGateway{},
		boundGuard(t, discordtest.GuildID), nil, slog.New(logs), testOps())
	if err != nil {
		t.Fatal(err)
	}
	h, posts := built.host, built.posts
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	reply := func() string {
		t.Helper()
		ev, got := discordtest.Slash(client, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t",
			"guild_id":"%v","data":{"type":1,"id":"4","name":"gone"}}`, discordtest.GuildID))
		h.OnEvent(ev)
		var text string
		waitFor(t, "the host's reply", func() bool {
			all := got.All()
			if len(all) == 0 {
				return false
			}
			if mc, ok := all[0].Data.(discord.MessageCreate); ok {
				text = mc.Content
			}
			return true
		})
		return text
	}
	if got := reply(); got != "Expired." {
		t.Errorf("en: %q", got)
	}
	shared.Set("de")
	if got := reply(); got != "Abgelaufen." {
		t.Errorf("after the change to de: %q", got)
	}
	stopHost(t, h, posts)
	if errs := logs.errors(); len(errs) != 0 {
		t.Errorf("error records: %q", errs)
	}
}

// joinGuild caches guildID with the bot (discordtest.SelfID) in it, holding one role with p.
func joinGuild(c cache.Caches, guildID snowflake.ID, p discord.Permissions) {
	const botRole snowflake.ID = 1215000000000000100
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guildID}})
	c.AddRole(discord.Role{ID: guildID, GuildID: guildID}) // @everyone
	c.AddRole(discord.Role{ID: botRole, GuildID: guildID, Permissions: p})
	c.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: guildID, RoleIDs: []snowflake.ID{botRole}})
}

// TestBuildHostDashboard: with DASHBOARD_BASE_URL set, the dashboard is registered after the
// other modules and its row is never Down (here Degraded: no built SPA in the directory).
func TestBuildHostDashboard(t *testing.T) {
	t.Parallel()
	m := base()
	m["DASHBOARD_BASE_URL"] = "http://localhost:8080"
	m["DASHBOARD_LISTEN"] = "127.0.0.1:0"
	m["DASHBOARD_WEB_DIR"] = t.TempDir()
	m["DASHBOARD_CLIENT_SECRET"] = "test-client-secret"
	cfg, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	pool := testdb.Pool(t)
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, registeredSettings(t, pool, core.ModeOn), pool, i18ntest.Catalog(t),
		discordtest.Client(&discordtest.Rest{}), readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(&errorCounter{}), testOps())
	if err != nil {
		t.Fatal(err)
	}
	h, posts := built.host, built.posts
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := h.Health(t.Context())
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Module)
		if row.Module == "dashboard" && row.State == core.StateDown {
			t.Errorf("dashboard down: %+v", row.Health)
		}
	}
	if want := []string{"binding", "logpost", "access", "imagetext", "shadowlog", "modlog", "antispam", "tags", "autoresp", "sticky", "welcome", "extensions", "extannounce", "extlookup", "github", "levels", "mod", "emoji", "reports", "quotes", "botprofile", "status", "healthcheck", "permissions", "cmdsync", "dashboard", "chain", "router"}; !slices.Equal(names, want) {
		t.Errorf("health rows = %v, want %v", names, want)
	}
	stopHost(t, h, posts)
}

// TestModulesThroughHost drives the real modlog and antispam modules through the host main
// builds, with stored settings, real shards and the logpost job: a honeypot message bans, opens a case
// and alerts, and a deleted message is logged with its cached text.
func TestModulesThroughHost(t *testing.T) {
	t.Parallel()
	const (
		honeypot = snowflake.ID(1215000000000000040)
		chat     = snowflake.ID(1215000000000000041)
		messages = snowflake.ID(1215000000000000051)
		mod      = snowflake.ID(1215000000000000054)
		user     = snowflake.ID(1215000000000000020)
	)
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}}) // the staff check needs it
	// The bot may ban, else the honeypot's DM is skipped.
	c.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: discord.PermissionBanMembers})
	c.Caches.AddMember(discord.Member{GuildID: discordtest.GuildID, User: discord.User{ID: discordtest.SelfID}})
	logs := &errorCounter{}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	pool := testdb.Pool(t)
	put(t, pool, discordtest.GuildID, map[string]string{
		"antispam": fmt.Sprintf(`{"honeypot_channel": "%d"}`, honeypot),
		"modlog":   fmt.Sprintf(`{"log_messages": "%d"}`, messages), "shared": fmt.Sprintf(`{"log_mod": "%d"}`, mod),
	})
	set, err := loadSettings(t.Context(), settings.NewRegistry(pool, discordtest.GuildID, i18ntest.English(t), slog.New(logs)), i18ntest.ShippedLocales[settings.LiteralChoice](t), slog.New(logs))
	if err != nil {
		t.Fatal(err)
	}
	set.modes = allModes(core.ModeOn)
	caps := &capabilityLog{}
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, pool, i18ntest.Catalog(t), c, readyGateway{}, boundGuard(t, discordtest.GuildID), nil,
		slog.New(slog.NewMultiHandler(logs, caps)), testOps())
	if err != nil {
		t.Fatal(err)
	}
	h, posts := built.host, built.posts
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := caps.of("antispam"); !strings.Contains(got, "drain") {
		t.Errorf("antispam capabilities %q, want drain: the host drains its action queue", got)
	}
	if got := caps.of("modlog"); !strings.Contains(got, "drop notices") {
		t.Errorf("modlog capabilities %q, want drop notices: the host tells it of missed events", got)
	}
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	author := discord.User{ID: user, Username: "someone"}
	h.OnEvent(discordtest.GuildMessage(c, discord.Message{ID: snowflake.New(at), ChannelID: chat, Content: "hello", Author: author}))
	h.OnEvent(discordtest.GuildMessageDelete(c, discordtest.GuildID, chat, snowflake.New(at)))
	h.OnEvent(discordtest.GuildMessage(c, discord.Message{
		ID: snowflake.New(at.Add(time.Second)), ChannelID: honeypot, Content: "spam", Author: author,
	}))
	stopHost(t, h, posts)
	for _, row := range h.Health(t.Context()) {
		if row.Module != "antispam" {
			continue
		}
		if len(row.Health.Queues) != 1 || row.Health.Queues[0].Waiting != 0 {
			t.Errorf("antispam queues after shutdown = %+v, want one drained", row.Health.Queues)
		}
	}

	var bans []discordtest.Call
	for _, call := range r.Calls() {
		if call.Method == discordtest.MethodAddBan {
			bans = append(bans, call)
		}
	}
	if len(bans) != 1 || bans[0].UserID != user {
		t.Errorf("bans = %+v, want the honeypot author", bans)
	}
	got := map[snowflake.ID][]string{}
	for _, call := range r.Created() {
		for _, e := range call.Message.Embeds {
			got[call.ChannelID] = append(got[call.ChannelID], e.Title)
		}
	}
	want := map[snowflake.ID][]string{
		messages: {"Message deleted"}, mod: {"Case 1: ban", "Honeypot: banned"}, user: {"Ban · "}, // the DM, in the fake's channel for them
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("posts = %v, want %v", got, want)
	}
	if errs := logs.errors(); len(errs) != 0 {
		t.Errorf("error records: %q", errs)
	}
}

// TestNativeActionPosts: a kick done outside the bot is posted once: as mod's case while mod runs with
// native cases on, else by modlog if that runs. A mod whose settings are invalid doesn't.
func TestNativeActionPosts(t *testing.T) {
	t.Parallel()
	const (
		modLog = snowflake.ID(1215000000000000054)
		user   = snowflake.ID(1215000000000000020)
		staff  = snowflake.ID(1215000000000000021)
	)
	for _, tt := range []struct {
		name        string
		mod, modlog core.Mode
		stored      string // the mod group
		want        []string
	}{
		{"both", core.ModeOn, core.ModeOn, `{}`, []string{"Case 1: kick"}},
		{"mod alone", core.ModeOn, core.ModeOff, `{}`, []string{"Case 1: kick"}},
		{"setting off", core.ModeOn, core.ModeOn, `{"native_cases": false}`, []string{"Member kicked"}},
		{"setting off, mod alone", core.ModeOn, core.ModeOff, `{"native_cases": false}`, nil},
		{"mod off", core.ModeOff, core.ModeOn, `{}`, []string{"Member kicked"}},
		{"mod down", core.ModeOn, core.ModeOn, `{"native_cases": 3}`, []string{"Member kicked"}},
		{"none", core.ModeOff, core.ModeOff, `{}`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			log := slog.New(slog.DiscardHandler)
			pool := testdb.Pool(t)
			put(t, pool, discordtest.GuildID, map[string]string{"shared": fmt.Sprintf(`{"log_mod": "%d"}`, modLog)})
			load := func(t *testing.T) botSettings {
				t.Helper()
				set, err := loadSettings(t.Context(), settings.NewRegistry(pool, discordtest.GuildID, i18ntest.English(t), log),
					i18ntest.ShippedLocales[settings.LiteralChoice](t), log)
				if err != nil {
					t.Fatal(err)
				}
				return set
			}
			cfg, err := LoadConfig(env(base()))
			if err != nil {
				t.Fatal(err)
			}
			cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
			r := &discordtest.Rest{}
			c := discordtest.Client(r)
			joinGuild(c.Caches, discordtest.GuildID, discord.PermissionAdministrator)
			load(t)
			if _, err = pool.Exec(t.Context(), `UPDATE guild_settings SET value = $1::jsonb WHERE grp = 'mod'`, tt.stored); err != nil {
				t.Fatal(err)
			}
			set := load(t)
			set.modes = allModes(core.ModeOff)
			set.modes["mod"], set.modes["modlog"] = tt.mod, tt.modlog
			built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, pool, i18ntest.Catalog(t), c, readyGateway{},
				boundGuard(t, discordtest.GuildID), nil, log, testOps())
			if err != nil {
				t.Fatal(err)
			}
			if err := built.host.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			target := user
			kick := discord.AuditLogEntry{ID: snowflake.New(time.Now()), ActionType: discord.AuditLogEventMemberKick, TargetID: &target, UserID: staff}
			r.AddAuditEntries(kick)
			built.host.OnEvent(discordtest.AuditLogEntry(c, discordtest.GuildID, kick))
			stopHost(t, built.host, built.posts)
			var got []string
			for _, call := range r.Created() {
				for _, e := range call.Message.Embeds {
					got = append(got, e.Title)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("posts %q, want %q", got, tt.want)
			}
		})
	}
}

// TestShadowThroughHost: anti-spam in Shadow on the host main builds, every other feature module
// Off: a honeypot message changes nothing on Discord. The only calls are reads and the alert to
// the mod log; the shadow REST and poster wrap the bot's real ones.
func TestShadowThroughHost(t *testing.T) {
	t.Parallel()
	const (
		honeypot = snowflake.ID(1215000000000000040)
		mod      = snowflake.ID(1215000000000000054)
		user     = snowflake.ID(1215000000000000020)
	)
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}})
	logs := &errorCounter{}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	pool := testdb.Pool(t)
	put(t, pool, discordtest.GuildID, map[string]string{
		"antispam": fmt.Sprintf(`{"honeypot_channel": "%d"}`, honeypot), "shared": fmt.Sprintf(`{"log_mod": "%d"}`, mod),
	})
	set, err := loadSettings(t.Context(), settings.NewRegistry(pool, discordtest.GuildID, i18ntest.English(t), slog.New(logs)), i18ntest.ShippedLocales[settings.LiteralChoice](t), slog.New(logs))
	if err != nil {
		t.Fatal(err)
	}
	set.modes = allModes(core.ModeOff)
	set.modes["antispam"] = core.ModeShadow
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, pool, i18ntest.Catalog(t), c, readyGateway{}, boundGuard(t, discordtest.GuildID), nil,
		slog.New(logs), testOps())
	if err != nil {
		t.Fatal(err)
	}
	h, posts := built.host, built.posts
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	h.OnEvent(discordtest.GuildMessage(c, discord.Message{
		ID: snowflake.New(at), ChannelID: honeypot, Content: "spam", Author: discord.User{ID: user, Username: "someone"},
	}))
	stopHost(t, h, posts)

	alerts := 0
	for _, call := range r.Calls() {
		switch {
		case strings.HasPrefix(call.Method, "Get"):
		case call.Method == discordtest.MethodCreateMessage && call.ChannelID == mod:
			alerts++
		default:
			t.Errorf("Discord write in Shadow: %s (channel %d, user %d)", call.Method, call.ChannelID, call.UserID)
		}
	}
	if alerts != 1 {
		t.Errorf("%d mod log alerts, want 1 (the honeypot hit)", alerts)
	}
	if errs := logs.errors(); len(errs) != 0 {
		t.Errorf("error records: %q", errs)
	}
}

// order records the shutdown steps and the log posts sent, in order.
type order struct {
	mu    sync.Mutex
	steps []string
}

func (o *order) add(step string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.steps = append(o.steps, step)
}

func (o *order) get() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.steps)
}

type gatewayStep struct {
	o      *order
	closed chan struct{}
}

func (g gatewayStep) Close(context.Context) {
	g.o.add("gateway")
	close(g.closed)
}

type hostStep struct {
	o *order
	h *host.Host
}

func (s hostStep) Shutdown(ctx context.Context) error {
	s.o.add("host")
	return s.h.Shutdown(ctx)
}

type postsStep struct {
	o *order
	p *logpost.Poster
}

func (s postsStep) Close(ctx context.Context) error {
	s.o.add("logpost")
	return s.p.Close(ctx)
}

type restStep struct{ o *order }

func (s restStep) Close(context.Context) { s.o.add("rest") }

type poolStep struct{ o *order }

func (s poolStep) Close() { s.o.add("pool") }

// sender records each log message sent as a step.
type sender struct {
	*discordtest.Rest
	o *order
}

func (s sender) CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt,
) (*discord.Message, error) {
	s.o.add("post " + mc.Content)
	return s.Rest.CreateMessage(channelID, mc, opts...)
}

// drainPoster is a module whose handler waits until the gateway is closed, then posts: a
// handler still running while the host drains. It is a Drainer too, posting as it drains and
// failing with drainErr.
type drainPoster struct {
	o        *order
	posts    *logpost.Poster
	started  chan struct{}
	closed   <-chan struct{}
	drainErr error
}

var _ core.Drainer = (*drainPoster)(nil)

func (d *drainPoster) Name() string { return "drain-poster" }

func (d *drainPoster) Listen(s *core.Subscriptions) {
	core.On(s, nil, func(ctx context.Context, _ *events.GuildMessageCreate) error {
		close(d.started)
		select {
		case <-d.closed:
		case <-ctx.Done():
			return ctx.Err()
		}
		d.posts.Enqueue(ctx, 5, logpost.Post{Content: "while draining"})
		return nil
	})
}

func (d *drainPoster) Drain(ctx context.Context) error {
	d.o.add("drain")
	d.posts.Enqueue(ctx, 5, logpost.Post{Content: "from drain"})
	return d.drainErr
}

// TestShutdown checks the order of the steps: the host drains its Drainers, and the posts a
// handler makes while the host drains and those a Drainer makes are sent by logpost's Close,
// before the REST client closes. A Drain failure is part of the host's error record.
func TestShutdown(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		drainErr error
		errs     []string
	}{
		{name: "drained"},
		{
			name: "drain fails", drainErr: errors.New("3 actions dropped"),
			errs: []string{"shut down host: drain drain-poster: 3 actions dropped"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				o := &order{}
				posts := logpost.New(sender{Rest: &discordtest.Rest{}, o: o}, time.Now, slog.New(slog.DiscardHandler))
				closed := make(chan struct{})
				mod := &drainPoster{o: o, posts: posts, started: make(chan struct{}), closed: closed, drainErr: tt.drainErr}
				h := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: gateway.IntentGuildMessages}, slog.New(slog.DiscardHandler))
				if err := h.Register(mod); err != nil {
					t.Fatal(err)
				}
				if err := h.Start(t.Context()); err != nil {
					t.Fatal(err)
				}
				c := discordtest.Client(&discordtest.Rest{})
				h.OnEvent(discordtest.GuildMessage(c, discord.Message{ID: 1, ChannelID: 2}))
				<-mod.started

				logs := &errorCounter{}
				shutdown(t.Context(), closers{
					gateway: gatewayStep{o: o, closed: closed}, host: hostStep{o: o, h: h},
					posts: postsStep{o: o, p: posts}, shadow: shadowFake{o: o},
					rest: restStep{o: o}, pool: poolStep{o: o},
				}, slog.New(logs))

				want := []string{"gateway", "host", "drain", "shadowlog", "logpost", "post while draining", "post from drain", "rest", "pool"}
				if got := o.get(); !slices.Equal(got, want) {
					t.Errorf("shutdown order = %q, want %q", got, want)
				}
				if errs := logs.errors(); !slices.Equal(errs, tt.errs) {
					t.Errorf("error records: %q, want %q", errs, tt.errs)
				}
			})
		})
	}
}

// TestClientRateLimiter checks newClient installs the limiter, restlimit over disgo's: a Cloudflare
// 429 without a bucket header holds the client.
func TestClientRateLimiter(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gateway" { // building the client asks for the gateway's URL, without a deadline
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"url":"ws://127.0.0.1:1"}`)) // test server
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(api.Close)
	m := base()
	m["DISCORD_TOKEN"] = "MTE0NTE0MTkxOTgxMDkzMTE0" + "." + "GaBcDe" + "." + "abcdefghijklmnopqrstuvwxyz012345"
	cfg, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	l := newRateLimiter(log)
	client, err := newClient(cfg, l, log, bot.WithRestClientConfigOpts(rest.WithURL(api.URL)))
	if err != nil {
		t.Fatal(err)
	}
	if got := client.Rest.RateLimiter(); got != l {
		t.Fatalf("rate limiter %T, want the one passed in", got)
	}
	if got := l.MaxRetries(); got != rest.MaxRetries {
		t.Errorf("max retries %d, want disgo's %d", got, rest.MaxRetries)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err = client.Rest.GetMessage(1, 2, rest.WithCtx(ctx))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err %v, want DeadlineExceeded", err)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("%d requests, want 1", got)
	}
	if l.Until().IsZero() {
		t.Error("no global reset recorded")
	}
}
