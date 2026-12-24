package gwext

import (
	"iter"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"
)

// CacheOpts are the role and channel caches Handlers' GUILD_CREATE refills. disgo's handler clears a
// server's roles and channels and adds the event's one by one, so for a moment after every new
// session most of them look deleted. These take the event's in one step before it runs, so a
// reader finds the server as it was or as it is.
func CacheOpts() []cache.ConfigOpt {
	return []cache.ConfigOpt{
		cache.WithRoleCache(cache.NewRoleCache(newRoles())),
		cache.WithChannelCache(cache.NewChannelCache(newChannels())),
	}
}

// refill puts e's roles and channels into the caches in place of the server's old ones. The
// handler's own clearing, which follows, is skipped, and it adds the same ones again.
func refill(client *bot.Client, e gateway.EventGuildCreate) {
	if c, ok := client.Caches.ChannelCache().(*channels); ok {
		list := make([]discord.GuildChannel, 0, len(e.Channels)+len(e.Threads))
		for _, ch := range e.Channels {
			list = append(list, discord.ApplyGuildIDToChannel(ch, e.ID))
		}
		for i := range e.Threads {
			list = append(list, discord.ApplyGuildIDToThread(e.Threads[i], e.ID))
		}
		c.replace(e.ID, list)
	}
	if c, ok := client.Caches.RoleCache().(*roles); ok {
		list := slices.Clone(e.Roles)
		for i := range list {
			list[i].GuildID = e.ID
		}
		c.replace(e.ID, list)
	}
}

// roles is disgo's role cache behind a pointer, so a server's roles are replaced in one step.
type roles struct {
	mu     sync.Mutex // held by the writers
	filled snowflake.ID
	cur    atomic.Pointer[cache.GroupedCache[discord.Role]]
}

func newRoles() *roles {
	c, empty := &roles{}, emptyRoles()
	c.cur.Store(&empty)
	return c
}

func emptyRoles() cache.GroupedCache[discord.Role] {
	return cache.NewGroupedCache[discord.Role](cache.FlagRoles, cache.FlagRoles, nil)
}

func (c *roles) load() cache.GroupedCache[discord.Role] { return *c.cur.Load() }

func (c *roles) replace(guild snowflake.ID, list []discord.Role) {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := emptyRoles()
	for id, r := range c.load().All() { //nolint:gocritic // an iterator's values are copies
		if id != guild {
			next.Put(id, r.ID, r)
		}
	}
	for i := range list {
		next.Put(guild, list[i].ID, list[i])
	}
	c.cur.Store(&next)
	c.filled = guild
}

func (c *roles) Get(guild, id snowflake.ID) (discord.Role, bool) { return c.load().Get(guild, id) }

func (c *roles) Put(guild, id snowflake.ID, r discord.Role) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load().Put(guild, id, r)
}

func (c *roles) Remove(guild, id snowflake.ID) (discord.Role, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.load().Remove(guild, id)
}

// GroupRemove removes the server's roles, but not right after a replace: that is the handler's
// clearing.
func (c *roles) GroupRemove(guild snowflake.ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.filled == guild {
		c.filled = 0
		return
	}
	c.load().GroupRemove(guild)
}

func (c *roles) RemoveIf(f cache.GroupedFilterFunc[discord.Role]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load().RemoveIf(f)
}

func (c *roles) GroupRemoveIf(guild snowflake.ID, f cache.GroupedFilterFunc[discord.Role]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load().GroupRemoveIf(guild, f)
}

func (c *roles) Len() int                                       { return c.load().Len() }
func (c *roles) GroupLen(guild snowflake.ID) int                { return c.load().GroupLen(guild) }
func (c *roles) All() iter.Seq2[snowflake.ID, discord.Role]     { return c.load().All() }
func (c *roles) GroupAll(g snowflake.ID) iter.Seq[discord.Role] { return c.load().GroupAll(g) }

// channels is roles for the channels, which disgo doesn't group by server.
type channels struct {
	mu     sync.Mutex
	filled snowflake.ID
	cur    atomic.Pointer[cache.Cache[discord.GuildChannel]]
}

func newChannels() *channels {
	c, empty := &channels{}, emptyChannels()
	c.cur.Store(&empty)
	return c
}

func emptyChannels() cache.Cache[discord.GuildChannel] {
	return cache.NewCache[discord.GuildChannel](cache.FlagChannels, cache.FlagChannels, nil)
}

func (c *channels) load() cache.Cache[discord.GuildChannel] { return *c.cur.Load() }

func (c *channels) replace(guild snowflake.ID, list []discord.GuildChannel) {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := emptyChannels()
	for ch := range c.load().All() {
		if ch.GuildID() != guild {
			next.Put(ch.ID(), ch)
		}
	}
	for _, ch := range list {
		next.Put(ch.ID(), ch)
	}
	c.cur.Store(&next)
	c.filled = guild
}

func (c *channels) Get(id snowflake.ID) (discord.GuildChannel, bool) { return c.load().Get(id) }

func (c *channels) Put(id snowflake.ID, ch discord.GuildChannel) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load().Put(id, ch)
}

func (c *channels) Remove(id snowflake.ID) (discord.GuildChannel, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.load().Remove(id)
}

// RemoveIf removes the channels f picks, but right after a replace none of that server: that is the
// handler's clearing.
func (c *channels) RemoveIf(f cache.FilterFunc[discord.GuildChannel]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	filled := c.filled
	c.filled = 0
	c.load().RemoveIf(func(ch discord.GuildChannel) bool { return (filled == 0 || ch.GuildID() != filled) && f(ch) })
}

func (c *channels) Len() int                            { return c.load().Len() }
func (c *channels) All() iter.Seq[discord.GuildChannel] { return c.load().All() }
