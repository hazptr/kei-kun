package levels

import (
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// What earns XP (ADR 0015 §4): pure decisions over the message, the settings and the channel
// cache.

// memberMessage reports whether msg is a member's own message: a default message or a reply
// (a thread starter or a forum post's first message is a default one), not from a bot, a webhook
// or the system.
func memberMessage(msg *discord.Message) bool {
	return (msg.Type == discord.MessageTypeDefault || msg.Type == discord.MessageTypeReply) &&
		!msg.Author.Bot && !msg.Author.System && msg.WebhookID == nil
}

// channelCache is the channel cache the step reads a thread's parent from.
type channelCache interface {
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
}

// place is what a message's channel means for XP.
type place int

const (
	placeEarns   place = iota
	placeExempt        // an exempt channel, or a thread under one
	placeUnknown       // not in the cache, or a thread without a parent: earns nothing
)

// channelPlace is ch's place under exempt: exempt when listed or a thread whose parent is; with
// exempt channels set, a channel the cache lacks (or a thread without a parent) is unknown, so a
// no-XP forum's threads never earn through a cache miss. With none set, every channel earns and
// the cache isn't read.
func channelPlace(c channelCache, exempt []snowflake.ID, ch snowflake.ID) place {
	if len(exempt) == 0 {
		return placeEarns
	}
	if slices.Contains(exempt, ch) {
		return placeExempt
	}
	gc, ok := c.Channel(ch)
	if !ok {
		return placeUnknown
	}
	th, ok := gc.(discord.GuildThread)
	if !ok {
		return placeEarns
	}
	parent := th.ParentID()
	switch {
	case parent == nil:
		return placeUnknown
	case slices.Contains(exempt, *parent):
		return placeExempt
	}
	return placeEarns
}

// noXP reports whether the author is in levels.no_xp, from the caches (the event's member
// roles, the cached guild's owner and roles' permissions). A guild or role the cache lacks
// reads as in no scope, so the message earns (ADR 0018 §9: an exemption is never granted to a
// member the rule can't be applied to); the miss is counted.
func (m *Module) noXP(user snowflake.ID, member *discord.Member) bool {
	mem, err := core.MemberFromCache(m.roleCache, m.guild, user, member)
	if err != nil {
		m.scopeMisses.Add(1)
		return false
	}
	return m.access.In(mem, ScopeNoXP)
}
