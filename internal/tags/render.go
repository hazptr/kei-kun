package tags

import (
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/tagtext"
)

// maxMessage is Discord's message content limit in UTF-16 units.
const maxMessage = 2000

// caller is who called a tag, and where: what the placeholders fill in.
type caller struct {
	userID    snowflake.ID
	name      string // the member's shown name: nickname, global name, username
	channelID snowflake.ID
	args      string // the text after the name; "" for /tag
	avatar    string // the caller's avatar link (their server avatar, else their own, else the default)
}

// rendered is a tag's message: its text and embed, whether it mentions the caller, and whether
// its links must not embed.
type rendered struct {
	text     string         // the message's, with what pinging adds
	own      string         // the tag's own
	sender   string         // the line naming the caller; "": none (Module.senderLine)
	template string         // the text with {user} left in, not cut (tagtext.Answer)
	embed    *discord.Embed // nil: none
	mention  bool
	pings    []snowflake.ID // the members the call mentions (Module.mentioned)
	// noEmbeds is set when the arguments brought in a link: the message is sent with
	// SUPPRESS_EMBEDS, so a caller can't make the bot post a preview of a page of their choice.
	// Discord's flag is per message, so the body's own links don't embed either then.
	noEmbeds bool
}

// shown is what r shows, for the shadow log: its text, then its embed's.
func (r rendered) shown() string { return reply.Shown(r.text, r.embed) }

// call renders t for the member who called it. The text is cut to Discord's 2000 units, the embed's
// parts to theirs (reply.Render). When the arguments bring a link into the text or write a link's
// host, the message's embeds are suppressed; with an embed of the tag's own, that would hide too,
// the link goes in <…> instead, which shows no preview. A Discord address they make is broken up.
func (rd renderer) call(t *entry, c caller) rendered {
	return rd.render(t, tagtext.Caller{
		Name: c.name, Mention: "<@" + c.userID.String() + ">", Channel: "<#" + c.channelID.String() + ">", Avatar: c.avatar,
	}, c.args)
}

// render is call with the caller's texts given.
func (rd renderer) render(t *entry, c tagtext.Caller, typed string) rendered {
	link := linksArgs(t.content, typed, t.review)
	host := !t.review && typed != "" && argsInHost.MatchString(t.content)
	f := &filler{renderer: rd, at: rd.now(), who: c, typed: typed, args: typed, asWritten: t.review}
	if link && t.embed != nil {
		f.args = reply.WrapLinks(typed)
	}
	text, template := f.fill(t.content)
	var made []string // Discord addresses
	if typed != "" {
		made = newAddresses(text, t.content)
	}
	if len(made) > 0 {
		text = breakAddresses(text, made)
	}
	if t.embed != nil && host {
		text = reply.WrapNewLinks(text, t.content)
	}
	// The embed's {args} take the arguments as typed: an embed's text never previews a link.
	f.args = typed
	text = cutTo(text, maxMessage)
	return rendered{
		text:     text,
		own:      text,
		template: template,
		embed:    reply.Render(t.embed, reply.Fill{Text: f.text, Plain: f.plainText, Link: f.linkText}),
		mention:  strings.Contains(t.content, phMention),
		noEmbeds: (link || host) && t.embed == nil,
	}
}

// empty reports whether there is nothing to send: a body of {args} alone, called without any.
func (r rendered) empty() bool { return strings.TrimSpace(r.text) == "" && r.embed == nil }

// embeds is r's embed as a message's embeds: none, or the one.
func (r rendered) embeds() []discord.Embed {
	if r.embed == nil {
		return nil
	}
	return []discord.Embed{*r.embed}
}

// flags are a tag message's flags: SUPPRESS_EMBEDS when r says so, added to base.
func (r rendered) flags(base discord.MessageFlags) discord.MessageFlags {
	if r.noEmbeds {
		return base.Add(discord.MessageFlagSuppressEmbeds)
	}
	return base
}

// allowedMentions is every tag message's: no @everyone, @here, roles or replied user, and among
// users only the caller, when the body asks for {mention}, and r's pings. Any other mention in a
// body or the arguments renders without pinging. A prefix reply may allow its replied user (reply_ping).
func allowedMentions(r rendered, c caller) *discord.AllowedMentions {
	am := &discord.AllowedMentions{}
	if r.mention {
		am.Users = []snowflake.ID{c.userID}
	}
	am.Users = append(am.Users, r.pings...)
	return am
}

// lineStartMarkdown reports whether text opens with markdown Discord renders only at a line's
// start: a heading or subtext (#, -#), a quote (>), a list item (-, *, 1.) or a code fence.
func lineStartMarkdown(text string) bool {
	for _, p := range []string{"# ", "## ", "### ", "-# ", "> ", ">>> ", "- ", "* ", "```"} {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	i := 0
	for i < len(text) && text[i] >= '0' && text[i] <= '9' {
		i++
	}
	return i > 0 && strings.HasPrefix(text[i:], ". ")
}
