package permissions_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/permissions"
)

func TestInviteURL(t *testing.T) {
	t.Parallel()
	got := permissions.InviteURL(123456789012345678, 349436576037732353, 1099511753862)
	want := "https://discord.com/oauth2/authorize?client_id=123456789012345678&scope=bot+applications.commands" +
		"&permissions=1099511753862&guild_id=349436576037732353&disable_guild_select=true"
	if got != want {
		t.Errorf("InviteURL =\n%s\nwant\n%s", got, want)
	}
	if got := permissions.InviteURL(1, 2, 0); !strings.Contains(got, "&permissions=0&") {
		t.Errorf("no permissions: %s", got)
	}
}

func TestSetupInviteURL(t *testing.T) {
	t.Parallel()
	got := permissions.SetupInviteURL(123456789012345678, 1099511753862)
	want := "https://discord.com/oauth2/authorize?client_id=123456789012345678&scope=bot+applications.commands" +
		"&permissions=1099511753862"
	if got != want {
		t.Errorf("SetupInviteURL =\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(got, "guild_id") || strings.Contains(got, "disable_guild_select") {
		t.Errorf("SetupInviteURL names a server: %s", got)
	}
}

func TestAppIDFromToken(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		token string
		want  snowflake.ID
	}{
		{"unpadded", "MTIzNDU2Nzg5MDEyMzQ1Njc4.GabcDe.fake-secret-part", 123456789012345678},
		{"padded", "MTIxNTAwMDAwMDAwMDAwMDAwMg==.GabcDe.fake", 1215000000000000002},
		{"surrounding space", " MTIzNDU2Nzg5MDEyMzQ1Njc4.x.y\n", 123456789012345678},
		{"no dot", "MTIzNDU2Nzg5MDEyMzQ1Njc4", 0},
		{"empty", "", 0},
		{"not base64", "!!!.x.y", 0},
		{"not a number", "aGVsbG8.x.y", 0}, // "hello"
		{"zero", "MA.x.y", 0},              // "0"
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := permissions.AppIDFromToken(tt.token)
			if tt.want == 0 {
				if !errors.Is(err, permissions.ErrToken) || got != 0 {
					t.Errorf("AppIDFromToken = %v, %v; want ErrToken", got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("AppIDFromToken = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

// IDs of the permission tests' guild.
const (
	ownerID  snowflake.ID = 1215000000000000010
	roleA    snowflake.ID = 1215000000000000011
	roleB    snowflake.ID = 1215000000000000012
	adminR   snowflake.ID = 1215000000000000013
	uncached snowflake.ID = 1215000000000000014
	managed  snowflake.ID = 1215000000000000015
)

// guildCaches is the test guild: @everyone with View Channels, role A with Send Messages and
// Kick Members, role B with Kick Members and Ban Members, and an Administrator role.
func guildCaches(t *testing.T) cache.Caches {
	t.Helper()
	c := discordtest.Caches()
	g := discordtest.GuildID
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g, OwnerID: ownerID}})
	c.AddRole(discord.Role{ID: g, GuildID: g, Permissions: discord.PermissionViewChannel})
	c.AddRole(discord.Role{ID: roleA, GuildID: g, Permissions: discord.PermissionSendMessages | discord.PermissionKickMembers})
	c.AddRole(discord.Role{ID: roleB, GuildID: g, Permissions: discord.PermissionKickMembers | discord.PermissionBanMembers})
	c.AddRole(discord.Role{ID: adminR, GuildID: g, Permissions: discord.PermissionAdministrator})
	return c
}

// botRole is the bot's managed role with the permissions p.
func botRole(p discord.Permissions) discord.Role {
	id := discordtest.SelfID
	return discord.Role{
		ID: managed, GuildID: discordtest.GuildID, Name: "Helper", Managed: true, Permissions: p, Tags: &discord.RoleTag{BotID: &id},
	}
}
