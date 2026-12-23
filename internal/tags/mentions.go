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

// isMention reports whether word is a user's mention and nothing else.
func isMention(word string) bool {
	return strings.HasPrefix(word, "<@") && userMention.FindString(word) == word
}

// mentioned are the members args mentions whom the tag's message pings, the first maxPinged in order,
// each once: never the caller, a bot or anyone the server's member cache doesn't hold (someone who
// left, a webhook), nor replied, whom the reply pings (0: none).
func (m *Module) mentioned(args string, caller, replied snowflake.ID) []snowflake.ID {
	var out []snowflake.ID
	for _, at := range userMention.FindAllStringSubmatch(args, -1) {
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
func (r rendered) pinging(users []snowflake.ID) rendered {
	r.text = mentionFirst(r.text, users)
	r.pings = users
	return r
}

// mentionFirst puts the mentions of those of users whom text doesn't mention before it, cut to
// Discord's 2000 units as a whole. A text opening with line-start markdown (a heading, quote, list
// or code fence) goes on the next line, so it keeps its formatting.
func mentionFirst(text string, users []snowflake.ID) string {
	var missing []string
	for _, u := range users {
		id := u.String()
		if !strings.Contains(text, "<@"+id+">") && !strings.Contains(text, "<@!"+id+">") {
			missing = append(missing, "<@"+id+">")
		}
	}
	if len(missing) == 0 {
		return text
	}
	line := strings.Join(missing, " ")
	switch {
	case strings.TrimSpace(text) == "":
		return line
	case lineStartMarkdown(text):
		line += "\n"
	default:
		line += " "
	}
	return discordfmt.Cut(line+text, maxMessage, func(s string) string { return s })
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
