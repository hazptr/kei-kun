package tags

import (
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// The placeholders a body may use (ADR 0016); any other brace text is sent as written.
const (
	phUser    = "{user}"
	phMention = "{mention}"
	phChannel = "{channel}"
	phArgs    = "{args}"
)

// maxMessage is Discord's message content limit in UTF-16 units.
const maxMessage = 2000

// caller is who called a tag, and where: what the placeholders fill in.
type caller struct {
	userID    snowflake.ID
	name      string // the member's shown name: nickname, global name, username
	channelID snowflake.ID
	args      string // the text after the name; "" for /tag
}

// rendered is a tag's message: its text, whether it mentions the caller, and whether its
// links must not embed.
type rendered struct {
	text    string
	mention bool
	// noEmbeds is set when {args} brought in a link: the message is sent with
	// SUPPRESS_EMBEDS, so a caller can't make the bot post a preview of a page of their choice.
	// Discord's flag is per message, so the body's own links don't embed either then.
	noEmbeds bool
}

// render fills body's placeholders for c, in one pass (text a placeholder brings in is never
// read again): {user} the caller's shown name, escaped; {mention} their mention; {channel} the
// channel's; {args} the arguments as typed. The result is cut to Discord's 2000 units. When
// the body uses {args} and the arguments hold a link, the message's embeds are suppressed.
func render(body string, c caller) rendered {
	r := strings.NewReplacer(
		phUser, discordfmt.Escape(c.name),
		phMention, "<@"+c.userID.String()+">",
		phChannel, "<#"+c.channelID.String()+">",
		phArgs, c.args,
	)
	return rendered{
		text:     discordfmt.Cut(r.Replace(body), maxMessage, func(s string) string { return s }),
		mention:  strings.Contains(body, phMention),
		noEmbeds: strings.Contains(body, phArgs) && hasLink(c.args),
	}
}

// hasLink reports whether s holds a link Discord could embed: http:// or https://, in any case.
func hasLink(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "http://") || strings.Contains(s, "https://")
}

// flags are a tag message's flags: SUPPRESS_EMBEDS when r says so, added to base.
func (r rendered) flags(base discord.MessageFlags) discord.MessageFlags {
	if r.noEmbeds {
		return base.Add(discord.MessageFlagSuppressEmbeds)
	}
	return base
}

// allowedMentions is every tag message's: no @everyone, @here, roles or replied user, and only
// the caller among users, when the body asks for {mention}. Mentions in a body or the
// arguments render without pinging. A prefix reply may allow its replied user (reply_ping).
func allowedMentions(r rendered, c caller) *discord.AllowedMentions {
	am := &discord.AllowedMentions{}
	if r.mention {
		am.Users = []snowflake.ID{c.userID}
	}
	return am
}

// mentionFirst puts user's mention before text, cut to Discord's 2000 units as a whole, and
// adds user to am's users: the ping a reply would have carried, for a message sent without its
// reference. am allows no replied user then. A text opening with line-start markdown (a heading,
// quote, list or code fence) goes on the next line, so it keeps its formatting.
func mentionFirst(text string, am discord.AllowedMentions, user snowflake.ID) (string, *discord.AllowedMentions) {
	am.RepliedUser = false
	if !slices.Contains(am.Users, user) {
		am.Users = append(slices.Clone(am.Users), user)
	}
	sep := " "
	if lineStartMarkdown(text) {
		sep = "\n"
	}
	out := discordfmt.Cut("<@"+user.String()+">"+sep+text, maxMessage, func(s string) string { return s })
	return out, &am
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

// shownName is the name a member shows: their nickname, global name, then username.
func shownName(u discord.User, m *discord.Member) string {
	if m != nil && m.Nick != nil && *m.Nick != "" {
		return *m.Nick
	}
	if u.GlobalName != nil && *u.GlobalName != "" {
		return *u.GlobalName
	}
	return u.Username
}
