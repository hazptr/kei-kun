package permissions_test

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/permissions"
)

// need is a fixed required set, every module running.
type need discord.Permissions

func (n need) Permissions() discord.Permissions       { return discord.Permissions(n) }
func (n need) ActivePermissions() discord.Permissions { return discord.Permissions(n) }

// partNeed is a required set whose modules that aren't Off need only active.
type partNeed struct{ all, active discord.Permissions }

func (n partNeed) Permissions() discord.Permissions       { return n.all }
func (n partNeed) ActivePermissions() discord.Permissions { return n.active }

// self is the bot's user ID; 0 before READY.
type self snowflake.ID

func (s self) ID() snowflake.ID { return snowflake.ID(s) }

const testApp snowflake.ID = 1215000000000000003

func TestCheck(t *testing.T) {
	t.Parallel()
	required := discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionKickMembers |
		discord.PermissionBanMembers | discord.PermissionModerateMembers
	invite := permissions.InviteURL(testApp, discordtest.GuildID, required)
	tests := []struct {
		name     string
		noGuild  bool
		noMember bool
		unready  bool
		roles    []snowflake.ID
		state    core.State
		detail   string
		checked  bool
		missing  []string
	}{
		{
			name: "@everyone only", roles: nil, state: core.StateDegraded, checked: true,
			missing: []string{"Send Messages", "Kick Members", "Ban Members", "Moderate Members"},
		},
		{
			name: "roles overlap", roles: []snowflake.ID{roleA, roleB}, state: core.StateDegraded, checked: true,
			missing: []string{"Moderate Members"},
		},
		{name: "Administrator", roles: []snowflake.ID{roleA, adminR}, state: core.StateOK, checked: true},
		{name: "not in the server", noGuild: true, state: core.StateDegraded, detail: "Not in the server"},
		{name: "member not cached", noMember: true, state: core.StateDegraded, detail: "Waiting for Discord to send the server"},
		{name: "role not cached", roles: []snowflake.ID{uncached}, state: core.StateDegraded, detail: "Waiting for Discord to send the server"},
		{name: "before READY", unready: true, state: core.StateDegraded, detail: "Waiting for Discord to send the server"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := guildCaches(t)
			if tt.noGuild {
				c.RemoveGuild(discordtest.GuildID)
			}
			if !tt.noMember {
				c.AddMember(discord.Member{
					User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID, RoleIDs: tt.roles,
				})
			}
			id := discordtest.SelfID
			if tt.unready {
				id = 0
			}
			chk := permissions.NewCheck(testApp, discordtest.GuildID, need(required), c, self(id))
			if chk.Name() != "permissions" {
				t.Errorf("Name = %q", chk.Name())
			}

			r := chk.Report()
			if r.Checked != tt.checked || !slices.Equal(r.Missing, tt.missing) || r.InviteURL != invite {
				t.Errorf("Report = %+v, want checked %v, missing %q, invite %s", r, tt.checked, tt.missing, invite)
			}
			h := chk.Health(t.Context())
			detail := tt.detail
			if len(tt.missing) > 0 {
				detail = "Missing: " + strings.Join(tt.missing, ", ")
			}
			if h.Worst() != tt.state || healthtest.Problems(&h) != detail {
				t.Errorf("Health = %s, want %v %q", healthtest.Text(&h), tt.state, detail)
			}
			f := firstFix(&h)
			if tt.noGuild && (f == nil || *f != core.Fix{Invite: invite, Join: true}) || !tt.noGuild && f != nil {
				t.Errorf("fix %+v, want the invite link only while out of the server", f)
			}
		})
	}
}

func firstFix(h *core.Health) *core.Fix {
	if len(h.Problems) == 0 {
		return nil
	}
	return h.Problems[0].Fix
}

// TestHealth: the bot in the server with every permission, without some, not in it, and unknown.
func TestHealth(t *testing.T) {
	t.Parallel()
	required := need(discord.PermissionKickMembers | discord.PermissionModerateMembers)
	c := guildCaches(t)
	health := func(id snowflake.ID, roles ...snowflake.ID) core.Health {
		c.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID, RoleIDs: roles})
		return permissions.NewCheck(testApp, discordtest.GuildID, required, c, self(id)).Health(t.Context())
	}
	every := health(discordtest.SelfID, adminR)
	missing := health(discordtest.SelfID, roleA, roleB)
	c.AddRole(botRole(discord.PermissionKickMembers))
	inRole := health(discordtest.SelfID, roleA, managed)
	notCached := health(discordtest.SelfID, uncached)
	c.RemoveGuild(discordtest.GuildID)
	healthtest.Golden(t, []healthtest.Case{
		{Name: "every permission", Health: every},
		{Name: "a permission missing, no managed role", Health: missing},
		{Name: "a permission missing", Health: inRole},
		{Name: "role not cached", Health: notCached},
		{Name: "not in the server", Health: health(discordtest.SelfID)},
		{Name: "before READY", Health: health(0)},
	})
}

// TestCheckFollowsCache: the report is computed per call, so a role granted later shows at once.
func TestCheckFollowsCache(t *testing.T) {
	t.Parallel()
	c := guildCaches(t)
	c.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID})
	chk := permissions.NewCheck(testApp, discordtest.GuildID, need(discord.PermissionKickMembers), c, self(discordtest.SelfID))
	if h := chk.Health(t.Context()); h.Worst() != core.StateDegraded {
		t.Fatalf("before: %+v", h)
	}
	c.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID, RoleIDs: []snowflake.ID{roleA}})
	if h := chk.Health(t.Context()); len(h.Problems) != 0 {
		t.Errorf("after: %+v", h)
	}
}

// TestCheckFollowsRole: a permission turned on in the bot's role reaches the row with Discord's
// GUILD_ROLE_UPDATE.
func TestCheckFollowsRole(t *testing.T) {
	t.Parallel()
	c := guildCaches(t)
	c.AddRole(botRole(0))
	c.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID, RoleIDs: []snowflake.ID{managed}})
	chk := permissions.NewCheck(testApp, discordtest.GuildID, need(discord.PermissionSendPolls), c, self(discordtest.SelfID))
	h := chk.Health(t.Context())
	if got, want := healthtest.Problems(&h), "Missing: Create Polls. Turn on in Server Settings → Roles → Helper"; got != want {
		t.Fatalf("before: %q, want %q", got, want)
	}
	client := &bot.Client{Logger: slog.New(slog.DiscardHandler), Caches: c}
	client.EventManager = bot.NewEventManager(client)
	gwext.Handlers()[gateway.EventTypeGuildRoleUpdate].HandleGatewayEvent(client, 1, 0,
		gateway.EventGuildRoleUpdate{GuildID: discordtest.GuildID, Role: botRole(discord.PermissionSendPolls)})
	if h := chk.Health(t.Context()); len(h.Problems) != 0 {
		t.Errorf("after: %s", healthtest.Text(&h))
	}
}

// TestCheckActiveOnly (ADR 0020 §1): the check compares the bot's permissions with what the
// modules that aren't Off need, and its invite link still grants every module's.
func TestCheckActiveOnly(t *testing.T) {
	t.Parallel()
	c := guildCaches(t)
	c.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID, RoleIDs: []snowflake.ID{roleA}})
	all := discord.PermissionKickMembers | discord.PermissionModerateMembers
	r := permissions.NewCheck(testApp, discordtest.GuildID, partNeed{all: all, active: discord.PermissionKickMembers}, c,
		self(discordtest.SelfID)).Report()
	if !r.Checked || len(r.Missing) != 0 || r.InviteURL != permissions.InviteURL(testApp, discordtest.GuildID, all) {
		t.Errorf("Report = %+v, want nothing missing and the full invite", r)
	}
}

// TestCheckTimedOut: a timed-out bot keeps only View Channels and Read Message History, so the
// rest of the required set is reported missing until the timeout ends; its role has them, so it
// isn't named.
func TestCheckTimedOut(t *testing.T) {
	t.Parallel()
	c := guildCaches(t)
	until := time.Now().Add(time.Hour)
	c.AddMember(discord.Member{
		User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID,
		RoleIDs: []snowflake.ID{managed}, CommunicationDisabledUntil: &until,
	})
	required := discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionBanMembers
	c.AddRole(botRole(required))
	chk := permissions.NewCheck(testApp, discordtest.GuildID, need(required), c, self(discordtest.SelfID))
	r := chk.Report()
	if !r.Checked || !slices.Equal(r.Missing, []string{"Send Messages", "Ban Members"}) {
		t.Errorf("Report = %+v", r)
	}
	if h := chk.Health(t.Context()); healthtest.Problems(&h) != "Missing: Send Messages, Ban Members" {
		t.Errorf("Health = %s", healthtest.Text(&h))
	}
}

// step is one gateway event for gwext's handlers.
type step struct {
	t gateway.EventType
	e gateway.EventData
}

// TestCheckInServer: the bot's membership from the caches: unknown before READY; in while the
// server is cached, listed in READY and not yet sent, or unavailable; out otherwise. The cases
// after a READY or GUILD_DELETE run through gwext's handlers, which keep the cache true to them.
func TestCheckInServer(t *testing.T) {
	t.Parallel()
	g := discordtest.GuildID
	other := snowflake.ID(1215000000000000999)
	readyWith := func(ids ...snowflake.ID) step {
		e := gateway.EventReady{User: discord.OAuth2User{User: discord.User{ID: discordtest.SelfID}}}
		for _, id := range ids {
			e.Guilds = append(e.Guilds, discord.UnavailableGuild{ID: id, Unavailable: true})
		}
		return step{gateway.EventTypeReady, e}
	}
	guildDelete := func(unavailable bool) step {
		return step{gateway.EventTypeGuildDelete, gateway.EventGuildDelete{
			UnavailableGuild: discord.UnavailableGuild{ID: g, Unavailable: unavailable},
		}}
	}
	tests := []struct {
		name   string
		setup  func(c cache.Caches)
		events []step // through gwext's handlers, after setup
		unread bool   // the bot's own user unknown (no READY)
		want   permissions.Membership
	}{
		{name: "cached", setup: func(cache.Caches) {}, want: permissions.MembershipIn},
		{name: "not cached", setup: func(c cache.Caches) { c.RemoveGuild(g) }, want: permissions.MembershipOut},
		{name: "before READY", setup: func(c cache.Caches) { c.RemoveGuild(g) }, unread: true, want: permissions.MembershipUnknown},
		{
			name: "listed in READY, not sent yet", setup: func(c cache.Caches) { c.RemoveGuild(g) },
			events: []step{readyWith(g)}, want: permissions.MembershipIn,
		},
		{
			name: "unavailable", setup: func(cache.Caches) {},
			events: []step{guildDelete(true)}, want: permissions.MembershipIn,
		},
		{
			name: "READY after a new IDENTIFY no longer lists it", setup: func(cache.Caches) {},
			events: []step{readyWith(other)}, want: permissions.MembershipOut,
		},
		{
			name: "READY lists it, then it never comes and a new READY drops it", setup: func(c cache.Caches) { c.RemoveGuild(g) },
			events: []step{readyWith(g), readyWith(other)}, want: permissions.MembershipOut,
		},
		{
			name: "removed during an outage", setup: func(cache.Caches) {},
			events: []step{guildDelete(true), guildDelete(false)}, want: permissions.MembershipOut,
		},
		{
			name: "unavailable, then READY no longer lists it", setup: func(cache.Caches) {},
			events: []step{guildDelete(true), readyWith(other)}, want: permissions.MembershipOut,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := guildCaches(t)
			tt.setup(c)
			client := &bot.Client{Logger: slog.New(slog.DiscardHandler), Caches: c}
			client.EventManager = bot.NewEventManager(client)
			hs := gwext.Handlers()
			for _, e := range tt.events {
				hs[e.t].HandleGatewayEvent(client, 1, 0, e.e)
			}
			id := discordtest.SelfID
			if tt.unread {
				id = 0
			}
			r := permissions.NewCheck(testApp, g, need(discord.PermissionKickMembers), c, self(id)).Report()
			if r.Server != tt.want || r.InviteURL == "" {
				t.Errorf("Report = %+v, want Server %v", r, tt.want)
			}
			if tt.want == permissions.MembershipOut && r.Checked {
				t.Errorf("checked while out: %+v", r)
			}
		})
	}
}
