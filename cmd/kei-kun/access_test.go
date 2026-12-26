package main

import (
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/omit"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/access/accessapi"
	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/cmdsync"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/emoji"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// testAccess is the access service over the real catalog and the default document for guild.
func testAccess(t *testing.T, guild snowflake.ID) *access.Service {
	t.Helper()
	cat, err := accessCatalog(i18ntest.Catalog(t), guild)
	if err != nil {
		t.Fatal(err)
	}
	return access.New(cat, core.Fixed(access.SettingsSpec(guild).Default()), nil, slog.New(slog.DiscardHandler))
}

func TestParseAccessArgs(t *testing.T) {
	t.Parallel()
	if u, err := parseAccessArgs([]string{"check", "1215000000000000020"}); err != nil || u != 1215000000000000020 {
		t.Errorf("check = %d, %v", u, err)
	}
	for _, bad := range [][]string{nil, {"grant"}, {"check"}, {"check", "x"}, {"check", "0"}, {"check", "1", "2"}} {
		if _, err := parseAccessArgs(bad); err == nil {
			t.Errorf("parse %q succeeded", bad)
		}
	}
}

func TestAccessCommandOffline(t *testing.T) {
	t.Parallel()
	run := func(args ...string) (int, string) {
		var o, e strings.Builder
		code := command(t.Context(), append([]string{"access"}, args...), env(map[string]string{}), &o, &e, time.Now())
		return code, e.String()
	}
	if code, errOut := run(); code != exitUsage || !strings.Contains(errOut, accessUsage) {
		t.Errorf("no args: %d %q", code, errOut)
	}
	if code, errOut := run("check", "1"); code != exitFailed || !strings.HasPrefix(errOut, "kei-kun access: config: ") {
		t.Errorf("no config: %d %q", code, errOut)
	}
}

// TestAccessCheck: `kei-kun access check` answers from the stored document and the member's
// REST read: a staff role's capabilities and scopes, the owner without an Administrator role
// holding everything, a hand grant missing its permission, and an invalid document leaving the
// owner and Administrators only, hand grants ignored.
func TestAccessCheck(t *testing.T) {
	t.Parallel()
	const (
		staffRole snowflake.ID = 1215000000000000301
		owner     snowflake.ID = 1215000000000000101
		staffer   snowflake.ID = 1215000000000000102
		banner    snowflake.ID = 1215000000000000103
		banRole   snowflake.ID = 1215000000000000302
	)
	pool, _ := cliDB(t)
	load(t, pool)
	r := &discordtest.Rest{}
	r.SetGuild(discord.RestGuild{Guild: discord.Guild{ID: testGuild, OwnerID: owner}, Roles: []discord.Role{
		{ID: testGuild}, {ID: staffRole}, {ID: banRole, Permissions: discord.PermissionBanMembers},
	}})
	for _, m := range []struct {
		id    snowflake.ID
		roles []snowflake.ID
	}{{owner, nil}, {staffer, []snowflake.ID{staffRole}}, {banner, []snowflake.ID{banRole}}} {
		r.SetMember(discord.Member{User: discord.User{ID: m.id, Username: "u"}, RoleIDs: m.roles})
	}
	check := func(user snowflake.ID) string {
		t.Helper()
		var b strings.Builder
		if err := accessCheck(t.Context(), pool, r, i18ntest.Catalog(t), user, &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	setStored(t, pool, "access", `{"staff_roles": ["1215000000000000301"]}`)
	for _, c := range []struct {
		user      snowflake.ID
		has, lack []string
	}{
		{
			staffer,
			[]string{
				"(u): member, roles 1215000000000000301\n", "groups: staff\n", "  yes  dashboard.use\n",
				"  yes  status.view\n", "  in   antispam.exempt\n", "  in   mod.protected\n",
			},
			[]string{"  yes  access.manage\n", "  yes  mod.ban\n", "  yes  dashboard.setup\n"},
		},
		{owner, []string{": owner, roles none\n", "groups: staff\n", "  yes  access.manage\n", "  yes  mod.ban\n"}, nil},
		{
			banner,
			[]string{"groups: none\n", "  yes  mod.ban\n", "  no   mod.kick\n", "  out  mod.protected\n"},
			[]string{"  yes  dashboard.use\n"},
		},
	} {
		out := check(c.user)
		for _, s := range c.has {
			if !strings.Contains(out, s) {
				t.Errorf("check %d lacks %q:\n%s", c.user, s, out)
			}
		}
		for _, s := range c.lack {
			if strings.Contains(out, s) {
				t.Errorf("check %d has %q:\n%s", c.user, s, out)
			}
		}
	}

	// Invalid: a group role repeated. Staff is the owner and Administrators alone, and holding
	// Ban Members no longer grants mod.ban.
	setStored(t, pool, "access", `{"staff_roles": ["1215000000000000301", "1215000000000000301"]}`)
	if out := check(staffer); !strings.Contains(out, "access settings invalid, owner and Administrators only: staff_roles") ||
		!strings.Contains(out, "groups: none\n") || strings.Contains(out, "  yes  ") {
		t.Errorf("invalid document, staff member:\n%s", out)
	}
	if out := check(banner); !strings.Contains(out, "  no   mod.ban\n") {
		t.Errorf("invalid document, hand grant applied:\n%s", out)
	}
	if out := check(owner); !strings.Contains(out, "  yes  access.manage\n") {
		t.Errorf("invalid document, owner refused:\n%s", out)
	}
	if err := accessCheck(t.Context(), pool, r, i18ntest.Catalog(t), 1215000000000000199, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "member 1215000000000000199") {
		t.Errorf("not a member: %v", err)
	}
}

// TestEveryRouteGated walks every route of the real module set, the dashboard on: each command
// path and component pattern names a declared capability or core.Public, each dashboard route a
// declared capability or a marker (webapi.Public, webapi.SessionOnly), under a declared section
// capability; the open ones are exactly those listed here. Each registered module's declarations
// are the catalog's (staticModules matches the modules). It runs with every feature module On,
// in Shadow where it has one (a Shadow module registers no command or component, ADR 0020 §1),
// and Off (stand-ins only: no feature module's routes, the declarations kept).
func TestEveryRouteGated(t *testing.T) {
	t.Parallel()
	allOpen := []string{
		"command /tag", "command /tags/info", "command /tags/list", "command /ext", "command /issue/search",
		"command /issue/new", "command /issue/mine", "component /github/filing/start", "component /github/filing/pick/{n}",
		"component /github/filing/page/{draft}/{ref}/{page}", "component /github/filing/open/{draft}/{page}",
		"component /github/filing/card/{draft}", "component /github/filing/this/{draft}/{number}",
		"component /github/filing/next/{draft}", "component /github/filing/pass/{draft}",
		"component /github/filing/drop/{draft}", "component /github/filing/send/{draft}/{hash}",
		"command /rank", "command /leaderboard",
		"component /levels/lb/{dir}/{invoker}/{xp}/{user}/{rank}/{ord}", "component /levels/lb-member",
		"component /levels/week/{week}/{dir}/{invoker}/{xp}/{user}/{rank}/{ord}",
		"component /levels/this-week/{invoker}", "component /levels/all-time/{invoker}",
		"component /levels/style", "component /levels/style/background", "component /levels/style/color",
		"component /extannounce/open/{post}", "component /extannounce/page/{post}/{lang}/{nav}/{page}",
		"component /extannounce/lang/{post}",
		"component /extlookup/post/{caller}/{embeds}", "component /extlookup/changes/{row}", "component /extlookup/changes/{row}/more", "component /github/post/{caller}/{embeds}", "component /levels/post/{caller}/{embeds}",
		"component /tags/post/{caller}/{embeds}/{about}", "component /tags/post-tag/{caller}/{embeds}/{about}", "component /tags/post-list/{caller}/{embeds}",
		"command /report", "command /suggest-emoji", "command /emojis", "component /emoji/post/{caller}/{embeds}", "command /Report to staff", "component /reports/send/{token}",
		"command /quotes", "command /Quote", "component /quotes/remove/{message}/{author}/{by}", "component /quotes/refuse", "component /quotes/allow",
	}
	for _, tt := range []struct {
		mode     core.Mode
		wantOpen []string
		silent   []string // modules with no command or component
	}{
		{core.ModeOn, allOpen, []string{"autoresp", "sticky", "welcome", "starboard"}},
		{core.ModeShadow, []string{
			"command /ext", "component /extlookup/post/{caller}/{embeds}", "component /extlookup/changes/{row}", "component /extlookup/changes/{row}/more",
			"command /report", "command /suggest-emoji", "command /emojis", "component /emoji/post/{caller}/{embeds}", "command /Report to staff", "component /reports/send/{token}",
			"command /quotes", "command /Quote", "component /quotes/remove/{message}/{author}/{by}", "component /quotes/refuse", "component /quotes/allow",
		}, []string{"antispam", "tags", "autoresp", "sticky", "welcome", "levels", "github", "extannounce", "starboard"}},
		{core.ModeOff, nil, []string{"antispam", "modlog", "tags", "autoresp", "sticky", "botmsg", "welcome", "levels", "github", "extannounce", "extlookup", "mod", "emoji", "reports", "quotes", "starboard"}},
	} {
		t.Run(string(tt.mode), func(t *testing.T) {
			t.Parallel()
			everyRouteGated(t, tt.mode, tt.wantOpen, tt.silent)
		})
	}
}

// dashboardConfig is a config with the dashboard on.
func dashboardConfig(t *testing.T) Config {
	t.Helper()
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
	cfg.CLISocket = "" // none
	return cfg
}

func everyRouteGated(t *testing.T, mode core.Mode, wantOpen, silent []string) {
	t.Helper()
	cfg := dashboardConfig(t)
	pool := testdb.Pool(t)
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, registeredSettings(t, pool, mode), pool, i18ntest.Catalog(t),
		discordtest.Client(&discordtest.Rest{}), readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	h := built.host
	cat := testAccess(t, discordtest.GuildID).Catalog()
	declarers := map[string]access.Declarer{}
	for _, d := range cat.Declarers() {
		declarers[d.Name] = d
	}

	var open []string
	for _, g := range h.Gates() {
		switch {
		case slices.Contains(silent, g.Module):
			t.Errorf("%s %s of %s, a module that runs %s", g.Kind, g.Key, g.Module, mode)
		case g.Cap == core.Public:
			open = append(open, string(g.Kind)+" "+g.Key)
		case !cat.Declared(g.Cap):
			t.Errorf("%s %s of %s: %q isn't declared", g.Kind, g.Key, g.Module, g.Cap)
		}
	}
	slices.Sort(open)
	wantOpen = slices.Sorted(slices.Values(wantOpen))
	if !slices.Equal(open, wantOpen) {
		t.Errorf("open commands and components = %v, want %v", open, wantOpen)
	}

	var d *dashboard.Dashboard
	for _, mod := range h.Modules() {
		if dd, ok := mod.(*dashboard.Dashboard); ok {
			d = dd
		}
		c, capable := mod.(core.Capable)
		s, scoped := mod.(core.Scoped)
		if !capable && !scoped {
			continue
		}
		got, want := accesstest.Of(mod), declarers[mod.Name()]
		if capable && !reflect.DeepEqual(ids(c.Capabilities()), ids(want.Caps)) || scoped && len(s.Scopes()) != len(want.Scopes) {
			t.Errorf("module %s declares %+v, the catalog holds %+v", mod.Name(), got, want)
		}
	}
	if d == nil {
		t.Fatal("no dashboard registered")
	}
	var unguarded []string
	paths := map[string]bool{}
	for _, r := range d.Routes() {
		paths[r.Path] = true
		if r.Section != "" && !cat.Declared(r.Section) {
			t.Errorf("%s %s: section capability %q isn't declared", r.Method, r.Path, r.Section)
		}
		switch {
		case r.Cap == webapi.Public || r.Cap == webapi.SessionOnly:
			unguarded = append(unguarded, r.Method+" "+r.Path+" "+string(r.Cap))
		case !cat.Declared(r.Cap):
			t.Errorf("%s %s: %q isn't declared", r.Method, r.Path, r.Cap)
		}
	}
	wantUnguarded := []string{
		"GET /auth/login -public", "GET /privacy -public", "GET /api/me -session", "POST /api/logout -session",
		"GET /api/setup -public", "GET /api/brand -public",
	}
	slices.Sort(unguarded)
	slices.Sort(wantUnguarded)
	if !slices.Equal(unguarded, wantUnguarded) {
		t.Errorf("routes without a capability = %v, want %v", unguarded, wantUnguarded)
	}
	for _, p := range []string{
		"/auth/login", "/auth/callback", dashboard.PathMe, dashboard.PathStatus, dashboard.PathAudit,
		dashboard.PathBinding, dashboard.PathMembers, dashboard.PathEmoji, dashboard.PathLogout, dashboard.PathSetup, dashboard.PathBrand,
		dashboard.PathModules, dashboard.PathRestart, dashboard.PathMemberData, accessapi.PathAccess, accessapi.PathCheck, accessapi.PathHistory,
	} {
		if !paths[p] {
			t.Errorf("own route %s not walked", p)
		}
	}
}

// TestCommandPickerVisibility: the commands as registered, of the real module set: the six
// member actions, /purge, Purge to here, /slowmode, /lock, /unlock, /lockdown, /emoji (its subcommands all need emoji.add), /emoji-manage (emoji.manage) and Add emoji carry their
// Required capability's permission as default_member_permissions, every other command none,
// /tags and /issue included: some of their subcommands are public (ADR 0018 §6). It runs with every feature module On and
// in Shadow where it has one. A message command is registered the same way, over the real
// catalog (ADR 0022 §1).
func TestCommandPickerVisibility(t *testing.T) {
	t.Parallel()
	for _, mode := range []core.Mode{core.ModeOn, core.ModeShadow} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			commandPickerVisibility(t, mode)
		})
	}
	t.Run("message command", func(t *testing.T) {
		t.Parallel()
		acc := testAccess(t, discordtest.GuildID)
		client := discordtest.Client(&discordtest.Rest{})
		h := host.New(host.Config{
			GuildID: discordtest.GuildID, Intents: intents, Locales: i18n.NewLocales(i18ntest.Catalog(t), core.Fixed(core.Shared{})),
			Access: acc, Members: client.Caches,
		}, slog.New(slog.DiscardHandler))
		noop := func(discord.MessageCommandInteractionData, *handler.CommandEvent) error { return nil }
		if err := h.Register(messageCommands{
			{Create: discord.MessageCommandCreate{Name: "Ban author"}, Handle: noop, Cap: mod.CapBan},
			{Create: discord.MessageCommandCreate{Name: "Warn author"}, Handle: noop, Cap: mod.CapWarn},
			{Create: discord.MessageCommandCreate{Name: "Quote"}, Handle: noop, Cap: core.Public},
		}); err != nil {
			t.Fatal(err)
		}
		got := map[string]*discord.Permissions{}
		for _, c := range cmdsync.New(client.Rest, client.ApplicationID, discordtest.GuildID, h, acc, permissions.NewCheck(client.ApplicationID, discordtest.GuildID, h, client.Caches, client), slog.New(slog.DiscardHandler)).Commands() {
			got[c.CommandName()] = memberPermissions(t, c)
		}
		if p := got["Ban author"]; p == nil || *p != discord.PermissionBanMembers || got["Warn author"] != nil || got["Quote"] != nil {
			t.Errorf("default_member_permissions %v, want Ban Members on Ban author only", got)
		}
	})
}

// messageCommands is a module with message commands only.
type messageCommands []core.MessageCommand

func (messageCommands) Name() string                             { return "messages" }
func (m messageCommands) MessageCommands() []core.MessageCommand { return m }

func commandPickerVisibility(t *testing.T, mode core.Mode) {
	t.Helper()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	cfg.CLISocket = "" // none
	set := defaultSettings(t)
	set.modes = allModes(mode)
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, testdb.Pool(t), i18ntest.Catalog(t),
		discordtest.Client(&discordtest.Rest{}), readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
	if err != nil {
		t.Fatal(err)
	}
	cs := built.sync
	want := map[string]discord.Permissions{
		"timeout": discord.PermissionModerateMembers, "untimeout": discord.PermissionModerateMembers,
		"kick": discord.PermissionKickMembers, "ban": discord.PermissionBanMembers, "softban": discord.PermissionBanMembers,
		"tempban": discord.PermissionBanMembers, "unban": discord.PermissionBanMembers,
		"purge": discord.PermissionManageMessages, "Purge to here": discord.PermissionManageMessages,
		"slowmode": discord.PermissionManageChannels, "lock": discord.PermissionManageChannels, "unlock": discord.PermissionManageChannels, "lockdown": discord.PermissionManageChannels,
		"emoji": discord.PermissionCreateGuildExpressions, emoji.CmdAddEmoji: discord.PermissionCreateGuildExpressions,
		"emoji-manage": discord.PermissionManageGuildExpressions,
	}
	seen := 0
	for _, c := range cs.Commands() {
		got := memberPermissions(t, c)
		w, hidden := want[c.CommandName()]
		if hidden {
			seen++
		}
		if hidden && (got == nil || *got != w) || !hidden && got != nil {
			t.Errorf("%s: default_member_permissions %v, want %v (set %v)", c.CommandName(), got, w, hidden)
		}
	}
	if seen != len(want) {
		t.Errorf("%d commands with a required permission registered, want %d", seen, len(want))
	}
}

// memberPermissions is c's default_member_permissions, nil when unset; it fails for a command
// type the bot doesn't register.
func memberPermissions(t *testing.T, c discord.ApplicationCommandCreate) *discord.Permissions {
	t.Helper()
	var p omit.Omit[*discord.Permissions]
	switch c := c.(type) {
	case discord.SlashCommandCreate:
		p = c.DefaultMemberPermissions
	case discord.MessageCommandCreate:
		p = c.DefaultMemberPermissions
	default:
		t.Fatalf("command %T", c)
	}
	if p.IsZero() {
		return nil
	}
	return p.Value
}

func ids(caps []core.Capability) []core.CapID {
	out := make([]core.CapID, len(caps))
	for i := range caps {
		out[i] = caps[i].ID
	}
	return out
}

// TestEveryoneOnRealCatalog: on the real catalog only status.view may reach
// @everyone (ADR 0018 §4); a grant of status.view to it holds for a member with no roles,
// and dashboard.use (sensitive), levels.xp and mod.warn granted to it, directly or through a
// custom group, are ignored and reported.
func TestEveryoneOnRealCatalog(t *testing.T) {
	t.Parallel()
	const guild snowflake.ID = 1215000000000000001
	cat, err := accessCatalog(i18ntest.Catalog(t), guild)
	if err != nil {
		t.Fatal(err)
	}
	var everyoneOK []core.CapID
	for _, c := range cat.Capabilities() {
		if c.EveryoneOK {
			everyoneOK = append(everyoneOK, c.ID)
		}
		if c.ID == dashboard.CapUse && (!c.Sensitive || c.EveryoneOK) {
			t.Errorf("dashboard.use: sensitive %v, everyone OK %v", c.Sensitive, c.EveryoneOK)
		}
	}
	if want := []core.CapID{"status.view"}; !slices.Equal(everyoneOK, want) {
		t.Errorf("everyone OK = %v, want %v", everyoneOK, want)
	}
	doc := access.SettingsSpec(guild).Default()
	doc.Groups = []access.Group{{ID: "all", Name: "All", Roles: []snowflake.ID{guild}}}
	doc.Grants = []access.GrantRecord{
		{Capability: "status.view", Roles: []snowflake.ID{guild}},
		{Capability: string(dashboard.CapUse), Roles: []snowflake.ID{guild}},
		{Capability: "levels.xp", Roles: []snowflake.ID{guild}},
		{Capability: "mod.warn", Groups: []string{"all"}},
	}
	svc := access.New(cat, core.Fixed(doc), nil, slog.New(slog.DiscardHandler))
	nobody := core.Member{UserID: 1215000000000000500}
	if !svc.Can(nobody, "status.view") {
		t.Error("status.view to @everyone refused a member with no roles")
	}
	for _, c := range []core.CapID{dashboard.CapUse, "levels.xp", "mod.warn"} {
		if svc.Can(nobody, c) {
			t.Errorf("%s reached @everyone", c)
		}
	}
	skipped := svc.Skipped()
	got := make([]string, 0, len(skipped))
	for _, r := range skipped {
		got = append(got, r.String())
	}
	want := []string{
		"grant dashboard.use ignored: names @everyone", "grant levels.xp ignored: names @everyone",
		"grant mod.warn ignored: names @everyone",
	}
	if !slices.Equal(got, want) {
		t.Errorf("skipped = %q, want %q", got, want)
	}
}
