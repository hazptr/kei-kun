package pickers

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestChannelsFor: by position, threads aside; one the viewer has no View Channel on only for the
// owner, or by a role that shows it.
func TestChannelsFor(t *testing.T) {
	t.Parallel()
	const helper = snowflake.ID(30)
	g := discordtest.GuildID
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g}})
	c.AddRole(discord.Role{ID: g, GuildID: g, Permissions: discord.PermissionViewChannel})
	c.AddRole(discord.Role{ID: helper, GuildID: g})
	add := func(ch interface {
		discord.GuildChannel
		json.Unmarshaler
	}, id, typ int, extra string,
	) {
		if err := ch.UnmarshalJSON(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","name":"c",%s}`, id, typ, g, extra)); err != nil {
			t.Fatal(err)
		}
	}
	var category discord.GuildCategoryChannel
	var text, hidden discord.GuildTextChannel
	var thread discord.GuildThread
	add(&category, 1, 4, `"position":0`)
	add(&hidden, 2, 0, fmt.Sprintf(`"position":2,"permission_overwrites":[{"id":"%d","type":0,"allow":"0","deny":"1024"},{"id":"%d","type":0,"allow":"1024","deny":"0"}]`, g, helper))
	add(&text, 3, 0, `"position":1,"parent_id":"1"`)
	add(&thread, 4, 11, `"parent_id":"3"`)
	for _, ch := range []discord.GuildChannel{category, hidden, text, thread} {
		c.AddChannel(ch)
	}
	for _, tt := range []struct {
		name string
		mem  core.Member
		want []snowflake.ID
	}{
		{"member", core.Member{}, []snowflake.ID{1, 3}},
		{"role", core.Member{RoleIDs: []snowflake.ID{helper}}, []snowflake.ID{1, 3, 2}},
		{"owner", core.Member{Permissions: discord.PermissionAdministrator}, []snowflake.ID{1, 3, 2}},
	} {
		out := ChannelsFor(c, g, webapi.Viewer{UserID: 9, Member: tt.mem})
		got := make([]snowflake.ID, 0, len(out.Channels))
		for _, ch := range out.Channels {
			got = append(got, ch.ID)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
		if p := out.Channels[1].ParentID; p == nil || *p != 1 {
			t.Errorf("%s: parent %v", tt.name, p)
		}
	}
}

// TestSeesThreads: a thread goes by its parent, a private one also by Manage Threads there, one whose
// parent isn't cached by nothing.
func TestSeesThreads(t *testing.T) {
	t.Parallel()
	const reader, keeper, manager = snowflake.ID(30), snowflake.ID(31), snowflake.ID(32)
	g := discordtest.GuildID
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g}})
	c.AddRole(discord.Role{ID: g, GuildID: g})
	c.AddRole(discord.Role{ID: reader, GuildID: g, Permissions: discord.PermissionViewChannel})
	c.AddRole(discord.Role{ID: keeper, GuildID: g, Permissions: discord.PermissionViewChannel | discord.PermissionManageThreads})
	c.AddRole(discord.Role{ID: manager, GuildID: g, Permissions: discord.PermissionManageThreads})
	var text discord.GuildTextChannel
	if err := text.UnmarshalJSON(fmt.Appendf(nil, `{"id":"1","type":0,"guild_id":"%d","name":"c"}`, g)); err != nil {
		t.Fatal(err)
	}
	c.AddChannel(text)
	thread := func(typ discord.ChannelType, parent int) discord.GuildThread {
		var th discord.GuildThread
		if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"2","type":%d,"guild_id":"%d","parent_id":"%d","name":"t"}`, typ, g, parent), &th); err != nil {
			t.Fatal(err)
		}
		return th
	}
	public, private := thread(discord.ChannelTypeGuildPublicThread, 1), thread(discord.ChannelTypeGuildPrivateThread, 1)
	lost := thread(discord.ChannelTypeGuildPublicThread, 5)
	for _, tt := range []struct {
		name                  string
		mem                   core.Member
		public, private, lost bool
	}{
		{"nobody", core.Member{}, false, false, false},
		{"reader", core.Member{RoleIDs: []snowflake.ID{reader}}, true, false, false},
		{"thread manager", core.Member{RoleIDs: []snowflake.ID{keeper}}, true, true, false},
		{"manager without the channel", core.Member{RoleIDs: []snowflake.ID{manager}}, false, false, false},
		{"administrator", core.Member{Permissions: discord.PermissionAdministrator}, true, true, true},
	} {
		sees := Sees(c, g, webapi.Viewer{UserID: 9, Member: tt.mem})
		if a, b, l := sees(public), sees(private), sees(lost); a != tt.public || b != tt.private || l != tt.lost {
			t.Errorf("%s sees %v, %v, %v", tt.name, a, b, l)
		}
	}
}
