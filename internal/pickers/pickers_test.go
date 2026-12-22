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
