package core

import (
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// Member is what the access service reads about a member of the guild (ADR 0018 §2).
type Member struct {
	UserID       snowflake.ID
	RoleIDs      []snowflake.ID
	Permissions  discord.Permissions // server-wide, from the member's roles
	GuildOwnerID snowflake.ID        // the guild's owner; 0 if unknown
}

// OwnerOrAdmin reports whether m is the guild's owner or holds Administrator: who passes every
// capability, and who Discord shows every channel.
func (m Member) OwnerOrAdmin() bool {
	return m.GuildOwnerID != 0 && m.UserID == m.GuildOwnerID || m.Permissions.Has(discord.PermissionAdministrator)
}

// CanPostIn reports whether a member whose permissions in ch are perms (as Discord resolved them
// for an interaction) may post there: Send Messages, or Send Messages in Threads in a thread;
// Administrator holds both. The check before a public answer in a member's name (ADR 0018 §2,
// one of Discord's own gates); false without a channel.
func CanPostIn(ch discord.InteractionChannel, perms discord.Permissions) bool {
	if ch.MessageChannel == nil {
		return false
	}
	need := discord.PermissionSendMessages
	if gc, ok := ch.MessageChannel.(discord.GuildChannel); ok && IsThread(gc.Type()) {
		need = discord.PermissionSendMessagesInThreads
	}
	return perms.Has(need) || perms.Has(discord.PermissionAdministrator)
}

// IsThread reports whether t is a thread channel type.
func IsThread(t discord.ChannelType) bool {
	return t == discord.ChannelTypeGuildPublicThread || t == discord.ChannelTypeGuildPrivateThread ||
		t == discord.ChannelTypeGuildNewsThread
}

// MemberCache is what MemberFromCache reads from the gateway caches (the client's Caches).
type MemberCache interface {
	Guild(guildID snowflake.ID) (discord.CacheGuild, bool)
	Role(guildID, roleID snowflake.ID) (discord.Role, bool)
	MemberPermissions(member discord.Member) discord.Permissions
}

// MemberFromCache is the access service's view of user userID in guildID: the guild's owner from
// the cache, and the member's roles and server-wide permissions (from the cached roles, channel
// overwrites aside). member may be nil when the caller has no member data: no roles then. An
// error means the guild or one of the member's roles isn't cached, so no check can be
// applied; callers treat the member as unknown and don't act.
func MemberFromCache(c MemberCache, guildID, userID snowflake.ID, member *discord.Member) (Member, error) {
	g, ok := c.Guild(guildID)
	if !ok {
		return Member{}, fmt.Errorf("guild %d not cached", guildID)
	}
	m := Member{UserID: userID, GuildOwnerID: g.OwnerID}
	if member == nil {
		return m, nil
	}
	for _, r := range member.RoleIDs {
		if _, ok := c.Role(guildID, r); !ok {
			return Member{}, fmt.Errorf("role %d of member %d not cached", r, userID)
		}
	}
	mem := *member
	mem.User.ID = userID
	mem.GuildID = guildID
	m.RoleIDs = mem.RoleIDs
	m.Permissions = c.MemberPermissions(mem)
	return m, nil
}
