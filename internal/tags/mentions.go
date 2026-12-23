package tags

import (
	"regexp"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// maxPinged is the most members one call pings by mentioning them.
const maxPinged = 3

// userMention is a user's mention as a message's content holds it; never a role's.
var userMention = regexp.MustCompile(`<@!?(\d{15,20})>`)

// mentionWord is a word of user mentions and nothing else.
var mentionWord = regexp.MustCompile(`^(?:<@!?\d{15,20}>)+$`)

// literal is text in which Discord makes no mention: an escaped character, code, and a link in <…>.
var literal = regexp.MustCompile("(?s)\\\\.|```.*?```|``.+?``|`[^`]+`|(?i:<https?://[^\\s>]*>)")

// live is s without what Discord shows as written, so a mention left in it is one.
func live(s string) string { return literal.ReplaceAllString(s, " ") }

// mentioned are the members args mentions (live) whom the tag's message pings, the first maxPinged in order,
// each once: never the caller, a bot or anyone the server's member cache doesn't hold (someone who
// left, a webhook), nor replied, whom the reply pings (0: none).
func (m *Module) mentioned(args string, caller, replied snowflake.ID) []snowflake.ID {
	var out []snowflake.ID
	for _, at := range userMention.FindAllStringSubmatch(live(args), -1) {
		id, err := snowflake.Parse(at[1])
		if err != nil || id == caller || id == replied || slices.Contains(out, id) {
			continue
		}
		if mem, ok := m.caches.Member(m.guild, id); !ok || mem.User.Bot {
			continue
		}
		if out = append(out, id); len(out) == maxPinged {
			break
		}
	}
	return out
}

// pinging is r pinging users: those its text doesn't mention already ({args}) are mentioned first.
// sender is a line put last ("": none).
func (r rendered) pinging(users []snowflake.ID, sender string) rendered {
	r.pings, r.sender = users, sender
	r.text = r.mentioning(users)
	return r
}

// mentioning is r's message text: those of users whom the tag's own text doesn't mention, that text, and
// the sender's line, the tag's text cut so that the whole fits Discord's 2000 units.
func (r rendered) mentioning(users []snowflake.ID) string {
	end := ""
	if r.sender != "" {
		end = "\n" + r.sender
	}
	room := maxMessage - discordfmt.Units(end)
	first := make([]string, 0, len(users))
	for {
		text := cutTo(mentionLine(first, r.own)+r.own, room)
		// A mention put first can push another, which the text held, over the limit.
		shown, before := live(text), len(first)
		for _, u := range users {
			if id := u.String(); !strings.Contains(shown, "<@"+id+">") && !strings.Contains(shown, "<@!"+id+">") {
				first = append(first, "<@"+id+">")
			}
		}
		if len(first) == before {
			return text + end
		}
	}
}

// mentionLine is mentions as they stand before text: on a line of their own where text opens with
// line-start markdown (a heading, quote, list or code fence), so it keeps its formatting.
func mentionLine(mentions []string, text string) string {
	line := strings.Join(mentions, " ")
	switch {
	case line == "" || strings.TrimSpace(text) == "":
		return line
	case lineStartMarkdown(text):
		return line + "\n"
	}
	return line + " "
}

func cutTo(s string, units int) string {
	return discordfmt.Cut(s, units, func(s string) string { return s })
}

// senderLine names the caller under a tag's message that pings members they mentioned, where nothing else
// would: the call is deleted and the tag doesn't name them. "" otherwise.
func (m *Module) senderLine(t *entry, dm *discord.Message, shown string, pings []snowflake.ID) string {
	if len(pings) == 0 || !t.deleteCall || t.namesCaller() {
		return ""
	}
	name := discordfmt.Inline(shown)
	if name == "" { // a name of invisible characters
		name = discordfmt.Inline(dm.Author.Username)
	}
	return "-# " + m.locales.ForServer().Text(msgSentBy(name))
}

// namesCaller reports whether t's text or embed names or mentions who called it.
func (t *entry) namesCaller() bool {
	names := func(s string) bool { return strings.Contains(s, phUser) || strings.Contains(s, phMention) }
	return names(t.content) || slices.ContainsFunc(t.embed.Texts(), names)
}

// replyTo is the message dm replies to (0: none), which the tag's reply answers too, and its author
// when ping says to ping them (pingable).
func replyTo(dm *discord.Message, ping bool) (reference, replied snowflake.ID) {
	if dm.Type != discord.MessageTypeReply || dm.MessageReference == nil || dm.MessageReference.MessageID == nil {
		return 0, 0
	}
	if ping {
		replied = pingable(dm.ReferencedMessage, dm.Author.ID)
	}
	return *dm.MessageReference.MessageID, replied
}
