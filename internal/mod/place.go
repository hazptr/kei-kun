package mod

import (
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// Who may act in a channel (ADR 0025 §4): beside the action's capability, the moderator and the bot
// each need the action's Discord permission in that very channel, with its overwrites, by the
// gateway cache. What the cache can't tell is refused or an error, never acted on.

// channelCache finds the server's channels and a member's permissions in one (the client's Caches).
type channelCache interface {
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	ChannelsForGuild(guildID snowflake.ID) iter.Seq[discord.GuildChannel]
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// place is where a channel action works.
type place struct {
	ch discord.GuildChannel
	// perms is the channel whose overwrites count: ch, or a thread's parent, since a thread has none.
	perms discord.GuildChannel
	// inside: the command was used in ch, so its user is in it, a private thread too.
	inside bool
}

// placeOf is ch as a place. A thread whose parent isn't cached is an error: nobody's permissions in
// it are known.
func (m *Module) placeOf(ch discord.GuildChannel, inside bool) (place, error) {
	if !core.IsThread(ch.Type()) {
		return place{ch: ch, perms: ch, inside: inside}, nil
	}
	id := ch.ParentID()
	if id == nil {
		return place{}, fmt.Errorf("thread %d without a parent", ch.ID())
	}
	parent, ok := m.caches.Channel(*id)
	if !ok || parent.GuildID() != m.guild || core.IsThread(parent.Type()) {
		return place{}, fmt.Errorf("parent %d of thread %d not cached", *id, ch.ID())
	}
	return place{ch: ch, perms: parent, inside: inside}, nil
}

// usedIn is the place an interaction was used in. A thread is read from the interaction, since the
// cache holds no archived one; any other channel from the cache, since the interaction's lacks the
// overwrites.
func (m *Module) usedIn(at discord.InteractionChannel) (place, error) {
	if th, ok := at.MessageChannel.(discord.GuildThread); ok {
		return m.placeOf(th, true)
	}
	if at.MessageChannel == nil {
		return place{}, fmt.Errorf("interaction without a channel")
	}
	ch, ok := m.channel(at.ID())
	if !ok {
		return place{}, fmt.Errorf("channel %d not cached", at.ID())
	}
	return m.placeOf(ch, true)
}

// channel is the server's channel or active thread id, from the cache.
func (m *Module) channel(id snowflake.ID) (discord.GuildChannel, bool) {
	ch, ok := m.caches.Channel(id)
	if !ok || ch.GuildID() != m.guild {
		return nil, false
	}
	return ch, true
}

// private reports whether p is a private thread.
func (p place) private() bool { return p.ch.Type() == discord.ChannelTypeGuildPrivateThread }

// needs are the permissions perm takes in p, whoever acts: View Channel, Connect in a voice or stage
// channel, where denying it denies the rest, and Manage Threads in a private thread the action isn't
// used from, whose members aren't cached.
func (p place) needs(perm discord.Permissions) discord.Permissions {
	perm = perm.Add(discord.PermissionViewChannel)
	switch p.perms.Type() {
	case discord.ChannelTypeGuildVoice, discord.ChannelTypeGuildStageVoice:
		perm = perm.Add(discord.PermissionConnect)
	default:
	}
	if p.private() && !p.inside {
		perm = perm.Add(discord.PermissionManageThreads)
	}
	return perm
}

// lacks are those of p.needs(perm) mem has not in p, each once.
func (m *Module) lacks(p place, mem discord.Member, perm discord.Permissions) discord.Permissions {
	need := p.needs(perm)
	return need.Remove(m.caches.MemberPermissionsInChannel(p.perms, mem) & need)
}

// actorLacks are the permissions a lacks for perm in p; none for the owner and Administrators.
func (m *Module) actorLacks(a core.Member, p place, perm discord.Permissions) discord.Permissions {
	if a.OwnerOrAdmin() {
		return 0
	}
	return m.lacks(p, discord.Member{User: discord.User{ID: a.UserID}, GuildID: m.guild, RoleIDs: a.RoleIDs}, perm)
}

// placeRefusal is why a, needing perm, or the bot, needing botPerm, can't act in p; the zero Msg for
// neither.
func (m *Module) placeRefusal(a Actor, p place, perm, botPerm discord.Permissions) (core.Msg, error) {
	if missing := m.actorLacks(a.Member, p, perm); missing != 0 {
		return msgMissingHere(permissionList(missing)), nil
	}
	missing, err := m.botLacks(p, botPerm)
	if err != nil {
		return core.Msg{}, err
	}
	if missing != 0 {
		return msgBotLacksHere(permissionList(missing)), nil
	}
	return core.Msg{}, nil
}

// botLacks are the permissions the bot lacks for perm in p.
func (m *Module) botLacks(p place, perm discord.Permissions) (discord.Permissions, error) {
	bot, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if err != nil {
		return 0, fmt.Errorf("bot: %w", err)
	}
	return m.lacks(p, bot, perm), nil
}

// permissionList names p for a refusal, by Discord's own names.
func permissionList(p discord.Permissions) string { return strings.Join(core.PermissionNames(p), ", ") }

// visibility is which channels' actions and rows a viewer of the dashboard sees.
type visibility struct {
	all     bool           // the owner and Administrators: everything, deleted channels too
	sees    []snowflake.ID // the channels, no threads, they have View Channel on
	private []snowflake.ID // of those, where Manage Threads shows them private threads
}

// visibilityOf is v's, by the cached channels.
func (m *Module) visibilityOf(v core.Member) visibility {
	if v.OwnerOrAdmin() {
		return visibility{all: true}
	}
	var out visibility
	mem := discord.Member{User: discord.User{ID: v.UserID}, GuildID: m.guild, RoleIDs: v.RoleIDs}
	for ch := range m.caches.ChannelsForGuild(m.guild) {
		if core.IsThread(ch.Type()) {
			continue
		}
		perms := m.caches.MemberPermissionsInChannel(ch, mem)
		if !perms.Has(discord.PermissionViewChannel) {
			continue
		}
		out.sees = append(out.sees, ch.ID())
		if perms.Has(discord.PermissionManageThreads) {
			out.private = append(out.private, ch.ID())
		}
	}
	slices.Sort(out.sees)
	slices.Sort(out.private)
	return out
}

// shows reports whether a channel is visible: channel itself, or by its parent (0 for none) when it
// is a thread, a private one or not. ListChannelActions decides the same in SQL.
func (v visibility) shows(channel, parent snowflake.ID, private bool) bool {
	switch {
	case v.all:
		return true
	case private:
		return contains(v.private, parent)
	case parent != 0:
		return contains(v.sees, parent)
	default:
		return contains(v.sees, channel)
	}
}

// contains reports whether id is in ids, which are sorted.
func contains(ids []snowflake.ID, id snowflake.ID) bool {
	_, ok := slices.BinarySearch(ids, id)
	return ok
}

// showsPlace is shows for p.
func (v visibility) showsPlace(p place) bool {
	if p.perms.ID() == p.ch.ID() {
		return v.shows(p.ch.ID(), 0, false)
	}
	return v.shows(p.ch.ID(), p.perms.ID(), p.private())
}
