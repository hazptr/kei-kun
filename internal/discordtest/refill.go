package discordtest

import (
	"slices"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/gwext"
)

// Snapshot is the GUILD_CREATE that says of GuildID what c has cached.
func Snapshot(c cache.Caches) gateway.EventGuildCreate {
	var e gateway.EventGuildCreate
	e.CacheGuild, _ = c.Guild(GuildID)
	e.ID = GuildID
	e.Roles = slices.Collect(c.Roles(GuildID))
	for ch := range c.ChannelsForGuild(GuildID) {
		if th, ok := ch.(discord.GuildThread); ok {
			e.Threads = append(e.Threads, th)
		} else {
			e.Channels = append(e.Channels, ch)
		}
	}
	return e
}

// Refill handles e as the bot does after a new session, with c as its caches, and calls probe
// before and after each change of the server, its roles and its channels.
func Refill(c cache.Caches, e gateway.EventGuildCreate, probe func()) {
	client := &bot.Client{Caches: probed{c, probe}}
	client.EventManager = bot.NewEventManager(client)
	probe()
	gwext.Handlers()[gateway.EventTypeGuildCreate].HandleGatewayEvent(client, 1, 0, e)
}

type probed struct {
	cache.Caches
	probe func()
}

func (p probed) AddGuild(g discord.CacheGuild) {
	p.Caches.AddGuild(g)
	p.probe()
}

func (p probed) AddRole(r discord.Role) {
	p.Caches.AddRole(r)
	p.probe()
}

func (p probed) AddChannel(ch discord.GuildChannel) {
	p.Caches.AddChannel(ch)
	p.probe()
}

func (p probed) RemoveRolesByGuildID(id snowflake.ID) {
	p.Caches.RemoveRolesByGuildID(id)
	p.probe()
}

func (p probed) RemoveChannelsByGuildID(id snowflake.ID) {
	p.Caches.RemoveChannelsByGuildID(id)
	p.probe()
}
