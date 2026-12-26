// Package pickers answers what a dashboard section's pickers offer a viewer: the server's
// channels they may see and its roles, from the gateway caches (ADR 0024).
package pickers

import (
	"cmp"
	"iter"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// ChannelCache is what the channel picker reads from the gateway caches (the client's Caches).
type ChannelCache interface {
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	ChannelsForGuild(guildID snowflake.ID) iter.Seq[discord.GuildChannel]
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// RoleCache is what the role picker reads from the gateway caches (the client's Caches).
type RoleCache interface {
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
}

// Sees reports for each channel of the server guild whether v may see it: every one for the owner and
// Administrators, else those they have View Channel on, by the session's roles. A thread has no
// overwrites of its own, so it goes by its cached parent: a public one is seen with it, a private one
// only by those who may also manage threads there (thread membership isn't cached).
func Sees(c ChannelCache, guild snowflake.ID, v webapi.Viewer) func(ch discord.GuildChannel) bool {
	return may(c, guild, v, func(discord.ChannelType) discord.Permissions { return discord.PermissionViewChannel })
}

// Reads reports for each channel of the server guild whether v may read the messages in it, old ones
// too (ToRead), threads as Sees has them.
func Reads(c ChannelCache, guild snowflake.ID, v webapi.Viewer) func(ch discord.GuildChannel) bool {
	return may(c, guild, v, ToRead)
}

// ToRead are the permissions reading a channel's messages takes: View Channel and Read Message History,
// and Connect in a voice or stage channel, where denying it denies the chat too.
func ToRead(t discord.ChannelType) discord.Permissions {
	need := discord.PermissionViewChannel | discord.PermissionReadMessageHistory
	if t == discord.ChannelTypeGuildVoice || t == discord.ChannelTypeGuildStageVoice {
		need |= discord.PermissionConnect
	}
	return need
}

// Writes reports for each channel of the server guild whether v may write messages in it: View Channel
// and Send Messages, everywhere for the owner and Administrators. Never a thread, whose own permission and
// state it doesn't judge.
func Writes(c ChannelCache, guild snowflake.ID, v webapi.Viewer) func(ch discord.GuildChannel) bool {
	writes := may(c, guild, v, func(discord.ChannelType) discord.Permissions {
		return discord.PermissionViewChannel | discord.PermissionSendMessages
	})
	return func(ch discord.GuildChannel) bool { return !core.IsThread(ch.Type()) && writes(ch) }
}

// Pings reports for each channel of the server guild, threads aside, whether v may ping every role in it, not
// only the mentionable ones: Mention Everyone, everywhere for the owner and Administrators.
func Pings(c ChannelCache, guild snowflake.ID, v webapi.Viewer) func(ch discord.GuildChannel) bool {
	return may(c, guild, v, func(discord.ChannelType) discord.Permissions { return discord.PermissionMentionEveryone })
}

// may reports for each channel of guild whether v has there what takes says for its type.
func may(c ChannelCache, guild snowflake.ID, v webapi.Viewer, takes func(discord.ChannelType) discord.Permissions) func(ch discord.GuildChannel) bool {
	if v.Member.OwnerOrAdmin() {
		return func(discord.GuildChannel) bool { return true }
	}
	mem := discord.Member{User: discord.User{ID: v.UserID}, GuildID: guild, RoleIDs: v.Member.RoleIDs}
	return func(ch discord.GuildChannel) bool {
		if !core.IsThread(ch.Type()) {
			return c.MemberPermissionsInChannel(ch, mem).Has(takes(ch.Type()))
		}
		p := ch.ParentID()
		if p == nil {
			return false
		}
		parent, ok := c.Channel(*p)
		if !ok || parent.GuildID() != guild || core.IsThread(parent.Type()) {
			return false
		}
		need := takes(parent.Type())
		if ch.Type() == discord.ChannelTypeGuildPrivateThread {
			need |= discord.PermissionManageThreads
		}
		return c.MemberPermissionsInChannel(parent, mem).Has(need)
	}
}

// Places is where a viewer reads rows stored with their channel: everywhere with All, else in the
// Visible channels, and in private threads under the Managed ones. It holds no threads: a thread's row
// is stored with its parent, so it can be judged after the thread left the cache.
type Places struct {
	All              bool
	Visible, Managed []snowflake.ID
}

// PlacesFor is where in the server guild v reads rows, by Reads' rule.
func PlacesFor(c ChannelCache, guild snowflake.ID, v webapi.Viewer) Places {
	if v.Member.OwnerOrAdmin() {
		return Places{All: true}
	}
	mem := discord.Member{User: discord.User{ID: v.UserID}, GuildID: guild, RoleIDs: v.Member.RoleIDs}
	var out Places
	for ch := range c.ChannelsForGuild(guild) {
		if core.IsThread(ch.Type()) {
			continue
		}
		perms := c.MemberPermissionsInChannel(ch, mem)
		if !perms.Has(ToRead(ch.Type())) {
			continue
		}
		out.Visible = append(out.Visible, ch.ID())
		if perms.Has(discord.PermissionManageThreads) {
			out.Managed = append(out.Managed, ch.ID())
		}
	}
	return out
}

// ChannelsFor are the cached channels of the server guild that v may see, threads aside, by
// position.
func ChannelsFor(c ChannelCache, guild snowflake.ID, v webapi.Viewer) Channels {
	sees := Sees(c, guild, v)
	return ChannelList(c.ChannelsForGuild(guild), func(ch discord.GuildChannel) bool {
		return !core.IsThread(ch.Type()) && sees(ch)
	})
}

// ChannelList are the channels that keep reports true for, by position.
func ChannelList(channels iter.Seq[discord.GuildChannel], keep func(ch discord.GuildChannel) bool) Channels {
	out := Channels{Channels: []Channel{}}
	for ch := range channels {
		if !keep(ch) {
			continue
		}
		w := Channel{ID: ch.ID(), Name: ch.Name(), Type: int(ch.Type()), Position: ch.Position()}
		if p := ch.ParentID(); p != nil && *p != 0 {
			parent := *p
			w.ParentID = &parent
		}
		out.Channels = append(out.Channels, w)
	}
	slices.SortFunc(out.Channels, func(x, y Channel) int {
		return cmp.Or(cmp.Compare(x.Position, y.Position), cmp.Compare(x.ID, y.ID))
	})
	return out
}

// RolesFor are the cached roles of the server guild but @everyone, highest first.
func RolesFor(c RoleCache, guild snowflake.ID) Roles {
	out := Roles{Roles: []Role{}}
	for r := range c.Roles(guild) {
		if r.ID != guild {
			out.Roles = append(out.Roles, Role{ID: r.ID, Name: r.Name, Color: r.Color, Position: r.Position})
		}
	}
	slices.SortFunc(out.Roles, func(x, y Role) int {
		return cmp.Or(cmp.Compare(y.Position, x.Position), cmp.Compare(x.ID, y.ID))
	})
	return out
}
