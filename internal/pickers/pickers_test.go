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

// TestWrites: a channel takes both View Channel and Send Messages; the owner has all, nobody a thread.
func TestWrites(t *testing.T) {
	t.Parallel()
	const viewer, writer, blind = snowflake.ID(30), snowflake.ID(31), snowflake.ID(32)
	g := discordtest.GuildID
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g}})
	c.AddRole(discord.Role{ID: g, GuildID: g})
	c.AddRole(discord.Role{ID: viewer, GuildID: g, Permissions: discord.PermissionViewChannel})
	c.AddRole(discord.Role{ID: writer, GuildID: g, Permissions: discord.PermissionViewChannel | discord.PermissionSendMessages})
	c.AddRole(discord.Role{ID: blind, GuildID: g, Permissions: discord.PermissionSendMessages})
	var text discord.GuildTextChannel
	var thread discord.GuildThread
	for v, raw := range map[json.Unmarshaler]string{&text: `{"id":"1","type":0,"guild_id":"%d","name":"c"}`, &thread: `{"id":"2","type":11,"guild_id":"%d","parent_id":"1","name":"t"}`} {
		if err := v.UnmarshalJSON(fmt.Appendf(nil, raw, g)); err != nil {
			t.Fatal(err)
		}
	}
	c.AddChannel(text)
	for name, tt := range map[string]struct {
		mem  core.Member
		want bool
	}{
		"nobody":        {core.Member{}, false},
		"viewer":        {core.Member{RoleIDs: []snowflake.ID{viewer}}, false},
		"writer":        {core.Member{RoleIDs: []snowflake.ID{writer}}, true},
		"blind writer":  {core.Member{RoleIDs: []snowflake.ID{blind}}, false},
		"administrator": {core.Member{Permissions: discord.PermissionAdministrator}, true},
	} {
		writes := Writes(c, g, webapi.Viewer{UserID: 9, Member: tt.mem})
		if writes(text) != tt.want || writes(thread) {
			t.Errorf("%s writes %v, in a thread %v", name, writes(text), writes(thread))
		}
	}
}

// TestPlacesFor: the channels a viewer sees, and those whose private threads they do; no threads.
func TestPlacesFor(t *testing.T) {
	t.Parallel()
	const helper, keeper = snowflake.ID(30), snowflake.ID(31)
	g := discordtest.GuildID
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: g}})
	c.AddRole(discord.Role{ID: g, GuildID: g, Permissions: discord.PermissionViewChannel | discord.PermissionReadMessageHistory | discord.PermissionConnect})
	c.AddRole(discord.Role{ID: helper, GuildID: g})
	c.AddRole(discord.Role{ID: keeper, GuildID: g, Permissions: discord.PermissionManageThreads})
	var open, hidden, noHistory discord.GuildTextChannel
	var voice discord.GuildVoiceChannel
	var stage discord.GuildStageVoiceChannel
	var thread discord.GuildThread
	for ch, raw := range map[json.Unmarshaler]string{
		&open:   `{"id":"1","type":0,"guild_id":"%d","name":"c"}`,
		&hidden: `{"id":"2","type":0,"guild_id":"%[1]d","name":"c","permission_overwrites":[{"id":"%[1]d","type":0,"allow":"0","deny":"1024"},{"id":"30","type":0,"allow":"1024","deny":"0"}]}`,
		// Seen by everyone, read by helper: no history, and no Connect.
		&noHistory: `{"id":"4","type":0,"guild_id":"%[1]d","name":"c","permission_overwrites":[{"id":"%[1]d","type":0,"allow":"0","deny":"65536"},{"id":"30","type":0,"allow":"65536","deny":"0"}]}`,
		&voice:     `{"id":"5","type":2,"guild_id":"%[1]d","name":"c","permission_overwrites":[{"id":"%[1]d","type":0,"allow":"0","deny":"1048576"},{"id":"30","type":0,"allow":"1048576","deny":"0"}]}`,
		&stage:     `{"id":"6","type":13,"guild_id":"%[1]d","name":"c","permission_overwrites":[{"id":"%[1]d","type":0,"allow":"0","deny":"1048576"},{"id":"30","type":0,"allow":"1048576","deny":"0"}]}`,
		&thread:    `{"id":"3","type":11,"guild_id":"%d","parent_id":"1","name":"t"}`,
	} {
		if err := ch.UnmarshalJSON(fmt.Appendf(nil, raw, g)); err != nil {
			t.Fatal(err)
		}
	}
	for _, ch := range []discord.GuildChannel{open, hidden, noHistory, voice, stage, thread} {
		c.AddChannel(ch)
	}
	for _, tt := range []struct {
		name string
		mem  core.Member
		want Places
	}{
		{"member", core.Member{}, Places{Visible: []snowflake.ID{1}}},
		{"role", core.Member{RoleIDs: []snowflake.ID{helper}}, Places{Visible: []snowflake.ID{1, 2, 4, 5, 6}}},
		{"thread manager", core.Member{RoleIDs: []snowflake.ID{keeper}}, Places{Visible: []snowflake.ID{1}, Managed: []snowflake.ID{1}}},
		{"administrator", core.Member{Permissions: discord.PermissionAdministrator}, Places{All: true}},
	} {
		got := PlacesFor(c, g, webapi.Viewer{UserID: 9, Member: tt.mem})
		slices.Sort(got.Visible)
		if got.All != tt.want.All || !slices.Equal(got.Visible, tt.want.Visible) || !slices.Equal(got.Managed, tt.want.Managed) {
			t.Errorf("%s: %+v, want %+v", tt.name, got, tt.want)
		}
		reads, sees := Reads(c, g, webapi.Viewer{UserID: 9, Member: tt.mem}), Sees(c, g, webapi.Viewer{UserID: 9, Member: tt.mem})
		for _, ch := range []discord.GuildChannel{open, hidden, noHistory, voice, stage} {
			if want := got.All || slices.Contains(tt.want.Visible, ch.ID()); reads(ch) != want {
				t.Errorf("%s: reads %d %v", tt.name, ch.ID(), !want)
			}
			if !sees(ch) && ch.ID() != hidden.ID() {
				t.Errorf("%s: doesn't see %d", tt.name, ch.ID())
			}
		}
		if !reads(thread) {
			t.Errorf("%s: doesn't read the open channel's thread", tt.name)
		}
	}
}

// TestRolesFor: highest first, ties by ID, @everyone left out; an empty list without roles.
func TestRolesFor(t *testing.T) {
	t.Parallel()
	g := discordtest.GuildID
	c := discordtest.Caches()
	if out := RolesFor(c, g); out.Roles == nil || len(out.Roles) != 0 {
		t.Errorf("no roles: %+v", out)
	}
	for _, r := range []discord.Role{
		{ID: g, Name: "@everyone"},
		{ID: 32, Name: "b", Position: 1},
		{ID: 31, Name: "a", Position: 1},
		{ID: 33, Name: "top", Position: 2, Color: 0xff0000},
	} {
		r.GuildID = g
		c.AddRole(r)
	}
	want := []Role{{ID: 33, Name: "top", Position: 2, Color: 0xff0000}, {ID: 31, Name: "a", Position: 1}, {ID: 32, Name: "b", Position: 1}}
	if got := RolesFor(c, g).Roles; !slices.Equal(got, want) {
		t.Errorf("roles %+v, want %+v", got, want)
	}
}
