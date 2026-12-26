package core

import (
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// namedPermission is a permission and its display name.
type namedPermission struct {
	p    discord.Permissions
	name string
}

// namedPermissions is the display order and the names of the permissions the modules use, as
// Discord's role settings and invite screen show them.
func namedPermissions() []namedPermission {
	return []namedPermission{
		{discord.PermissionViewChannel, "View Channels"},
		{discord.PermissionSendMessages, "Send Messages"},
		{discord.PermissionSendMessagesInThreads, "Send Messages in Threads"},
		{discord.PermissionCreatePublicThreads, "Create Public Threads"},
		{discord.PermissionCreatePrivateThreads, "Create Private Threads"},
		{discord.PermissionEmbedLinks, "Embed Links"},
		{discord.PermissionAttachFiles, "Attach Files"},
		{discord.PermissionReadMessageHistory, "Read Message History"},
		{discord.PermissionSendPolls, "Create Polls"},
		{discord.PermissionMentionEveryone, "Mention Everyone"},
		{discord.PermissionManageMessages, "Manage Messages"},
		{discord.PermissionManageChannels, "Manage Channels"},
		{discord.PermissionManageThreads, "Manage Threads"},
		{discord.PermissionManageRoles, "Manage Roles"},
		{discord.PermissionConnect, "Connect"},
		{discord.PermissionKickMembers, "Kick Members"},
		{discord.PermissionBanMembers, "Ban Members"},
		{discord.PermissionModerateMembers, "Moderate Members"},
		{discord.PermissionViewAuditLog, "View Audit Log"},
		{discord.PermissionCreateGuildExpressions, "Create Expressions"},
		{discord.PermissionAdministrator, "Administrator"},
	}
}

// PermissionName is one permission's display name; one outside the table above gets disgo's.
func PermissionName(p discord.Permissions) string {
	for _, n := range namedPermissions() {
		if n.p == p {
			return n.name
		}
	}
	return p.String()
}

// PermissionNames lists the permissions in p by display name: the table's order first, then any
// other bit from the lowest.
func PermissionNames(p discord.Permissions) []string {
	var out []string
	for _, n := range namedPermissions() {
		if p.Has(n.p) {
			out = append(out, n.name)
			p = p.Remove(n.p)
		}
	}
	for i := range 63 { // Permissions is an int64: bit 63 is never a permission
		if bit := discord.Permissions(1) << i; p.Has(bit) {
			out = append(out, bit.String())
		}
	}
	return out
}

// RoleCache is what the permission and hierarchy checks read from the gateway caches (the
// client's Caches).
type RoleCache interface {
	MemberCache
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
}

// CachedMember is userID's member in guildID from the cache, failing unless it, each of its
// roles and @everyone are cached, so permissions and ranks computed from it are complete.
func CachedMember(c RoleCache, guildID, userID snowflake.ID) (discord.Member, error) {
	m, ok := c.Member(guildID, userID)
	if !ok {
		return discord.Member{}, fmt.Errorf("member %d not cached", userID)
	}
	m.GuildID, m.User.ID = guildID, userID
	if _, ok := c.Role(guildID, guildID); !ok {
		return discord.Member{}, fmt.Errorf("@everyone of guild %d not cached", guildID)
	}
	for _, r := range m.RoleIDs {
		if _, ok := c.Role(guildID, r); !ok {
			return discord.Member{}, fmt.Errorf("role %d of member %d not cached", r, userID)
		}
	}
	return m, nil
}

// EffectivePermissions is userID's server-wide permissions in guildID from the cache:
// @everyone's and its roles', all of them for Administrator or the server's owner; channel
// overwrites aside. A member timed out (CommunicationDisabledUntil in the future) keeps only View
// Channels and Read Message History, as Discord applies it; owners and Administrators are never
// timed out.
func EffectivePermissions(c RoleCache, guildID, userID snowflake.ID) (discord.Permissions, error) {
	g, ok := c.Guild(guildID)
	if !ok {
		return 0, fmt.Errorf("guild %d not cached", guildID)
	}
	m, err := CachedMember(c, guildID, userID)
	if err != nil {
		return 0, err
	}
	return memberPermissions(c, &g, userID, &m), nil
}

// RoleRank is a role's place in the hierarchy; the zero value is a member without roles, below
// every role (the @everyone role).
type RoleRank struct {
	Set      bool
	Position int
	ID       snowflake.ID
}

// Below reports whether r is strictly below o. Discord orders roles by position, and roles at
// the same position by ID, the lower (older) ID above.
func (r RoleRank) Below(o RoleRank) bool {
	switch {
	case !o.Set:
		return false
	case !r.Set:
		return true
	case r.Position != o.Position:
		return r.Position < o.Position
	default:
		return r.ID > o.ID
	}
}

// HighestRole is the rank of the highest of roles in guildID; the zero rank for none. A role the
// cache doesn't hold is an error.
func HighestRole(c MemberCache, guildID snowflake.ID, roles []snowflake.ID) (RoleRank, error) {
	var top RoleRank
	for _, id := range roles {
		r, ok := c.Role(guildID, id)
		if !ok {
			return RoleRank{}, fmt.Errorf("role %d not cached", id)
		}
		if rank := (RoleRank{Set: true, Position: r.Position, ID: id}); top.Below(rank) {
			top = rank
		}
	}
	return top, nil
}

// ActRefusal is why the bot can't act on a member; ActAllowed if it can.
type ActRefusal int

const (
	// ActAllowed is no refusal.
	ActAllowed ActRefusal = iota
	// ActLacksPermission is the bot without the action's permission.
	ActLacksPermission
	// ActTargetOwner is a target that owns the server: above every role.
	ActTargetOwner
	// ActTargetAbove is a member target whose highest role is at or above the bot's.
	ActTargetAbove
)

// ActTarget is the user an action is taken on.
type ActTarget struct {
	ID snowflake.ID
	// Member is set for a member of the guild, with its Roles; the hierarchy applies to members
	// only (a ban by ID or an unban has no roles to compare).
	Member bool
	Roles  []snowflake.ID
}

// BotCanAct is whether the bot (botID) may take an action needing perm on target in guildID, as
// Discord decides it, checked in this order: the bot holds perm (server-wide; Administrator
// grants all; 0 for a hierarchy check alone), the target isn't the server's owner, and a member
// target's highest role is strictly below the bot's. An error means the guild, the bot's member,
// @everyone or a role isn't cached; callers don't act then.
func BotCanAct(c RoleCache, guildID, botID snowflake.ID, perm discord.Permissions, target ActTarget,
) (ActRefusal, error) {
	g, ok := c.Guild(guildID)
	if !ok {
		return ActAllowed, fmt.Errorf("guild %d not cached", guildID)
	}
	bot, err := CachedMember(c, guildID, botID)
	if err != nil {
		return ActAllowed, fmt.Errorf("bot: %w", err)
	}
	if !memberPermissions(c, &g, botID, &bot).Has(perm) {
		return ActLacksPermission, nil
	}
	if target.ID == g.OwnerID {
		return ActTargetOwner, nil
	}
	if !target.Member {
		return ActAllowed, nil
	}
	top, err := HighestRole(c, guildID, target.Roles)
	if err != nil {
		return ActAllowed, fmt.Errorf("target: %w", err)
	}
	botTop, err := HighestRole(c, guildID, bot.RoleIDs)
	if err != nil {
		return ActAllowed, fmt.Errorf("bot: %w", err)
	}
	if !top.Below(botTop) {
		return ActTargetAbove, nil
	}
	return ActAllowed, nil
}
