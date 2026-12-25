package gwext_test

import (
	"log/slog"
	"slices"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwext"
)

const (
	kept    snowflake.ID = 1215000000000000101
	removed snowflake.ID = 1215000000000000102
	flagged snowflake.ID = 1215000000000000103
)

// client is a bot client with an empty cache and gwext's handlers, recording the GuildLeave
// events it dispatches.
func client(t *testing.T) (*bot.Client, *[]snowflake.ID) {
	t.Helper()
	var left []snowflake.ID
	c := &bot.Client{Logger: slog.New(slog.DiscardHandler), Caches: discordtest.Caches()}
	c.EventManager = bot.NewEventManager(c,
		bot.WithGatewayHandlers(gwext.Handlers()),
		bot.WithListenerFunc(func(e *events.GuildLeave) { left = append(left, e.GuildID) }),
	)
	return c, &left
}

// TestReadyReconciles: READY drops the cached guilds it doesn't list, as their GUILD_DELETE
// would (GuildLeave included), and clears the marks of unlisted ones; listed guilds stay.
func TestReadyReconciles(t *testing.T) {
	t.Parallel()
	c, left := client(t)
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: kept}})
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: removed}})
	c.Caches.AddRole(discord.Role{ID: removed, GuildID: removed})
	c.Caches.SetGuildUnavailable(flagged, true)
	c.Caches.SetGuildUnready(flagged, true)

	ready(c, gateway.EventReady{
		User:   discord.OAuth2User{User: discord.User{ID: discordtest.SelfID}},
		Guilds: []discord.UnavailableGuild{{ID: kept, Unavailable: true}},
	})

	if _, ok := c.Caches.Guild(kept); !ok || !c.Caches.IsGuildUnready(kept) {
		t.Error("listed guild dropped or not marked unready")
	}
	if _, ok := c.Caches.Guild(removed); ok {
		t.Error("unlisted guild still cached")
	}
	if _, ok := c.Caches.Role(removed, removed); ok {
		t.Error("unlisted guild's role still cached")
	}
	if c.Caches.IsGuildUnavailable(flagged) || c.Caches.IsGuildUnready(flagged) {
		t.Error("unlisted guild still marked")
	}
	if !slices.Equal(*left, []snowflake.ID{removed}) {
		t.Errorf("GuildLeave for %v, want %v", *left, removed)
	}
	if c.ID() != discordtest.SelfID {
		t.Errorf("self = %v: READY's own handling skipped", c.ID())
	}
}

// TestGuildDeleteClearsMarks: a removal clears the unavailable mark an earlier outage left; an
// outage still sets it.
func TestGuildDeleteClearsMarks(t *testing.T) {
	t.Parallel()
	c, left := client(t)
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: kept}})
	guildDelete(c, kept, true) // outage
	if !c.Caches.IsGuildUnavailable(kept) {
		t.Fatal("outage didn't mark the guild unavailable")
	}
	guildDelete(c, kept, false) // removed while unavailable
	if c.Caches.IsGuildUnavailable(kept) || c.Caches.IsGuildUnready(kept) {
		t.Error("removal left the guild marked")
	}
	if !slices.Equal(*left, []snowflake.ID{kept}) {
		t.Errorf("GuildLeave for %v", *left)
	}
}

func ready(c *bot.Client, e gateway.EventReady) {
	h := gwext.Handlers()[gateway.EventTypeReady]
	h.HandleGatewayEvent(c, 1, 0, e)
}

func guildDelete(c *bot.Client, id snowflake.ID, unavailable bool) {
	h := gwext.Handlers()[gateway.EventTypeGuildDelete]
	h.HandleGatewayEvent(c, 1, 0, gateway.EventGuildDelete{UnavailableGuild: discord.UnavailableGuild{ID: id, Unavailable: unavailable}})
}

// TestMembersChunk: a part of a member list is dispatched with its place among them.
func TestMembersChunk(t *testing.T) {
	t.Parallel()
	c, _ := client(t)
	var got []gwext.GuildMembersChunk
	c.EventManager.AddEventListeners(bot.NewListenerFunc(func(e *gwext.GuildMembersChunk) {
		got = append(got, gwext.GuildMembersChunk{GuildID: e.GuildID, Nonce: e.Nonce, Index: e.Index, Count: e.Count})
	}))
	gwext.Handlers()[gateway.EventTypeGuildMembersChunk].HandleGatewayEvent(c, 1, 0,
		gateway.EventGuildMembersChunk{GuildID: kept, Nonce: "n", ChunkIndex: 1, ChunkCount: 3})
	if want := []gwext.GuildMembersChunk{{GuildID: kept, Nonce: "n", Index: 1, Count: 3}}; !slices.Equal(got, want) {
		t.Errorf("dispatched %+v, want %+v", got, want)
	}
}
