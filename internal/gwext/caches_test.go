package gwext_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

const other snowflake.ID = 1215000000000000104 // another server

func channel(t *testing.T, guild, id snowflake.ID, typ discord.ChannelType) discord.GuildChannel {
	t.Helper()
	var c discord.UnmarshalChannel
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","name":"c"}`, id, typ, guild), &c); err != nil {
		t.Fatal(err)
	}
	ch, ok := c.Channel.(discord.GuildChannel)
	if !ok {
		t.Fatalf("no server channel: %T", c.Channel)
	}
	return ch
}

// serverIDs are the roles and the channels cached for the test server.
func serverIDs(c cache.Caches) (roles, channels []snowflake.ID) {
	for r := range c.Roles(discordtest.GuildID) {
		roles = append(roles, r.ID)
	}
	for ch := range c.ChannelsForGuild(discordtest.GuildID) {
		channels = append(channels, ch.ID())
	}
	slices.Sort(roles)
	slices.Sort(channels)
	return roles, channels
}

// TestRefillWhole: while a GUILD_CREATE after a new session is handled, a reader finds the server's
// old roles and channels or the new ones, never some of them. What was deleted while the bot was
// away is gone; another server keeps its own.
func TestRefillWhole(t *testing.T) {
	t.Parallel()
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}})
	add := func(guild, id snowflake.ID) {
		c.AddRole(discord.Role{ID: id, GuildID: guild})
		c.AddChannel(channel(t, guild, id+100, discord.ChannelTypeGuildText))
	}
	for id := range snowflake.ID(4) {
		add(discordtest.GuildID, id+1)
	}
	c.AddChannel(channel(t, discordtest.GuildID, 150, discord.ChannelTypeGuildPublicThread))
	add(other, 9)

	e := discordtest.Snapshot(c)
	// 1, its channel and the thread were deleted while the bot was away; 5 is new.
	e.Roles = append(slices.DeleteFunc(e.Roles, func(r discord.Role) bool { return r.ID == 1 }), discord.Role{ID: 5})
	e.Channels = append(slices.DeleteFunc(e.Channels, func(ch discord.GuildChannel) bool { return ch.ID() == 101 }),
		channel(t, 0, 105, discord.ChannelTypeGuildText)) // without a server, as Discord sends it
	e.Threads = nil

	oldRoles, oldChannels := []snowflake.ID{1, 2, 3, 4}, []snowflake.ID{101, 102, 103, 104, 150}
	newRoles, newChannels := []snowflake.ID{2, 3, 4, 5}, []snowflake.ID{102, 103, 104, 105}
	probes := 0
	discordtest.Refill(c, e, func() {
		probes++
		roles, channels := serverIDs(c)
		if !slices.Equal(roles, oldRoles) && !slices.Equal(roles, newRoles) {
			t.Errorf("step %d: roles %v", probes, roles)
		}
		if !slices.Equal(channels, oldChannels) && !slices.Equal(channels, newChannels) {
			t.Errorf("step %d: channels %v", probes, channels)
		}
	})
	if probes < 10 {
		t.Errorf("%d steps", probes)
	}
	if roles, channels := serverIDs(c); !slices.Equal(roles, newRoles) || !slices.Equal(channels, newChannels) {
		t.Errorf("after: roles %v, channels %v", roles, channels)
	}
	if r, ok := c.Role(discordtest.GuildID, 5); !ok || r.GuildID != discordtest.GuildID {
		t.Errorf("new role %+v, %v", r, ok)
	}
	if _, ok := c.Role(other, 9); !ok {
		t.Error("the other server's role is gone")
	}
	if _, ok := c.Channel(109); !ok {
		t.Error("the other server's channel is gone")
	}

	// A removal still clears: only the handler's own clearing is skipped.
	c.RemoveRolesByGuildID(discordtest.GuildID)
	c.RemoveChannelsByGuildID(discordtest.GuildID)
	if roles, channels := serverIDs(c); len(roles)+len(channels) != 0 {
		t.Errorf("after a removal: roles %v, channels %v", roles, channels)
	}
	if c.RolesAllLen() != 1 || c.ChannelsLen() != 1 {
		t.Errorf("%d roles, %d channels left, want the other server's", c.RolesAllLen(), c.ChannelsLen())
	}
}

// TestRefillReaders: the same from another goroutine, over many refills.
func TestRefillReaders(t *testing.T) {
	t.Parallel()
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}})
	for id := range snowflake.ID(100) {
		c.AddRole(discord.Role{ID: id + 1, GuildID: discordtest.GuildID})
		c.AddChannel(channel(t, discordtest.GuildID, id+1001, discord.ChannelTypeGuildText))
	}
	e := discordtest.Snapshot(c)
	stop := make(chan struct{})
	var reader sync.WaitGroup
	reader.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if roles, channels := serverIDs(c); len(roles) != 100 || len(channels) != 100 {
				t.Errorf("%d roles, %d channels", len(roles), len(channels))
				return
			}
		}
	})
	for range 200 {
		discordtest.Refill(c, e, func() {})
	}
	close(stop)
	reader.Wait()
}
