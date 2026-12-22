// Package pickers answers what a dashboard section's pickers offer a viewer: the server's
// channels they may see, from the gateway caches (ADR 0024).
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
	ChannelsForGuild(guildID snowflake.ID) iter.Seq[discord.GuildChannel]
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// Sees reports for each channel of the server guild (no thread) whether v may see it: every one
// for the owner and Administrators, else those they have View Channel on, by the session's roles.
func Sees(c ChannelCache, guild snowflake.ID, v webapi.Viewer) func(ch discord.GuildChannel) bool {
	if v.Member.OwnerOrAdmin() {
		return func(discord.GuildChannel) bool { return true }
	}
	mem := discord.Member{User: discord.User{ID: v.UserID}, GuildID: guild, RoleIDs: v.Member.RoleIDs}
	return func(ch discord.GuildChannel) bool {
		return c.MemberPermissionsInChannel(ch, mem).Has(discord.PermissionViewChannel)
	}
}

// ChannelsFor are the cached channels of the server guild that v may see, threads aside, by
// position.
func ChannelsFor(c ChannelCache, guild snowflake.ID, v webapi.Viewer) Channels {
	sees := Sees(c, guild, v)
	out := Channels{Channels: []Channel{}}
	for ch := range c.ChannelsForGuild(guild) {
		if core.IsThread(ch.Type()) || !sees(ch) {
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
