package core_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

func TestPermissionNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		p    discord.Permissions
		want []string
	}{
		{"none", 0, nil},
		{"display order", discord.PermissionBanMembers | discord.PermissionKickMembers, []string{"Kick Members", "Ban Members"}},
		{"Discord's names", discord.PermissionViewChannel | discord.PermissionViewAuditLog, []string{"View Channels", "View Audit Log"}},
		{
			"outside the table, after it",
			discord.PermissionManageWebhooks | discord.PermissionCreateInstantInvite | discord.PermissionSendMessages,
			[]string{"Send Messages", "Create Instant Invite", "Manage Webhooks"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := core.PermissionNames(tt.p); !slices.Equal(got, tt.want) {
				t.Errorf("PermissionNames = %q, want %q", got, tt.want)
			}
		})
	}
	if got := core.PermissionName(discord.PermissionModerateMembers); got != "Moderate Members" {
		t.Errorf("PermissionName = %q", got)
	}
	if got := core.PermissionName(discord.PermissionManageWebhooks); got != "Manage Webhooks" {
		t.Errorf("PermissionName outside the table = %q", got)
	}
}

// IDs of the permission tests' guild.
const (
	permOwner    snowflake.ID = 1215000000000000010
	permRoleA    snowflake.ID = 1215000000000000011 // position 2
	permRoleB    snowflake.ID = 1215000000000000012 // position 3
	permAdmin    snowflake.ID = 1215000000000000013 // position 9
	permUncached snowflake.ID = 1215000000000000014
	permTieOld   snowflake.ID = 1215000000000000005 // position 3, an older ID than B: above it
	permTieNew   snowflake.ID = 1215000000000000020 // position 3, a newer ID than B: below it
	permTarget   snowflake.ID = 1215000000000000030
)

// permCaches is the test guild: @everyone with View Channels, role A with Send Messages and
// Kick Members, role B with Kick Members and Ban Members, an Administrator role, two roles tied
// with B's position.
func permCaches(t *testing.T) cache.Caches {
	t.Helper()
	c := discordtest.Caches()
	g := discordtest.GuildID
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, OwnerID: permOwner}})
	c.AddRole(discord.Role{ID: g, GuildID: g, Permissions: discord.PermissionViewChannel})
	c.AddRole(discord.Role{ID: permRoleA, GuildID: g, Position: 2, Permissions: discord.PermissionSendMessages | discord.PermissionKickMembers})
	c.AddRole(discord.Role{ID: permRoleB, GuildID: g, Position: 3, Permissions: discord.PermissionKickMembers | discord.PermissionBanMembers})
	c.AddRole(discord.Role{ID: permAdmin, GuildID: g, Position: 9, Permissions: discord.PermissionAdministrator})
	c.AddRole(discord.Role{ID: permTieOld, GuildID: g, Position: 3})
	c.AddRole(discord.Role{ID: permTieNew, GuildID: g, Position: 3})
	return c
}

func addMember(c cache.Caches, user snowflake.ID, roles ...snowflake.ID) {
	c.AddMember(discord.Member{User: discord.User{ID: user}, GuildID: discordtest.GuildID, RoleIDs: roles})
}

func TestEffectivePermissions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		user    snowflake.ID
		roles   []snowflake.ID
		cached  bool
		want    discord.Permissions
		wantErr bool
	}{
		{"@everyone only", discordtest.SelfID, nil, true, discord.PermissionViewChannel, false},
		{
			"roles overlap", discordtest.SelfID,
			[]snowflake.ID{permRoleA, permRoleB},
			true,
			discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionKickMembers | discord.PermissionBanMembers,
			false,
		},
		{"Administrator", discordtest.SelfID, []snowflake.ID{permRoleA, permAdmin}, true, discord.PermissionsAll, false},
		{"owner", permOwner, nil, true, discord.PermissionsAll, false},
		{"role not cached", discordtest.SelfID, []snowflake.ID{permRoleA, permUncached}, true, 0, true},
		{"member not cached", discordtest.SelfID, nil, false, 0, true},
		{"@everyone not cached", discordtest.SelfID, nil, true, 0, true},
		{
			"timed out", discordtest.SelfID,
			[]snowflake.ID{permRoleA, permRoleB},
			true,
			discord.PermissionViewChannel, false, // Read Message History too, had it been granted
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := permCaches(t)
			if tt.cached {
				addMember(c, tt.user, tt.roles...)
			}
			switch tt.name {
			case "@everyone not cached":
				c.RemoveRole(discordtest.GuildID, discordtest.GuildID)
			case "timed out":
				until := time.Now().Add(time.Hour)
				c.AddMember(discord.Member{
					User: discord.User{ID: tt.user}, GuildID: discordtest.GuildID, RoleIDs: tt.roles,
					CommunicationDisabledUntil: &until,
				})
			}
			got, err := core.EffectivePermissions(c, discordtest.GuildID, tt.user)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("EffectivePermissions = %v, %v; want %v, error %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestRoleRank(t *testing.T) {
	t.Parallel()
	none := core.RoleRank{}
	low := core.RoleRank{Set: true, Position: 1, ID: 50}
	high := core.RoleRank{Set: true, Position: 2, ID: 60}
	tieOld := core.RoleRank{Set: true, Position: 2, ID: 10}
	tests := []struct {
		name string
		r, o core.RoleRank
		want bool
	}{
		{"no roles below a role", none, low, true},
		{"no roles not below no roles", none, none, false},
		{"a role not below no roles", low, none, false},
		{"lower position", low, high, true},
		{"higher position", high, low, false},
		{"same position, newer ID below", high, tieOld, true},
		{"same position, older ID above", tieOld, high, false},
		{"itself", high, high, false},
	}
	for _, tt := range tests {
		if got := tt.r.Below(tt.o); got != tt.want {
			t.Errorf("%s: Below = %v, want %v", tt.name, got, tt.want)
		}
	}
	c := permCaches(t)
	top, err := core.HighestRole(c, discordtest.GuildID, []snowflake.ID{permRoleA, permTieNew, permRoleB})
	if err != nil || top != (core.RoleRank{Set: true, Position: 3, ID: permRoleB}) {
		t.Errorf("HighestRole = %+v, %v; want role B", top, err)
	}
	if top, err := core.HighestRole(c, discordtest.GuildID, nil); err != nil || top.Set {
		t.Errorf("HighestRole(none) = %+v, %v", top, err)
	}
	if _, err := core.HighestRole(c, discordtest.GuildID, []snowflake.ID{permUncached}); err == nil {
		t.Error("HighestRole of an uncached role: no error")
	}
}

func TestBotCanAct(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		bot     []snowflake.ID // nil: the bot's member isn't cached
		perm    discord.Permissions
		target  snowflake.ID
		roles   []snowflake.ID
		want    core.ActRefusal
		wantErr bool
	}{
		{"allowed", []snowflake.ID{permRoleB}, discord.PermissionBanMembers, permTarget, []snowflake.ID{permRoleA}, core.ActAllowed, false},
		{"target without roles", []snowflake.ID{permRoleA}, discord.PermissionKickMembers, permTarget, nil, core.ActAllowed, false},
		{"lacks permission", []snowflake.ID{permRoleA}, discord.PermissionBanMembers, permTarget, nil, core.ActLacksPermission, false},
		{"Administrator grants it", []snowflake.ID{permAdmin}, discord.PermissionModerateMembers, permTarget, []snowflake.ID{permRoleB}, core.ActAllowed, false},
		{"owner", []snowflake.ID{permAdmin}, discord.PermissionBanMembers, permOwner, nil, core.ActTargetOwner, false},
		{"same role", []snowflake.ID{permRoleB}, discord.PermissionBanMembers, permTarget, []snowflake.ID{permRoleB}, core.ActTargetAbove, false},
		{"tie, older ID above", []snowflake.ID{permRoleB}, discord.PermissionBanMembers, permTarget, []snowflake.ID{permTieOld}, core.ActTargetAbove, false},
		{"tie, newer ID below", []snowflake.ID{permRoleB}, discord.PermissionBanMembers, permTarget, []snowflake.ID{permTieNew}, core.ActAllowed, false},
		{"higher role", []snowflake.ID{permRoleB}, discord.PermissionBanMembers, permTarget, []snowflake.ID{permAdmin}, core.ActTargetAbove, false},
		{"bot not cached", nil, discord.PermissionBanMembers, permTarget, nil, core.ActAllowed, true},
		{"not a member: no hierarchy", []snowflake.ID{permRoleA}, discord.PermissionKickMembers, permTarget, nil, core.ActAllowed, false},
		{"hierarchy alone", []snowflake.ID{permRoleA}, 0, permTarget, []snowflake.ID{permRoleB}, core.ActTargetAbove, false},
		{"target role not cached", []snowflake.ID{permRoleB}, discord.PermissionBanMembers, permTarget, []snowflake.ID{permUncached}, core.ActAllowed, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := permCaches(t)
			if tt.bot != nil {
				addMember(c, discordtest.SelfID, tt.bot...)
			}
			target := core.ActTarget{ID: tt.target, Member: !strings.HasPrefix(tt.name, "not a member"), Roles: tt.roles}
			got, err := core.BotCanAct(c, discordtest.GuildID, discordtest.SelfID, tt.perm, target)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("BotCanAct = %v, %v; want %v, error %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}
