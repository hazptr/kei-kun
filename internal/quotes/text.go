package quotes

import (
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/msgtext"
	"github.com/hazptr/kei-kun/internal/reply"
)

// textOf is what msg says, in the open and in the server's language; none of a forwarded message, which
// may come from a channel its readers can't see.
func (m *Module) textOf(p *i18n.Printer, msg *discord.Message) msgtext.Text {
	if len(msg.MessageSnapshots) > 0 {
		return nil
	}
	return msgtext.Parse(msg.Content, names{caches: m.caches, guild: m.guild, mentioned: msg.Mentions}, msgtext.Words{
		Unknown: p.Text(msgUnknown()), Customize: p.Text(msgPageCustomize()), Browse: p.Text(msgPageBrowse()),
		Guide: p.Text(msgPageGuide()), LinkedRoles: p.Text(msgPageLinkedRoles()),
	})
}

// names are what a message's mentions name (msgtext.Names).
type names struct {
	caches    guildCache
	guild     snowflake.ID
	mentioned []discord.User // for who isn't in the server
}

// User is a member's name in the server, else a user's own.
func (n names) User(id snowflake.ID) (string, bool) {
	if mem, ok := n.caches.Member(n.guild, id); ok {
		return reply.ShownName(mem.User, &mem), true
	}
	if i := slices.IndexFunc(n.mentioned, func(u discord.User) bool { return u.ID == id }); i >= 0 {
		return reply.ShownName(n.mentioned[i], nil), true
	}
	return "", false
}

// Role is a role's name.
func (n names) Role(id snowflake.ID) (string, bool) {
	r, ok := n.caches.Role(n.guild, id)
	return r.Name, ok
}

// Channel is the name of a channel that everyone can see: Discord hides the others' from those who
// can't, which a picture couldn't. A public thread is seen by who sees its channel.
func (n names) Channel(id snowflake.ID) (string, bool) {
	ch, ok := n.caches.Channel(id)
	if !ok || ch.GuildID() != n.guild || ch.Type() == discord.ChannelTypeGuildPrivateThread {
		return "", false
	}
	seen := ch
	if core.IsThread(ch.Type()) {
		parent := ch.ParentID()
		if parent == nil {
			return "", false
		}
		if seen, ok = n.caches.Channel(*parent); !ok {
			return "", false
		}
	}
	if !n.caches.MemberPermissionsInChannel(seen, discord.Member{GuildID: n.guild}).Has(discord.PermissionViewChannel) {
		return "", false
	}
	return ch.Name(), true
}
