package autoresp

import (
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
}

// rendered is a response ready to send.
type rendered struct {
	text    string // "": nothing to send
	mention bool   // it mentions the author through {mention}
	// noEmbeds: a capture it uses holds a link, so the message is sent with SUPPRESS_EMBEDS and a
	// member can't make the bot post a preview of a page of their choice.
	noEmbeds bool
}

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
	return out
}

// value is the text of the placeholder key, noting what its use means for the message.
func (r *rendered) value(key string, f filled, c *captures) (string, bool) {
	switch key {
	case keyUser:
		return f.user, true
	case keyMention:
		r.mention = true
		return f.mention, true
	case keyChannel:
		return f.channel, true
	}
	v, ok := c.lookup(key)
	r.noEmbeds = r.noEmbeds || ok && reply.HasLink(v)
	return v, ok
}

// message is r as sent, answering message to (0: not as a reply). Nobody is pinged but author,
// and only through {mention}: no @everyone, role or replied user, whatever a capture brought in.
func (r *rendered) message(author, to snowflake.ID) discord.MessageCreate {
	mc := discord.MessageCreate{Content: r.text, AllowedMentions: &discord.AllowedMentions{}}
	if r.mention {
		mc.AllowedMentions.Users = []snowflake.ID{author}
	}
	if r.noEmbeds {
		mc.Flags = discord.MessageFlagSuppressEmbeds
	}
	if to != 0 {
		mc.MessageReference = &discord.MessageReference{MessageID: &to}
	}
	return mc
}
