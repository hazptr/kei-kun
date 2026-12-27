package cmdsync

import (
	"log/slog"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

const (
	staffRole snowflake.ID = 1215000000000000021
	modRole   snowflake.ID = 1215000000000000022
	helpers   snowflake.ID = 1215000000000000023
)

const (
	manageMessages  = discord.PermissionManageMessages
	moderateMembers = discord.PermissionModerateMembers
	kickMembers     = discord.PermissionKickMembers
)

// listed is a host with a command gated each way a stand-in depends on; on is whether /extra
// and /things' subcommand more are offered.
type listed struct{ on atomic.Bool }

func (*listed) Commands() []discord.ApplicationCommandCreate {
	sub := func(names ...string) (out []discord.ApplicationCommandOption) {
		for _, n := range names {
			out = append(out, discord.ApplicationCommandOptionSubCommand{Name: n})
		}
		return out
	}
	return []discord.ApplicationCommandCreate{
		discord.SlashCommandCreate{Name: "warn"},
		discord.MessageCommandCreate{Name: "Note"},
		discord.SlashCommandCreate{Name: "case"},
		discord.SlashCommandCreate{Name: "hand"},
		discord.SlashCommandCreate{Name: "ban"},
		discord.SlashCommandCreate{Name: "both", Options: sub("case", "warn")},
		discord.SlashCommandCreate{Name: "bans", Options: sub("ban", "kick")},
		discord.SlashCommandCreate{Name: "tags", Options: sub("edit", "list")},
		discord.SlashCommandCreate{Name: "status"},
		discord.SlashCommandCreate{Name: "extra"},
		discord.SlashCommandCreate{Name: "things", Options: append(sub("one", "more"),
			discord.ApplicationCommandOptionSubCommandGroup{Name: "set", Options: []discord.ApplicationCommandOptionSubCommand{{Name: "more"}}})},
	}
}

func (*listed) CommandCap(p string) (core.CapID, bool) {
	c, ok := map[string]core.CapID{
		"/warn": "m.warn", "/Note": "m.warn", "/case": "m.case", "/hand": "m.hand", "/ban": "m.ban",
		"/both/case": "m.case", "/both/warn": "m.warn", "/bans/ban": "m.ban", "/bans/kick": "m.kick",
		"/tags/edit": "m.warn", "/tags/list": core.Public, "/status": "m.status",
		"/extra": core.Public, "/things/one": core.Public, "/things/more": core.Public, "/things/set/more": core.Public,
	}[p]
	return c, ok
}

func (l *listed) Offered(p string) bool {
	return l.on.Load() || !slices.Contains([]string{"/extra", "/things/more", "/things/set/more"}, p)
}

func (*listed) Permissions() discord.Permissions { return 0 }

func listedCaps() core.Module {
	grant := func(hand bool, groups ...core.GroupID) core.Grant { return core.Grant{Groups: groups, Hand: hand} }
	text := core.Msg{ID: "cmdsync.test", Pattern: "Test"}
	caps := []core.Capability{
		{ID: "m.warn", Default: grant(false, core.GroupModerators)},
		{ID: "m.case", Default: grant(false, core.GroupStaff)},
		{ID: "m.hand", Default: grant(true, core.GroupStaff), Permission: manageMessages},
		{ID: "m.ban", Default: grant(true, core.GroupModerators), Permission: discord.PermissionBanMembers, Required: true},
		{ID: "m.kick", Default: grant(false, core.GroupModerators), Permission: kickMembers, Required: true},
		{ID: "m.status", Default: grant(false, core.GroupStaff), EveryoneOK: true},
	}
	for i := range caps {
		caps[i].Label, caps[i].Help = text, text
	}
	return accesstest.Declaring("m", caps, nil)
}

// server is a server's roles, each with its permissions.
type server map[snowflake.ID]discord.Permissions

func setRole(c cache.Caches, id snowflake.ID, p discord.Permissions) {
	c.AddRole(discord.Role{ID: id, GuildID: discordtest.GuildID, Permissions: p})
}

// listEnv is a module on a real access service and the client's caches, its fake REST client counted.
type listEnv struct {
	*env
	host *listed
	doc  *accesstest.Doc
}

func newListEnv(t *testing.T, doc accesstest.Settings, roles server) *listEnv {
	t.Helper()
	e := &listEnv{env: newEnv(t), host: &listed{}}
	e.caches.RemoveRolesByGuildID(discordtest.GuildID)
	e.doc = accesstest.NewDoc(accesstest.InServer(discordtest.GuildID, doc))
	for id, p := range roles {
		setRole(e.caches, id, p)
	}
	e.m.host, e.m.caps = e.host, accesstest.Live(t, e.doc, listedCaps())
	return e
}

// set installs doc as a settings write does.
func (e *listEnv) set(doc accesstest.Settings) {
	e.doc.Set(accesstest.InServer(discordtest.GuildID, doc))
}

// shown is whom Discord has each of cmds shown to; a command for everyone isn't in it.
func shown(cmds []discord.ApplicationCommandCreate) map[string]discord.Permissions {
	out := map[string]discord.Permissions{}
	for _, c := range cmds {
		var p *discord.Permissions
		switch c := c.(type) {
		case discord.SlashCommandCreate:
			p = c.DefaultMemberPermissions.Value
		case discord.MessageCommandCreate:
			p = c.DefaultMemberPermissions.Value
		}
		if p != nil {
			out[c.CommandName()] = *p
		}
	}
	return out
}

// roles is an access document with staff's and moderators' role.
func roles() accesstest.Settings {
	return accesstest.Roles([]snowflake.ID{staffRole}, []snowflake.ID{modRole})
}

// TestStandIn: what a command without one Required permission is hidden by, over a real access
// service: what every role granted it has by itself and @everyone hasn't, for administrators only
// without a role, and not at all where somebody who may use it would lose it.
func TestStandIn(t *testing.T) {
	t.Parallel()
	ban, admin := discord.PermissionBanMembers, discord.PermissionAdministrator
	custom := func(grants ...accesstest.GrantRecord) accesstest.Settings {
		d := roles()
		d.Groups = []accesstest.Group{{ID: "helpers", Name: "Helpers", Roles: []snowflake.ID{helpers}}}
		d.Grants = grants
		return d
	}
	tests := []struct {
		name  string
		doc   accesstest.Settings
		roles server
		want  map[string]discord.Permissions
	}{
		{
			"every role has it", roles(),
			server{discordtest.GuildID: 0, staffRole: manageMessages, modRole: manageMessages | kickMembers},
			map[string]discord.Permissions{
				"warn": manageMessages, "Note": manageMessages, "case": manageMessages, "hand": manageMessages, "ban": ban,
				"both": manageMessages, "status": manageMessages,
			},
		},
		{
			"the next one all have", roles(),
			server{discordtest.GuildID: 0, staffRole: moderateMembers, modRole: manageMessages | moderateMembers},
			map[string]discord.Permissions{
				"warn": manageMessages, "Note": manageMessages, "case": moderateMembers, "ban": ban, "both": moderateMembers, "status": moderateMembers,
			},
		},
		{
			"an administrator role has all", roles(),
			server{discordtest.GuildID: 0, staffRole: manageMessages, modRole: admin},
			map[string]discord.Permissions{
				"warn": manageMessages, "Note": manageMessages, "case": manageMessages, "hand": manageMessages, "ban": ban,
				"both": manageMessages, "bans": ban, "status": manageMessages,
			},
		},
		{
			"one role without any", roles(),
			server{discordtest.GuildID: 0, staffRole: discord.PermissionViewAuditLog, modRole: manageMessages},
			map[string]discord.Permissions{"warn": manageMessages, "Note": manageMessages, "ban": ban},
		},
		{
			"everyone has it", roles(),
			server{discordtest.GuildID: manageMessages, staffRole: manageMessages, modRole: manageMessages | kickMembers},
			map[string]discord.Permissions{"warn": kickMembers, "Note": kickMembers, "ban": ban},
		},
		{
			// /bans: Ban members goes to the permission's holders by hand, Kick members to nobody.
			"no role granted",
			accesstest.Settings{},
			server{discordtest.GuildID: 0},
			map[string]discord.Permissions{"warn": 0, "Note": 0, "case": 0, "hand": manageMessages, "ban": ban, "both": 0, "bans": ban, "status": 0},
		},
		{
			"a role deleted", roles(),
			server{discordtest.GuildID: 0, modRole: moderateMembers},
			map[string]discord.Permissions{
				"warn": moderateMembers, "Note": moderateMembers, "case": moderateMembers, "ban": ban, "both": moderateMembers, "status": moderateMembers,
			},
		},
		{
			"granted to everyone, a group and a role",
			custom(accesstest.GrantRecord{Capability: "m.status", Roles: []snowflake.ID{discordtest.GuildID}},
				accesstest.GrantRecord{Capability: "m.warn", Groups: []string{"helpers"}},
				accesstest.GrantRecord{Capability: "m.case", Roles: []snowflake.ID{helpers}}),
			server{discordtest.GuildID: 0, staffRole: manageMessages, modRole: manageMessages, helpers: kickMembers},
			map[string]discord.Permissions{"warn": kickMembers, "Note": kickMembers, "case": kickMembers, "hand": manageMessages, "ban": ban, "both": kickMembers},
		},
		{
			"granted to nobody", custom(accesstest.GrantRecord{Capability: "m.warn"}),
			server{discordtest.GuildID: 0, staffRole: manageMessages, modRole: manageMessages},
			map[string]discord.Permissions{
				"warn": 0, "Note": 0, "case": manageMessages, "hand": manageMessages, "ban": ban, "both": manageMessages, "status": manageMessages,
			},
		},
		{
			"roles not cached", roles(),
			server{},
			map[string]discord.Permissions{"ban": ban},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := shown(newListEnv(t, tt.doc, tt.roles).m.Commands()); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("shown to %v, want %v", got, tt.want)
			}
		})
	}
}

// TestPickerCapsStandIn: a capability is noted with what its commands are shown to, administrators
// included, and one whose commands are visible isn't.
func TestPickerCapsStandIn(t *testing.T) {
	t.Parallel()
	doc := roles()
	doc.Grants = []accesstest.GrantRecord{{Capability: "m.warn"}, {Capability: "m.status", Roles: []snowflake.ID{discordtest.GuildID}}}
	e := newListEnv(t, doc, server{discordtest.GuildID: 0, staffRole: moderateMembers, modRole: moderateMembers})
	want := map[core.CapID][]discord.Permissions{
		"m.warn": {discord.PermissionAdministrator, moderateMembers}, // /warn, and /both with m.case
		"m.case": {moderateMembers}, "m.ban": {discord.PermissionBanMembers},
	}
	if got := e.m.PickerCaps(); !reflect.DeepEqual(got, want) {
		t.Errorf("PickerCaps = %v, want %v", got, want)
	}
}

// paths are the command paths last registered.
func (e *listEnv) paths() []string {
	cmds := e.r.GuildCommands(discordtest.GuildID)
	out := make([]string, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, commandPaths(c)...)
	}
	return out
}

// TestOffered: a path not offered isn't registered, alone or with its command or group, and comes back.
func TestOffered(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newListEnv(t, roles(), server{discordtest.GuildID: 0})
		all := []string{"/extra", "/things/more", "/things/set/more"}
		check := func(syncs int, offered bool) {
			t.Helper()
			got := e.paths()
			for _, p := range all {
				if slices.Contains(got, p) != offered {
					t.Errorf("%s registered = %v, want %v", p, !offered, offered)
				}
			}
			if !slices.Contains(got, "/things/one") || e.syncs() != syncs {
				t.Errorf("registered %v in %d registrations, want /things/one too and %d", got, e.syncs(), syncs)
			}
		}
		e.startJob(t)
		settle()
		check(1, false)
		e.host.on.Store(true)
		settle()
		check(2, true)
		e.host.on.Store(false)
		settle()
		check(3, false)
		if n := len(e.host.Commands()); n != 11 {
			t.Errorf("the host has %d commands, want all 11", n)
		}
	})
}

// settle waits until the job has found and registered a change.
func settle() {
	time.Sleep(3 * checkEvery)
	synctest.Wait()
}

// TestRefresh: the commands are registered again when, and only when, whom they are shown to
// changes: by a role, by the access settings, once for a burst.
func TestRefresh(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		both := manageMessages | moderateMembers
		e := newListEnv(t, roles(), server{discordtest.GuildID: 0, staffRole: both, modRole: both})
		e.startJob(t)
		check := func(what string, syncs int, warn discord.Permissions) {
			t.Helper()
			settle()
			time.Sleep(time.Hour) // nothing more follows
			synctest.Wait()
			got, ok := shown(e.r.GuildCommands(discordtest.GuildID))["warn"]
			if e.syncs() != syncs || got != warn || !ok {
				t.Errorf("%s: %d registrations, /warn shown to %v (%v), want %d, %v", what, e.syncs(), got, ok, syncs, warn)
			}
		}
		check("unchanged", 1, manageMessages)
		setRole(e.caches, modRole, moderateMembers)
		check("a role lost the permission", 2, moderateMembers)
		setRole(e.caches, modRole, moderateMembers|discord.PermissionViewAuditLog)
		setRole(e.caches, helpers, 0)
		check("a role edit that changes nothing", 2, moderateMembers)
		time.Sleep(checkEvery / 2) // so no edit meets a check
		for i := range 30 {        // each check finds another list than the last one did
			p := both
			if i%2 == 0 {
				p = moderateMembers
			}
			setRole(e.caches, modRole, p)
			time.Sleep(checkEvery / 5)
		}
		check("a burst", 3, manageMessages)
		doc := roles()
		doc.Scopes = []accesstest.ScopeRecord{}
		e.set(doc)
		check("a save that changes nothing", 3, manageMessages)
		doc.Grants = []accesstest.GrantRecord{{Capability: "m.warn"}}
		e.set(doc)
		check("access settings", 4, 0)
		e.caches.RemoveRolesByGuildID(discordtest.GuildID)
		check("roles not cached any more", 4, 0)
		if p, ok := shown(e.m.Commands())["warn"]; !ok || p != 0 {
			t.Errorf("/warn shown to %v (%v) without the roles, want as registered", p, ok)
		}
	})
}

// TestRolesLate: a start registers nothing before the server's roles are cached, then once, each command shown
// to whom it should be from the first time on.
func TestRolesLate(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newListEnv(t, roles(), nil)
		e.startJob(t)
		e.wantSyncs(t, time.Hour, 0)
		wantHealth(t, e.health(t), "Commands not registered")
		for id, p := range (server{discordtest.GuildID: 0, staffRole: 0, modRole: manageMessages}) {
			setRole(e.caches, id, p)
		}
		e.ready(t)
		if got := shown(e.r.GuildCommands(discordtest.GuildID)); e.syncs() != 1 || got["warn"] != manageMessages {
			t.Errorf("%d registrations, hidden %v; want 1, /warn by Manage Messages", e.syncs(), got)
		}
		e.wantSyncs(t, time.Hour, 1)
		wantHealth(t, e.health(t), "ok")
	})
}

// TestRefreshFails: a change that fails leaves the commands registered and health Degraded, and is tried
// again until it lands; undone meanwhile, the old list is sent, as the change may have landed.
func TestRefreshFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newListEnv(t, roles(), server{discordtest.GuildID: 0})
		e.startJob(t)
		e.wantSyncs(t, time.Second, 1)
		e.failNext(errOther, errOther, errOther)
		e.host.on.Store(true)
		e.wantSyncs(t, 2*time.Minute, 4)
		if st := e.m.State(); !st.Registered || !st.Outdated || st.Cause != "Internal Server Error" || st.Retry.IsZero() {
			t.Errorf("state %+v", st)
		}
		wantHealth(t, e.health(t), "Commands not updated. Discord says: Internal Server Error")
		e.wantSyncs(t, failedGap, 5)
		wantHealth(t, e.health(t), "ok")
		e.failNext(errDown)
		e.host.on.Store(false)
		e.wantSyncs(t, 2*checkEvery, 6)
		wantHealth(t, e.health(t), "Commands not updated: no answer from Discord")
		e.host.on.Store(true)
		e.wantSyncs(t, time.Minute, 7)
		wantHealth(t, e.health(t), "ok")
	})
}

// TestDailyBound: failed tries don't count towards the changes of a day; past maxChanges the next one
// waits, which health says, and goes through a day later.
func TestDailyBound(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newListEnv(t, roles(), server{discordtest.GuildID: 0})
		e.startJob(t)
		e.wantSyncs(t, time.Second, 1)
		e.failNext(slices.Repeat([]error{errDown}, maxChanges)...)
		e.host.on.Store(true)
		e.wantSyncs(t, 8*time.Hour, 2+maxChanges)
		wantHealth(t, e.health(t), "ok")
		for i := range maxChanges - 1 {
			e.host.on.Store(i%2 == 1)
			settle()
		}
		e.wantSyncs(t, 0, 1+2*maxChanges)
		if len(e.logs.At(slog.LevelWarn, "last change of the commands for a day")) != 1 {
			t.Errorf("logs = %q", e.logs.All())
		}
		wantHealth(t, e.health(t), "ok")
		e.host.on.Store(true) // the last one left it off
		e.wantSyncs(t, time.Minute, 1+2*maxChanges)
		wantHealth(t, e.health(t), "Commands not updated: daily limit reached")
		e.host.on.Store(false)
		e.wantSyncs(t, time.Minute, 1+2*maxChanges)
		wantHealth(t, e.health(t), "ok")
		e.host.on.Store(true)
		e.wantSyncs(t, 24*time.Hour, 2+2*maxChanges)
		wantHealth(t, e.health(t), "ok")
		if !slices.Contains(e.paths(), "/extra") {
			t.Errorf("registered %v, want /extra too", e.paths())
		}
	})
}
