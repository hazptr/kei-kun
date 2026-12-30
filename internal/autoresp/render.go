package autoresp

import (
	"regexp"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/reply"
)

// The placeholders every response may use, without braces; a regex's response also uses its
// groups' numbers and names, which these three can't be.
const (
	keyUser    = "user"
	keyMention = "mention"
	keyChannel = "channel"
)

// filled are the texts of the placeholders every response may use.
type filled struct {
	user, mention, channel string
	// name and avatar are what a tag's answer takes: the name not escaped, the avatar's link.
	name, avatar string
}

// rendered is a response ready to send.
type rendered struct {
	text    string         // "" without an embed: nothing to send
	embed   *discord.Embed // a tag's; nil: none
	mention bool           // it mentions the author through {mention}
	// noEmbeds: with a member's text in it, it holds a link the rule doesn't, so the message is sent
	// with SUPPRESS_EMBEDS and a member can't make the bot post a preview of a page of their choice.
	noEmbeds bool
	member   bool // it uses text the member chose: their name or a capture
}

// shown is what r shows, for the shadow log: its text, then its embed's.
func (r rendered) shown() string { return reply.Shown(r.text, r.embed) }

// render fills response's placeholders in one pass (text a placeholder brings in is never read
// again); any other brace text stays as written. The result is cut to Discord's 2000 units; one
// of white space only is "".
func render(response string, f filled, c captures) rendered {
	var (
		out rendered
		b   strings.Builder
	)
	for rest := response; rest != ""; {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:open])
		rest = rest[open:]
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			b.WriteString(rest)
			break
		}
		v, ok := out.value(rest[1:end], f, &c)
		if !ok { // the brace is text; a placeholder may start right after it
			b.WriteByte('{')
			rest = rest[1:]
			continue
		}
		b.WriteString(v)
		rest = rest[end+1:]
	}
	out.text = discordfmt.Cut(b.String(), MaxResponse, func(s string) string { return s })
	if strings.TrimSpace(out.text) == "" {
		return rendered{}
	}
	out.noEmbeds = out.member && newLink(out.text, response)
	return out
}

// link matches what Discord may embed, up to the next white space or <: in the whole text, so one
// put together from several placeholders is found.
var link = regexp.MustCompile(`(?i)https?://[^\s<]+`)

// newLink reports whether text holds a link response, its template, doesn't.
func newLink(text, response string) bool {
	found := link.FindAllString(text, -1)
	if len(found) == 0 {
		return false
	}
	own := link.FindAllString(response, -1)
	return slices.ContainsFunc(found, func(l string) bool { return !slices.Contains(own, l) })
}

// value is the text of the placeholder key, noting what its use means for the message.
func (r *rendered) value(key string, f filled, c *captures) (string, bool) {
	switch key {
	case keyUser:
		r.member = true
		return f.user, true
	case keyMention:
		r.mention = true
		return f.mention, true
	case keyChannel:
		return f.channel, true
	}
	v, ok := c.lookup(key)
	r.member = r.member || ok
	if c.image { // it passed no AutoMod and no anti-spam: no link, no invite, no markdown,
		// at the start of a line either
		v = discordfmt.Escape(discordfmt.Defuse(v))
	}
	return v, ok
}

// empty reports whether there is nothing to send.
func (r *rendered) empty() bool { return r.text == "" && r.embed == nil }

// fits reports whether lines have room below r's text without cutting it.
func (r *rendered) fits(lines ...string) bool {
	n := discordfmt.Units(r.text)
	for _, l := range lines {
		if l != "" {
			n += len("\n") + discordfmt.Units(l)
		}
	}
	return n <= MaxResponse
}

// under is r with lines below its text, the empty ones left out, which is cut to make room for them.
func (r rendered) under(lines ...string) rendered {
	var tail strings.Builder
	for _, l := range lines {
		if l != "" {
			tail.WriteString("\n" + l)
		}
	}
	if r.text == "" { // an embed alone
		r.text = strings.TrimPrefix(tail.String(), "\n")
		return r
	}
	r.text = cut(r.text, MaxResponse-discordfmt.Units(tail.String())) + tail.String()
	return r
}

// message is r as sent, answering message to (0: not as a reply). Nobody is pinged but author,
// and only through {mention}: no @everyone, role or replied user, whatever a capture brought in.
func (r *rendered) message(author, to snowflake.ID) discord.MessageCreate {
	mc := discord.MessageCreate{Content: r.text, AllowedMentions: &discord.AllowedMentions{}}
	if r.mention {
		mc.AllowedMentions.Users = []snowflake.ID{author}
	}
	if r.embed != nil {
		mc.Embeds = []discord.Embed{*r.embed}
	}
	if r.noEmbeds {
		mc.Flags = discord.MessageFlagSuppressEmbeds
	}
	if to != 0 {
		mc.MessageReference = &discord.MessageReference{MessageID: &to}
	}
	return mc
}
