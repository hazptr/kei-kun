package starboard

import (
	"iter"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/pickers"
)

// Who may read a post (ADR 0042 §2): whoever sees the starboard by their roles must be able to read
// the original's channel.

// channelCache is what the check reads from the gateway caches (the client's Caches).
type channelCache interface {
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
}

// refusal is why a channel's messages aren't shown on the starboard; "" when they are.
type refusal string

const (
	refusedUnknown refusal = "channel or roles not cached, or hidden from the bot"
	refusedPrivate refusal = "private thread"
	refusedAge     refusal = "age-restricted"
	refusedClosed  refusal = "some role sees the starboard and not the channel"
)

// hidden reports whether Discord keeps ch's real settings from the bot, which can't see it.
func hidden(ch discord.GuildChannel) bool { return ch.Flags().Has(discord.ChannelFlagObfuscated) }

// place is the channel whose settings ch's go by: a thread's parent, else ch itself. False when that
// isn't cached or is hidden.
func place(c channelCache, ch discord.GuildChannel) (discord.GuildChannel, bool) {
	if hidden(ch) {
		return nil, false
	}
	if !core.IsThread(ch.Type()) {
		return ch, true
	}
	p := ch.ParentID()
	if p == nil {
		return nil, false
	}
	parent, ok := c.Channel(*p)
	if !ok || hidden(parent) || core.IsThread(parent.Type()) {
		return nil, false
	}
	return parent, true
}

// ageRestricted reports whether ch is for adults only. A thread says nothing of its own.
func ageRestricted(ch discord.GuildChannel) bool {
	switch c := ch.(type) {
	case discord.GuildForumChannel:
		return c.NSFW
	case discord.GuildMediaChannel:
		return c.NSFW
	case interface{ NSFW() bool }:
		return c.NSFW()
	}
	return false
}

// refused is why messages of ch, a channel or thread, aren't shown on starboard, a channel of the same
// server, as far as c knows.
func refused(c channelCache, starboard, ch discord.GuildChannel) refusal {
	if ch.Type() == discord.ChannelTypeGuildPrivateThread {
		return refusedPrivate
	}
	source, ok := place(c, ch)
	if !ok || hidden(starboard) {
		return refusedUnknown
	}
	if ageRestricted(source) && !ageRestricted(starboard) {
		return refusedAge
	}
	roles := slices.Collect(c.Roles(starboard.GuildID()))
	// The channels are cached before the roles after an outage, and without those nobody would be shut out.
	if !slices.ContainsFunc(roles, func(r discord.Role) bool { return r.ID == starboard.GuildID() }) {
		return refusedUnknown
	}
	if _, ok := shutOut(roles, starboard, source); ok {
		return refusedClosed
	}
	return ""
}

// rights are what a role gives and takes in the two channels.
type rights struct {
	id         snowflake.ID
	base       discord.Permissions // server-wide
	board, src overwrite
}

// overwrite is a role's in one channel.
type overwrite struct{ allow, deny discord.Permissions }

func overwriteOf(ch discord.GuildChannel, role snowflake.ID) overwrite {
	o, _ := ch.PermissionOverwrites().Role(role)
	return overwrite{allow: o.Allow, deny: o.Deny}
}

// shutOut finds roles that together see starboard and can't read source; false when there are none, so
// that whoever sees the starboard by their roles can read it. It answers one role, or two, or only
// @everyone, whose ID is the server's.
//
// Two are enough: a role's allow beats every role's deny, and a deny only takes away what is given
// server-wide or to @everyone. So of any set of roles that sees the starboard, either one role is let
// in there, or none is denied it and one of them, or @everyone, has the permission. That one alone, or
// with one role the source denies what is missing, lacks it there as the whole set does. Overwrites for
// one member, and the roles of bots, don't count.
func shutOut(roles []discord.Role, starboard, source discord.GuildChannel) ([]snowflake.ID, bool) {
	guild := starboard.GuildID()
	need := pickers.ToRead(source.Type())
	everyone := rights{id: guild, board: overwriteOf(starboard, guild), src: overwriteOf(source, guild)}
	all := make([]rights, 1, len(roles)+1) // the first gives and takes nothing: @everyone alone
	all[0].id = guild
	for i := range roles {
		r := &roles[i]
		switch {
		case r.ID == guild:
			everyone.base = r.Permissions
		case r.Tags != nil && r.Tags.BotID != nil:
		default:
			all = append(all, rights{id: r.ID, base: r.Permissions, board: overwriteOf(starboard, r.ID), src: overwriteOf(source, r.ID)})
		}
	}
	shut := func(w, d *rights) bool {
		base := everyone.base | w.base | d.base
		if base.Has(discord.PermissionAdministrator) {
			return false
		}
		in := func(e, a, b overwrite) discord.Permissions {
			return (base|e.allow)&^e.deny&^(a.deny|b.deny) | a.allow | b.allow
		}
		return in(everyone.board, w.board, d.board).Has(discord.PermissionViewChannel) && !in(everyone.src, w.src, d.src).Has(need)
	}
	for i := range all {
		w := &all[i]
		if shut(w, &all[0]) {
			return []snowflake.ID{w.id}, true
		}
		for j := range all {
			if d := &all[j]; d.src.deny&need != 0 && shut(w, d) {
				return []snowflake.ID{w.id, d.id}, true
			}
		}
	}
	return nil, false
}
