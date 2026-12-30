package mod

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/banlock"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people/peopletest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// IDs of the tests' guild members and roles.
const (
	ownerID   = snowflake.ID(1215000000000000010)
	staffID   = snowflake.ID(1215000000000000020)
	memberID  = snowflake.ID(1215000000000000021) // the member the cases are about
	staffRole = snowflake.ID(1215000000000000030)
	modRole   = snowflake.ID(1215000000000000031) // moderation permissions, not a staff role
	adminRole = snowflake.ID(1215000000000000033)
	unknown   = snowflake.ID(1215000000000000099) // a role not in the cache
	bareMod   = snowflake.ID(1215000000000000038) // in Moderators, without Discord's moderation permissions
	modLog    = snowflake.ID(1215000000000000050)
	botRole   = snowflake.ID(1215000000000000034) // the bot's highest role
	highRole  = snowflake.ID(1215000000000000035) // above the bot's
	midRole   = snowflake.ID(1215000000000000036) // below the bot's, above the staff role
	tieAbove  = snowflake.ID(1215000000000000032) // at the bot's position, an older ID: above it
	tieBelow  = snowflake.ID(1215000000000000037) // at the bot's position, a newer ID: below it
	guildName = "Some *server*"
)

// botPermissions are the bot role's and the staff role's: what the actions need.
const botPermissions = Permissions

// testNow is the tests' clock.
func testNow() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }

type testEnv struct {
	host   *host.Host
	mod    *Module // the module the host runs, for calls past the host
	client *bot.Client
	rest   *discordtest.Rest
	pool   *pgxpool.Pool
	svc    *cases.Service
	posts  *logpost.Poster
	deps   Deps
}

// restarted is e with a new module on the same database and Discord, as after a restart. Its loop
// and commands are called directly: the host keeps the first.
func (e testEnv) restarted() testEnv {
	e.mod = New(e.deps)
	e.mod.readWait = 0
	return e
}

// loopless is the module without the jobs the tests run themselves, step by step: the loop of the unbans, those of the
// native cases, what ends an earlier run's actions, and with lockless the loop of the locks.
type loopless struct {
	*Module
	lockless bool
}

func (m loopless) Jobs() []core.Job {
	return slices.DeleteFunc(m.Module.Jobs(), func(j core.Job) bool {
		return j.Name == "unban" || j.Name == "interrupted" || strings.HasPrefix(j.Name, "native") || m.lockless && j.Name == "locks"
	})
}

// staffMember is staffID as Discord has them, the commands' caller and the dashboard's viewer.
func staffMember() discord.Member {
	return discord.Member{User: discord.User{ID: staffID, Username: callerName}, GuildID: discordtest.GuildID, RoleIDs: []snowflake.ID{staffRole}}
}

// newEnv builds the module on an inline host over a fresh database, with the guild and its roles
// cached for the staff rule and the mod log on.
func newEnv(t *testing.T) testEnv {
	t.Helper()
	return newEnvWith(t, envOpts{})
}

// envOpts change the module newEnvWith builds: a store wrapped around the cases service, the
// module's log handler, the section's resolver (peopletest.Names when nil), the module's locales
// (testLocales when nil), its clock (testNow when nil), what it calls of Discord wrapped, and the
// global rate limit.
type envOpts struct {
	wrap    func(caseStore) caseStore
	log     slog.Handler
	people  peopleResolver
	locales locales
	now     func() time.Time
	rest    func(discordREST) discordREST
	global  actionq.GlobalLimit
	logs    func() []snowflake.ID // the channels the bot logs to; the mod log alone when nil
	own     core.Source[Settings] // the module's own; no native cases when nil
	// prefix is what calls a saved command; "!" when nil.
	prefix func() (string, bool)
	wait   time.Duration // how long a purge or lock waits for its result, the module's own when 0
	// lockless: the locks' work isn't done but by the test.
	lockless bool
}

// twoLocales answer the member with one printer and write what the server reads with another.
type twoLocales struct{ member, server *i18n.Printer }

func (l twoLocales) ForInteraction(discord.Interaction) *i18n.Printer { return l.member }
func (l twoLocales) ForServer() *i18n.Printer                         { return l.server }
func (twoLocales) Descriptions(core.Msg) map[discord.Locale]string    { return nil }

// testLocales are the shipped English for both.
func testLocales(tb testing.TB) twoLocales {
	tb.Helper()
	en := i18ntest.Catalog(tb).Printer()
	return twoLocales{member: en, server: en}
}

// newEnvWith is newEnv with o.
func newEnvWith(t *testing.T, o envOpts) testEnv {
	t.Helper()
	pool := testdb.Pool(t)
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: ownerID, Name: guildName}})
	c.Caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID}) // @everyone
	c.Caches.AddRole(discord.Role{ID: staffRole, GuildID: discordtest.GuildID, Position: 5, Permissions: botPermissions})
	c.Caches.AddRole(discord.Role{ID: bareMod, GuildID: discordtest.GuildID, Position: 4})
	c.Caches.AddRole(discord.Role{ID: modRole, GuildID: discordtest.GuildID, Position: 3, Permissions: discord.PermissionBanMembers |
		discord.PermissionModerateMembers | discord.PermissionManageMessages})
	c.Caches.AddRole(discord.Role{ID: adminRole, GuildID: discordtest.GuildID, Position: 8, Permissions: discord.PermissionAdministrator})
	c.Caches.AddRole(discord.Role{ID: botRole, GuildID: discordtest.GuildID, Position: 10, Permissions: botPermissions})
	c.Caches.AddRole(discord.Role{ID: tieAbove, GuildID: discordtest.GuildID, Position: 10})
	c.Caches.AddRole(discord.Role{ID: tieBelow, GuildID: discordtest.GuildID, Position: 10})
	c.Caches.AddRole(discord.Role{ID: highRole, GuildID: discordtest.GuildID, Position: 20})
	c.Caches.AddRole(discord.Role{ID: midRole, GuildID: discordtest.GuildID, Position: 6})
	c.Caches.AddMember(discord.Member{
		User: discord.User{ID: discordtest.SelfID, Bot: true}, GuildID: discordtest.GuildID,
		RoleIDs: []snowflake.ID{botRole},
	})
	r.SetMember(staffMember())
	log := slog.New(slog.DiscardHandler)
	shared := core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}})
	if o.logs == nil {
		o.logs = func() []snowflake.ID { return []snowflake.ID{modLog} }
	}
	posts := logpost.New(r, time.Now, log)
	svc := cases.NewService(pool, shared, posts, r, time.Now, log)
	acc := testAccess(t)
	h := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID,
		Intents: gateway.IntentGuilds | gateway.IntentGuildModeration | gateway.IntentGuildMessages | gateway.IntentMessageContent, Inline: true, Access: acc, Members: c.Caches,
	}, log)
	var store caseStore = svc
	if o.wrap != nil {
		store = o.wrap(svc)
	}
	modLogger := log
	if o.log != nil {
		modLogger = slog.New(o.log)
	}
	sec := Section{People: o.people, Read: func(ctx context.Context, fn func(q db.DBTX) error) error {
		return db.Read(ctx, pool, fn)
	}}
	if sec.People == nil {
		sec.People = &peopletest.Names{}
	}
	if o.locales == nil {
		o.locales = testLocales(t)
	}
	if o.now == nil {
		o.now = testNow
	}
	var modREST discordREST = r
	if o.rest != nil {
		modREST = o.rest(r)
	}
	if o.own == nil {
		o.own = core.Fixed(Settings{})
	}
	if o.prefix == nil {
		o.prefix = func() (string, bool) { return "!", true }
	}
	deps := Deps{
		Prefix: o.prefix, PrefixFix: core.FixSetting("tags", "prefix"),
		Settings: o.own, GuildID: discordtest.GuildID, DB: pool, Cases: store, REST: modREST, Access: acc, Caches: c.Caches, Self: c, Locales: o.locales,
		Posts: posts, Shared: shared, LogChannels: o.logs, Global: o.global, BanLocks: banlock.New(), Section: sec, Now: o.now, Log: modLogger,
	}
	m := New(deps)
	m.readWait = 0
	if o.wait != 0 {
		m.purgeWait = o.wait
	}
	registered := loopless{Module: m, lockless: o.lockless}
	if err := h.Register(registered); err != nil {
		t.Fatal(err)
	}
	if err := h.Chain(registered); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return testEnv{host: h, mod: m, client: c, rest: r, pool: pool, svc: svc, posts: posts, deps: deps}
}

// startDMCoolOff starts the cases service's DM cool-off: a DM to another user refused with
// 40003. Later DMs are skipped.
func (e testEnv) startDMCoolOff(t *testing.T) {
	t.Helper()
	const other = snowflake.ID(1215000000000000098)
	tooFast := &rest.Error{Code: rest.JSONErrorCodeOpeningDirectMessagesTooFast, Message: "Opening DMs too fast"}
	e.rest.FailWhere(discordtest.MethodCreateDMChannel, tooFast, func(c discordtest.Call) bool { return c.UserID == other })
	if got := e.svc.SendDM(t.Context(), other, cases.DMAutomatic, discord.Embed{}); got != cases.DMFailed {
		t.Fatalf("40003 DM = %q, want failed", got)
	}
}

// openCases opens n warnings about memberID, case i with reason "reason i".
func (e testEnv) openCases(t *testing.T, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		if _, err := e.svc.Create(t.Context(), e.pool, cases.New{
			GuildID: discordtest.GuildID, Action: "warn", TargetID: memberID, ModeratorID: staffID, Reason: fmt.Sprintf("reason %d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// memberJSON is the interaction's member: user with roles; its permissions (channel-level, as
// Discord sends them) include Ban Members, so only the cached roles may decide.
func memberJSON(user snowflake.ID, roles ...snowflake.ID) string {
	ids := make([]string, len(roles))
	for i, r := range roles {
		ids[i] = fmt.Sprintf("%q", r.String())
	}
	return fmt.Sprintf(`{"user":{"id":"%d","username":"someone"},"roles":[%s],"permissions":"4"}`, user, strings.Join(ids, ","))
}

func caseCmd(c *bot.Client, number int, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
	return discordtest.Slash(c, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","member":%s,
		"data":{"type":1,"id":"4","name":"case","options":[{"type":4,"name":"number","value":%d}]}}`,
		discordtest.GuildID, memberJSON(user, roles...), number))
}

func historyCmd(c *bot.Client, target, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
	return discordtest.Slash(c, fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","member":%s,
		"data":{"type":1,"id":"4","name":"history","options":[{"type":6,"name":"member","value":"%d"}],
		"resolved":{"users":{"%d":{"id":"%d","username":"target"}}}}}`,
		discordtest.GuildID, memberJSON(user, roles...), target, target, target))
}

func pageButton(c *bot.Client, customID string, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
	return discordtest.Interaction(c, fmt.Sprintf(`{"type":3,"id":"1","application_id":"2","token":"t","guild_id":"%d","member":%s,
		"message":{"id":"9","channel_id":"8"},"data":{"component_type":2,"custom_id":%q}}`,
		discordtest.GuildID, memberJSON(user, roles...), customID))
}

// one returns the only response, failing unless there is exactly one.
func one(t *testing.T, got *discordtest.Responses) discordtest.Response {
	t.Helper()
	all := got.All()
	if len(all) != 1 {
		t.Fatalf("responses = %+v, want one", all)
	}
	return all[0]
}

// ephemeralMessage returns the response as an ephemeral new message, failing otherwise.
func ephemeralMessage(t *testing.T, r discordtest.Response) discord.MessageCreate {
	t.Helper()
	mc, ok := r.Data.(discord.MessageCreate)
	if r.Type != discord.InteractionResponseTypeCreateMessage || !ok || mc.Flags&discord.MessageFlagEphemeral == 0 {
		t.Fatalf("response %+v, want an ephemeral message", r)
	}
	return mc
}

func TestCommands(t *testing.T) {
	t.Parallel()
	m := New(Deps{Locales: testLocales(t), Now: testNow, Log: slog.New(slog.DiscardHandler)})
	if m.Name() != "mod" {
		t.Errorf("name = %q", m.Name())
	}
	cmds := m.Commands()
	names := make([]string, 0, len(cmds))
	for _, c := range cmds {
		names = append(names, c.Create.Name)
		if !c.Create.DefaultMemberPermissions.IsZero() || !reflect.DeepEqual(c.Create.Contexts,
			[]discord.InteractionContextType{discord.InteractionContextTypeGuild}) {
			t.Errorf("/%s: permissions %v contexts %v, want no Discord-side gate, guild only", c.Create.Name,
				c.Create.DefaultMemberPermissions, c.Create.Contexts)
		}
	}
	want := []string{"case", "history", "reason", "note", "warn", "timeout", "untimeout", "kick", "ban", "tempban", "softban", "unban", "purge", "slowmode", "lock", "unlock", "lockdown"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("commands = %v, want %v", names, want)
	}
	for i, n := range []int{1, 1, 2, 2, 3, 4, 2, 3, 4, 5, 4, 2, 6, 2, 3, 1, 2} {
		if len(cmds[i].Create.Options) != n {
			t.Errorf("/%s options = %+v, want %d", cmds[i].Create.Name, cmds[i].Create.Options, n)
		}
	}
	if o, ok := cmds[0].Create.Options[0].(discord.ApplicationCommandOptionInt); !ok || !o.Required || o.MinValue == nil || *o.MinValue != 1 {
		t.Errorf("/case option = %+v, want a required integer from 1", cmds[0].Create.Options[0])
	}
	if o, ok := cmds[1].Create.Options[0].(discord.ApplicationCommandOptionUser); !ok || !o.Required {
		t.Errorf("/history option = %+v, want a required user", cmds[1].Create.Options[0])
	}
	if o, ok := cmds[2].Create.Options[0].(discord.ApplicationCommandOptionInt); !ok || o.Name != "case" || !o.Required ||
		o.MinValue == nil || *o.MinValue != 1 {
		t.Errorf("/reason case = %+v, want a required integer from 1", cmds[2].Create.Options[0])
	}
	for _, i := range []int{3, 4} {
		if o, ok := cmds[i].Create.Options[0].(discord.ApplicationCommandOptionUser); !ok || o.Name != "member" || !o.Required {
			t.Errorf("/%s member = %+v, want a required user", cmds[i].Create.Name, cmds[i].Create.Options[0])
		}
	}
	// The reason, or the note's text, is capped at cases.MaxReason in Discord's client too.
	for _, i := range []int{2, 3, 4} {
		o, ok := cmds[i].Create.Options[1].(discord.ApplicationCommandOptionString)
		if !ok || !o.Required || o.MinLength == nil || *o.MinLength != 1 || o.MaxLength == nil || *o.MaxLength != cases.MaxReason {
			t.Errorf("/%s text option = %+v, want a required string of 1 to %d", cmds[i].Create.Name, cmds[i].Create.Options[1],
				cases.MaxReason)
		}
	}
	if o, ok := cmds[4].Create.Options[2].(discord.ApplicationCommandOptionBool); !ok || o.Name != "dm" || o.Required {
		t.Errorf("/warn dm = %+v, want an optional boolean", cmds[4].Create.Options[2])
	}
	checkMemberCommands(t, cmds[5:11])
}

// checkMemberCommands checks the member actions' options: the target first (a user, required),
// then the rest optional but /timeout's duration, the reason capped at cases.MaxReason.
func checkMemberCommands(t *testing.T, cmds []core.Command) {
	t.Helper()
	want := map[string][]string{
		"timeout": {"member", "duration", "reason", "dm"}, "untimeout": {"member", "reason"}, "kick": {"member", "reason", "dm"},
		"ban": {"user", "reason", "delete_messages", "dm"}, "softban": {"member", "reason", "delete_messages", "dm"},
		"tempban": {"user", "duration", "reason", "delete_messages", "dm"},
		"unban":   {"user", "reason"},
	}
	for j := range cmds {
		c := &cmds[j]
		names := make([]string, 0, len(c.Create.Options))
		for i, o := range c.Create.Options {
			names = append(names, o.OptionName())
			switch o := o.(type) {
			case discord.ApplicationCommandOptionUser:
				if i != 0 || !o.Required {
					t.Errorf("/%s %s = %+v, want the required first option", c.Create.Name, o.Name, o)
				}
			case discord.ApplicationCommandOptionString:
				if o.Required != (o.Name == "duration") {
					t.Errorf("/%s %s required = %v", c.Create.Name, o.Name, o.Required)
				}
				if o.Name == "reason" && (o.MaxLength == nil || *o.MaxLength != cases.MaxReason) {
					t.Errorf("/%s reason = %+v, want at most %d characters", c.Create.Name, o, cases.MaxReason)
				}
			case discord.ApplicationCommandOptionBool:
				if o.Required {
					t.Errorf("/%s dm is required", c.Create.Name)
				}
			default:
				t.Errorf("/%s option %+v", c.Create.Name, o)
			}
		}
		if !reflect.DeepEqual(names, want[c.Create.Name]) {
			t.Errorf("/%s options = %v, want %v", c.Create.Name, names, want[c.Create.Name])
		}
	}
}

// TestGates: every command and the page buttons are gated on their capability (ADR 0018 §11).
// Staff read and edit cases; Moderators (staffRole is in both) warn, note and act; Discord's
// moderation permissions grant the actions they mirror by hand; a Moderator without one is told
// which; a cache that can't resolve the caller gives the host's error reply, never the data.
func TestGates(t *testing.T) {
	t.Parallel()
	const ok, refused, failed = "ok", "Not allowed.", "error"
	type caller struct {
		name  string
		user  snowflake.ID
		roles []snowflake.ID
	}
	callers := []caller{
		{"staff and moderator role", staffID, []snowflake.ID{staffRole}},
		{"owner", ownerID, nil},
		{"administrator", staffID, []snowflake.ID{adminRole}},
		{"moderation permissions by hand", staffID, []snowflake.ID{modRole}},
		{"moderator without the permissions", staffID, []snowflake.ID{bareMod}},
		{"no roles", staffID, nil},
		{"role not cached", staffID, []snowflake.ID{staffRole, unknown}},
	}
	type send func(c *bot.Client, user snowflake.ID, roles ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses)
	type use struct {
		name string
		send send
		want []string // per caller, in order
	}
	reads := []string{ok, ok, ok, refused, ok, refused, failed}
	action := func(missing string, byHand bool) []string {
		hand := refused
		if byHand {
			hand = ok
		}
		return []string{ok, ok, ok, hand, "Missing: " + missing + ".", refused, failed}
	}
	uses := []use{
		{"case", func(c *bot.Client, u snowflake.ID, r ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
			return caseCmd(c, 1, u, r...)
		}, reads},
		{"history", func(c *bot.Client, u snowflake.ID, r ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
			return historyCmd(c, memberID, u, r...)
		}, reads},
		{"page button", func(c *bot.Client, u snowflake.ID, r ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
			return pageButton(c, fmt.Sprintf("/mod/history/%d/2", memberID), u, r...)
		}, reads},
		{"reason", func(c *bot.Client, u snowflake.ID, r ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
			return reasonCmd(c, 1, "edited", u, r...)
		}, reads},
		{"note", func(c *bot.Client, u snowflake.ID, r ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
			return noteCmd(c, memberID, "noted", u, r...)
		}, reads},
		{"warn", func(c *bot.Client, u snowflake.ID, r ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
			return warnCmd(c, warnArgs{target: target{id: memberID, member: true}, reason: "rude"}, u, r...)
		}, reads},
		{"timeout", memberAction("timeout"), action("Moderate Members", true)},
		{"untimeout", memberAction("untimeout"), action("Moderate Members", true)},
		{"kick", memberAction("kick"), action("Kick Members", false)},
		{"ban", memberAction("ban"), action("Ban Members", true)},
		{"tempban", memberAction("tempban"), action("Ban Members", true)},
		{"softban", memberAction("softban"), action("Ban Members", true)},
		{"unban", memberAction("unban"), action("Ban Members", true)},
		{"purge", inChannel("purge", `{"type":4,"name":"count","value":1}`), action("Manage Messages", true)},
		{"purge to here", purgeHereBy, action("Manage Messages", true)},
		{"purge button", func(c *bot.Client, u snowflake.ID, r ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
			return pressIn(c, general, "/mod/purge/x", testNow(), u, r...)
		}, []string{"Expired.", "Expired.", "Expired.", "Expired.", "Missing: Manage Messages.", refused, failed}},
		{"slowmode", inChannel("slowmode", `{"type":3,"name":"delay","value":"30s"}`), action("Manage Channels", false)},
		{"lock", inChannel("lock", ""), action("Manage Channels", false)},
		{"unlock", inChannel("unlock", ""), action("Manage Channels", false)},
		{"lockdown start", inChannel("lockdown", `{"type":1,"name":"start","options":[]}`), action("Manage Channels", false)},
		{"lockdown end", inChannel("lockdown", `{"type":1,"name":"end","options":[]}`), action("Manage Channels", false)},
		{"lockdown button", func(c *bot.Client, u snowflake.ID, r ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
			return pressIn(c, general, "/mod/lockdown/x", testNow(), u, r...)
		}, []string{"Expired.", "Expired.", "Expired.", refused, "Missing: Manage Channels.", refused, failed}},
	}
	// One database and host for every caller: cases are read or added, never edited.
	e := newChannelEnv(t, envOpts{})
	e.openCases(t, 11)
	for _, use := range uses {
		for i, tt := range callers {
			want := use.want[i]
			t.Run(use.name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				ev, got := use.send(e.client, tt.user, tt.roles...)
				e.host.OnEvent(ev)
				r := one(t, got)
				if want == ok {
					checkAnswered(t, r)
					return
				}
				mc := ephemeralMessage(t, r)
				if len(mc.Embeds) != 0 || len(mc.Components) != 0 {
					t.Errorf("refusal carries data: %+v", mc)
				}
				if want == failed {
					if mc.Content != "Error. Logged." {
						t.Errorf("content = %q, want the error reply", mc.Content)
					}
					return
				}
				if mc.Content != want {
					t.Errorf("content = %q, want %q", mc.Content, want)
				}
			})
		}
	}
}

// memberAction sends cmd's happy path (validArgs) as the given caller.
func memberAction(cmd string) func(c *bot.Client, user snowflake.ID, roles ...snowflake.ID,
) (*events.InteractionCreate, *discordtest.Responses) {
	return func(c *bot.Client, u snowflake.ID, r ...snowflake.ID) (*events.InteractionCreate, *discordtest.Responses) {
		return actionCmd(c, validArgs(cmd), u, r...)
	}
}

// checkAnswered checks that r is an answer with data (an ephemeral embed, the page update), a
// command's ephemeral result ("Case 12: note.") or /warn's ephemeral deferral.
func checkAnswered(t *testing.T, r discordtest.Response) {
	t.Helper()
	if r.Type == discord.InteractionResponseTypeUpdateMessage {
		return
	}
	if r.Type == discord.InteractionResponseTypeDeferredCreateMessage {
		if mc, ok := r.Data.(discord.MessageCreate); !ok || mc.Flags&discord.MessageFlagEphemeral == 0 {
			t.Errorf("deferral %+v, want an ephemeral one", r)
		}
		return
	}
	if mc := ephemeralMessage(t, r); len(mc.Embeds) != 1 && !strings.HasPrefix(mc.Content, "Case ") {
		t.Errorf("answer %+v, want the embed or the result", mc)
	}
}

func TestCase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.openCases(t, 2)

	ev, got := caseCmd(e.client, 2, staffID, staffRole)
	e.host.OnEvent(ev)
	mc := ephemeralMessage(t, one(t, got))
	want, ok, err := e.svc.Get(t.Context(), e.pool, discordtest.GuildID, 2)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if len(mc.Embeds) != 1 || !reflect.DeepEqual(mc.Embeds[0], cases.Embed(want)) {
		t.Errorf("embeds = %+v, want case 2's", mc.Embeds)
	}

	// A posted case shows the alert it was posted with too.
	if _, err := e.pool.Exec(t.Context(), `UPDATE cases SET log_channel_id = 1, log_message_id = 2,
		log_extra = '[{"title": "Honeypot: banned"}]' WHERE number = 2`); err != nil {
		t.Fatal(err)
	}
	ev, got = caseCmd(e.client, 2, staffID, staffRole)
	e.host.OnEvent(ev)
	if mc := ephemeralMessage(t, one(t, got)); len(mc.Embeds) != 2 || mc.Embeds[1].Title != "Honeypot: banned" {
		t.Errorf("posted case: embeds %+v, want the case and its alert", mc.Embeds)
	}

	ev, got = caseCmd(e.client, 3, staffID, staffRole)
	e.host.OnEvent(ev)
	if mc := ephemeralMessage(t, one(t, got)); mc.Content != "Case 3: not found." || len(mc.Embeds) != 0 {
		t.Errorf("missing case: %+v", mc)
	}
}

// checkHistory checks a /history answer: title, footer, the case numbers listed, and the
// buttons' custom IDs and states (nil when there are none).
func checkHistory(t *testing.T, embeds []discord.Embed, comps []discord.LayoutComponent, title, footer string, numbers []int,
	buttons []string,
) {
	t.Helper()
	if len(embeds) != 1 {
		t.Fatalf("embeds = %+v, want one", embeds)
	}
	e := embeds[0]
	if e.Title != title || e.Footer == nil || e.Footer.Text != footer {
		t.Errorf("title %q footer %+v, want %q and %q", e.Title, e.Footer, title, footer)
	}
	lines := strings.Split(e.Description, "\n")
	if lines[0] != fmt.Sprintf("Member: <@%d> (`%d`)", memberID, memberID) {
		t.Errorf("first line = %q", lines[0])
	}
	var got []int
	for _, l := range lines[1:] {
		var n int
		if _, err := fmt.Sscanf(l, "**Case %d:", &n); err == nil {
			got = append(got, n)
			if !strings.Contains(l, fmt.Sprintf("reason %d", n)) {
				t.Errorf("line %q lacks its reason", l)
			}
		}
	}
	if !reflect.DeepEqual(got, numbers) {
		t.Errorf("cases listed = %v, want %v", got, numbers)
	}
	var gotButtons []string
	for _, c := range comps {
		row, ok := c.(discord.ActionRowComponent)
		if !ok {
			t.Fatalf("component %+v is not an action row", c)
		}
		for _, b := range row.Components {
			btn, ok := b.(discord.ButtonComponent)
			if !ok {
				t.Fatalf("component %+v is not a button", b)
			}
			gotButtons = append(gotButtons, fmt.Sprintf("%s %s disabled=%v", btn.Label, btn.CustomID, btn.Disabled))
		}
	}
	if !reflect.DeepEqual(gotButtons, buttons) {
		t.Errorf("buttons = %q, want %q", gotButtons, buttons)
	}
}

func span(from, to int) []int {
	var out []int
	for n := from; n >= to; n-- {
		out = append(out, n)
	}
	return out
}

// TestHistoryPaging: /history lists the newest ten; the buttons turn the pages, and a page past
// the last shows the last.
func TestHistoryPaging(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.openCases(t, 23)
	id := func(page int) string { return fmt.Sprintf("/mod/history/%d/%d", memberID, page) }

	ev, got := historyCmd(e.client, memberID, staffID, staffRole)
	e.host.OnEvent(ev)
	mc := ephemeralMessage(t, one(t, got))
	checkHistory(t, mc.Embeds, mc.Components, "History: 23 cases", "Page 1 of 3", span(23, 14),
		[]string{"Previous " + id(0) + " disabled=true", "Next " + id(2) + " disabled=false"})
	if mc.AllowedMentions != nil && !reflect.DeepEqual(mc.AllowedMentions, &discord.AllowedMentions{}) {
		t.Errorf("allowed mentions = %+v", mc.AllowedMentions)
	}

	for _, tt := range []struct {
		page    int
		footer  string
		numbers []int
		buttons []string
	}{
		{2, "Page 2 of 3", span(13, 4), []string{"Previous " + id(1) + " disabled=false", "Next " + id(3) + " disabled=false"}},
		{3, "Page 3 of 3", span(3, 1), []string{"Previous " + id(2) + " disabled=false", "Next " + id(4) + " disabled=true"}},
		{9, "Page 3 of 3", span(3, 1), []string{"Previous " + id(2) + " disabled=false", "Next " + id(4) + " disabled=true"}},
	} {
		ev, got := pageButton(e.client, id(tt.page), staffID, staffRole)
		e.host.OnEvent(ev)
		r := one(t, got)
		mu, ok := r.Data.(discord.MessageUpdate)
		if r.Type != discord.InteractionResponseTypeUpdateMessage || !ok || mu.Embeds == nil || mu.Components == nil {
			t.Fatalf("page %d: response %+v, want an update of the message", tt.page, r)
		}
		checkHistory(t, *mu.Embeds, *mu.Components, "History: 23 cases", tt.footer, tt.numbers, tt.buttons)
	}

	// A page number too large for an int is a page past the last too.
	huge, gotHuge := pageButton(e.client, fmt.Sprintf("/mod/history/%d/%s", memberID, strings.Repeat("9", 40)), staffID, staffRole)
	e.host.OnEvent(huge)
	r := one(t, gotHuge)
	if mu, ok := r.Data.(discord.MessageUpdate); !ok || mu.Embeds == nil || (*mu.Embeds)[0].Footer.Text != "Page 3 of 3" {
		t.Errorf("huge page: response %+v, want the last page", r)
	}
}

func TestHistoryEmptyAndSingle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ev, got := historyCmd(e.client, memberID, staffID, staffRole)
	e.host.OnEvent(ev)
	mc := ephemeralMessage(t, one(t, got))
	checkHistory(t, mc.Embeds, mc.Components, "History: 0 cases", "Page 1 of 1", nil, nil)

	e.openCases(t, 1)
	ev, got = historyCmd(e.client, memberID, staffID, staffRole)
	e.host.OnEvent(ev)
	mc = ephemeralMessage(t, one(t, got))
	checkHistory(t, mc.Embeds, mc.Components, "History: 1 case", "Page 1 of 1", []int{1}, nil)
}

// TestHistoryBadButton: a custom ID that isn't a member and a page gets the host's error reply.
func TestHistoryBadButton(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, id := range []string{
		"/mod/history/x/1", fmt.Sprintf("/mod/history/%d/0", memberID), fmt.Sprintf("/mod/history/%d/y", memberID),
		fmt.Sprintf("/mod/history/%d/-%s", memberID, strings.Repeat("9", 40)),
	} {
		ev, got := pageButton(e.client, id, staffID, staffRole)
		e.host.OnEvent(ev)
		if mc := ephemeralMessage(t, one(t, got)); len(mc.Embeds) != 0 || mc.Content == "" {
			t.Errorf("%s: %+v, want the error reply", id, mc)
		}
	}
}

func TestHistoryView(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	p := cases.Page{Number: 1, Pages: 1, Total: 1, Cases: []cases.Case{
		{Number: 4, Action: "tempban", Reason: "  x_y\n\n  second\tline ", CreatedAt: created},
	}}
	v := History(testLocales(t).ForServer(), memberID, p)
	want := fmt.Sprintf("Member: <@%d> (`%d`)\n\n**Case 4: temporary ban** · <t:%d:d> · x\\_y second line", memberID, memberID,
		created.Unix())
	if len(v.Embeds) != 1 || v.Embeds[0].Description != want || len(v.Components) != 0 {
		t.Errorf("view = %+v, want description %q and no buttons", v, want)
	}
}

// testAccess is a real access service over the module's declarations: staffRole is Staff's and
// Moderators' role, bareMod Moderators' only.
func testAccess(tb testing.TB) *accesstest.Access {
	tb.Helper()
	return accesstest.New(tb, accesstest.Roles([]snowflake.ID{staffRole}, []snowflake.ID{staffRole, bareMod}),
		accesstest.Declaring("mod", Capabilities(), Scopes()),
		accesstest.Declaring("access", []core.Capability{{
			ID: "access.manage", Label: msgCapWarn(), Help: msgCapWarnHelp(), Locked: true,
		}}, nil))
}

// TestDeclarations pins the module's IDs, defaults and gates: grants are stored by ID.
func TestDeclarations(t *testing.T) {
	t.Parallel()
	got := make([]string, 0, len(Capabilities()))
	for _, c := range Capabilities() {
		got = append(got, fmt.Sprintf("%s %v perm=%d req=%t danger=%t sens=%t", c.ID, c.Default, c.Permission, c.Required,
			c.Dangerous, c.Sensitive))
	}
	want := []string{
		"mod.cases.view {[staff] [] false} perm=0 req=false danger=false sens=true",
		"mod.cases.edit {[staff] [] false} perm=0 req=false danger=false sens=false",
		"mod.warn {[moderators] [] false} perm=0 req=false danger=false sens=false",
		fmt.Sprintf("mod.timeout {[moderators] [] true} perm=%d req=true danger=false sens=false", discord.PermissionModerateMembers),
		fmt.Sprintf("mod.kick {[moderators] [] true} perm=%d req=true danger=true sens=false", discord.PermissionKickMembers),
		fmt.Sprintf("mod.ban {[moderators] [] true} perm=%d req=true danger=true sens=false", discord.PermissionBanMembers),
		fmt.Sprintf("mod.purge {[moderators] [] true} perm=%d req=true danger=true sens=false", discord.PermissionManageMessages),
		fmt.Sprintf("mod.channels {[moderators] [] true} perm=%d req=true danger=false sens=false", discord.PermissionManageChannels),
		fmt.Sprintf("mod.lockdown {[moderators] [] true} perm=%d req=true danger=true sens=false", discord.PermissionManageChannels),
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("capabilities\n got %v\nwant %v", got, want)
	}
	got = nil
	for _, s := range Scopes() {
		got = append(got, fmt.Sprintf("%s %v %s", s.ID, s.Default, s.Editor))
	}
	if want = []string{"mod.protected [staff] access.manage", "mod.lock_exempt [staff] access.manage"}; !slices.Equal(got, want) {
		t.Errorf("scopes %q", got)
	}
	m := &Module{locales: testLocales(t)}
	caps := map[string]core.CapID{}
	for _, c := range m.Commands() {
		maps.Copy(caps, c.Caps)
	}
	if got := fmt.Sprint(caps); got != "map[/ban:mod.ban /case:mod.cases.view /history:mod.cases.view /kick:mod.kick "+
		"/lock:mod.channels /lockdown/end:mod.lockdown /lockdown/start:mod.lockdown /note:mod.warn /purge:mod.purge /reason:mod.cases.edit /slowmode:mod.channels /softban:mod.ban /tempban:mod.ban /timeout:mod.timeout /unban:mod.ban "+
		"/unlock:mod.channels /untimeout:mod.timeout /warn:mod.warn]" {
		t.Errorf("Caps %s", got)
	}
	if got := fmt.Sprint(m.ComponentCaps()); got != "map[/history/{user}/{page}:mod.cases.view /lockdown/{token}:mod.lockdown /purge/{token}:mod.purge]" {
		t.Errorf("ComponentCaps %s", got)
	}
	if m.Cap() != CapCasesView {
		t.Errorf("section cap %s", m.Cap())
	}
}
