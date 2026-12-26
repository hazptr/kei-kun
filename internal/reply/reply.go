// Package reply is what the modules that answer a member's message in its channel share (ADR
// 0023): which messages are a member's own text, the name a member shows, whether text brings in
// a link, the cooldowns and channel pauses, and throttled log lines; and the posts staff write: the
// embed, and the text and embed of one message. It holds no feature's rules.
package reply

import (
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// MemberText reports whether msg is a member's own text: a default message or a reply, not
// from a bot, a webhook or the system.
func MemberText(msg *discord.Message) bool {
	return (msg.Type == discord.MessageTypeDefault || msg.Type == discord.MessageTypeReply) &&
		!msg.Author.Bot && !msg.Author.System && msg.WebhookID == nil
}

// ShownName is the name a member shows: their nickname, global name, then username.
func ShownName(u discord.User, m *discord.Member) string {
	if m != nil && m.Nick != nil && *m.Nick != "" {
		return *m.Nick
	}
	if u.GlobalName != nil && *u.GlobalName != "" {
		return *u.GlobalName
	}
	return u.Username
}

// HasLink reports whether s holds a link Discord could embed: http:// or https://, in any case.
func HasLink(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "http://") || strings.Contains(s, "https://")
}

// AvatarURL is the link of the avatar u shows in the server: their server avatar (m, with the
// server's ID), else their own, else Discord's default.
func AvatarURL(u discord.User, m *discord.Member, guild snowflake.ID) string {
	if m != nil && m.Avatar != nil {
		mm := *m
		mm.User, mm.GuildID = u, guild
		return mm.EffectiveAvatarURL()
	}
	return u.EffectiveAvatarURL()
}
