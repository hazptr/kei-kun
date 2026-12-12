package permissions_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/permissions"
)

// need is a fixed required set.
type need discord.Permissions

func (n need) Permissions() discord.Permissions { return discord.Permissions(n) }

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
		{name: "server not cached", noGuild: true, state: core.StateDegraded, detail: "Server not cached"},
		{name: "member not cached", noMember: true, state: core.StateDegraded, detail: "Bot member not cached"},
		{name: "role not cached", roles: []snowflake.ID{uncached}, state: core.StateDegraded, detail: "Bot member not cached"},
		{name: "before READY", unready: true, state: core.StateDegraded, detail: "Bot member not cached"},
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
			var want []core.Field
			switch {
			case !tt.checked:
				want = []core.Field{{Name: "Invite", Value: invite}}
			case len(tt.missing) > 0:
				want = []core.Field{{Name: "Missing", Value: strings.Join(tt.missing, ", ")}, {Name: "Invite", Value: invite}}
			}
			if h.State != tt.state || h.Detail != tt.detail || !slices.Equal(h.Fields, want) {
				t.Errorf("Health = %+v, want %v %q %+v", h, tt.state, tt.detail, want)
			}
		})
	}
}

// TestCheckFollowsCache: the report is computed per call, so a role granted later shows at once.
func TestCheckFollowsCache(t *testing.T) {
	t.Parallel()
	c := guildCaches(t)
	c.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID})
	chk := permissions.NewCheck(testApp, discordtest.GuildID, need(discord.PermissionKickMembers), c, self(discordtest.SelfID))
	if h := chk.Health(t.Context()); h.State != core.StateDegraded {
		t.Fatalf("before: %+v", h)
	}
	c.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID, RoleIDs: []snowflake.ID{roleA}})
	if h := chk.Health(t.Context()); h.State != core.StateOK || len(h.Fields) != 0 {
		t.Errorf("after: %+v", h)
	}
}

// TestCheckTimedOut: a timed-out bot keeps only View Channels and Read Message History, so the
// rest of the required set is reported missing until the timeout ends.
func TestCheckTimedOut(t *testing.T) {
	t.Parallel()
	c := guildCaches(t)
	until := time.Now().Add(time.Hour)
	c.AddMember(discord.Member{
		User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID,
		RoleIDs: []snowflake.ID{roleA, roleB}, CommunicationDisabledUntil: &until,
	})
	required := discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionBanMembers
	r := permissions.NewCheck(testApp, discordtest.GuildID, need(required), c, self(discordtest.SelfID)).Report()
	if !r.Checked || !slices.Equal(r.Missing, []string{"Send Messages", "Ban Members"}) {
		t.Errorf("Report = %+v", r)
	}
}
