package modlog

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/auditlog"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Discord embed limits.
const (
	maxDescription = 4096
	maxFieldValue  = 1024
)

// maxTranscript bounds a bulk-delete transcript file, in bytes: Discord takes far larger files,
// but the post waits in the log queue whole, so it is kept to what a log reader can use.
const maxTranscript = 1 << 20

// A bulk delete of up to inlineMessages kept messages whose transcript is at most inlineRunes long has it in the
// embed: a post without a file shares messages with others, so a raid's many small deletes don't fill the
// channel's queue.
const (
	inlineMessages = 5
	inlineRunes    = 1000
)

// NewAccountAge flags joins from accounts younger than this.
const NewAccountAge = 7 * 24 * time.Hour

// attachmentLines lists files by name, link and size, those uploaded with the post without the link.
func attachmentLines(atts []Attachment) string {
	var b strings.Builder
	for _, a := range atts {
		if a.Uploaded {
			fmt.Fprintf(&b, "%s (%s)\n", discordfmt.Escape(a.Filename), humanSize(a.Size))
			continue
		}
		fmt.Fprintf(&b, "[%s](%s) (%s)\n", discordfmt.Escape(a.Filename), a.URL, humanSize(a.Size))
	}
	return discordfmt.Truncate(b.String(), maxFieldValue)
}

func humanSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// EditEmbed logs an edited message, cur being its new state. old is nil when the message
// wasn't cached; copies is the page that shows the copies of its files, "" for none; own reports the server's own emoji.
func EditEmbed(old *CachedMessage, cur CachedMessage, jumpURL, copies string, own func(snowflake.ID) bool, now time.Time) discord.Embed {
	before := "*(not kept)*"
	if old != nil {
		before = shown(old.Content, maxFieldValue, own)
	}
	e := discord.NewEmbed().
		WithTitle("Message edited").
		WithColor(discordfmt.ColorYellow).
		WithDescription(fmt.Sprintf("%s in <#%d> · [jump](%s)", discordfmt.UserLine(cur.AuthorID, cur.AuthorTag), cur.ChannelID, jumpURL)).
		AddField("Before", before, false).
		AddField("After", shown(cur.Content, maxFieldValue, own), false).
		WithFooterText(fmt.Sprintf("Message %d", cur.MessageID)).
		WithTimestamp(now)
	if old != nil {
		if off := takenOff(old, &cur); len(off) > 0 {
			e = e.AddField(msgPostFilesOff().English(), attachmentLines(off), false)
		}
	}
	return addCopies(e, copies)
}

// addCopies links the page that shows a message's copies, "" for none.
func addCopies(e discord.Embed, copies string) discord.Embed {
	if copies != "" {
		e = e.AddField(msgPostCopies().English(), fmt.Sprintf("[%s](%s)", msgPostCopiesOpen().English(), copies), false)
	}
	return e
}

// DeleteEmbed logs a deleted message, listing the files its post doesn't carry. m is nil when it wasn't cached; copies
// and own are EditEmbed's.
func DeleteEmbed(m *CachedMessage, channelID, messageID snowflake.ID, copies string, own func(snowflake.ID) bool, now time.Time) discord.Embed {
	e := discord.NewEmbed().
		WithTitle("Message deleted").
		WithColor(discordfmt.ColorRed).
		WithFooterText(fmt.Sprintf("Message %d", messageID)).
		WithTimestamp(now)
	if m == nil {
		return e.WithDescription(fmt.Sprintf("<#%d> · sent %s · not kept", channelID, discordfmt.Relative(messageID.Time())))
	}
	e = e.WithDescription(fmt.Sprintf("%s in <#%d>, sent %s\n\n%s",
		discordfmt.UserLine(m.AuthorID, m.AuthorTag), channelID, discordfmt.Relative(m.CreatedAt), shown(m.Content, maxDescription-200, own)))
	if left := slices.DeleteFunc(slices.Clone(m.Attachments), func(a Attachment) bool { return a.Uploaded }); len(left) > 0 {
		e = e.AddField("Attachments", attachmentLines(left), false)
	}
	return addCopies(e, copies)
}

// BulkDeleteMessage logs a bulk delete with a transcript of what was cached: in the embed when it is short
// (inlineMessages), else as a file, cut to maxTranscript bytes; the description says how many cached
// messages the cut left out.
func BulkDeleteMessage(channelID snowflake.ID, ids []snowflake.ID, cached []CachedMessage, now time.Time) discord.MessageCreate {
	transcript, omitted := Transcript(cached, maxTranscript)
	desc := fmt.Sprintf("%d messages in <#%d> · %d kept", len(ids), channelID, len(cached))
	if omitted > 0 {
		desc += fmt.Sprintf(" · transcript truncated: %d omitted", omitted)
	}
	inline := len(cached) > 0 && len(cached) <= inlineMessages && utf8.RuneCountInString(transcript) <= inlineRunes
	if inline {
		desc += "\n" + discordfmt.Quote(strings.TrimSuffix(transcript, "\n"), maxDescription-200)
	}
	e := discord.NewEmbed().
		WithTitle("Messages bulk deleted").
		WithColor(discordfmt.ColorRed).
		WithDescription(desc).
		WithTimestamp(now)
	authors := map[snowflake.ID]int{}
	for i := range cached {
		authors[cached[i].AuthorID]++
	}
	if len(authors) > 0 {
		ids := make([]snowflake.ID, 0, len(authors))
		for id := range authors {
			ids = append(ids, id)
		}
		slices.SortFunc(ids, func(a, b snowflake.ID) int { return authors[b] - authors[a] })
		var b strings.Builder
		for _, id := range ids {
			fmt.Fprintf(&b, "<@%d>: %d\n", id, authors[id])
		}
		e = e.AddField("Authors", discordfmt.Truncate(b.String(), maxFieldValue), false)
	}
	mc := discord.NewMessageCreate().WithEmbeds(e)
	if len(cached) > 0 && !inline {
		mc.Files = []*discord.File{discord.NewFile(
			fmt.Sprintf("bulk-delete-%d.txt", channelID), "", strings.NewReader(transcript),
		)}
	}
	return mc
}

// Transcript renders cached messages as plain text, one block per message. When they take more
// than limit bytes it keeps the first blocks that fit with a last line counting the rest, the
// whole within limit unless that line alone is longer, and returns how many it left out.
func Transcript(msgs []CachedMessage, limit int) (string, int) {
	blocks := make([]string, len(msgs))
	size := 0
	for i := range msgs {
		blocks[i] = transcriptBlock(&msgs[i])
		size += len(blocks[i])
	}
	if size <= limit {
		return strings.Join(blocks, ""), 0
	}
	left := limit - len(transcriptMore(len(msgs))) // the widest the last line can be
	var b strings.Builder
	n := 0
	for ; n < len(blocks) && len(blocks[n]) <= left; n++ {
		b.WriteString(blocks[n])
		left -= len(blocks[n])
	}
	b.WriteString(transcriptMore(len(msgs) - n))
	return b.String(), len(msgs) - n
}

func transcriptBlock(m *CachedMessage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s (%d): %s\n", m.CreatedAt.UTC().Format(time.DateTime), m.AuthorTag, m.AuthorID, m.Content)
	for _, a := range m.Attachments {
		fmt.Fprintf(&b, "    attachment: %s %s\n", a.Filename, a.URL)
	}
	return b.String()
}

// transcriptMore is a cut transcript's last line, counting the n messages left out.
func transcriptMore(n int) string {
	if n == 1 {
		return "[truncated: 1 more message]\n"
	}
	return fmt.Sprintf("[truncated: %d more messages]\n", n)
}

// JoinEmbed logs a member joining.
func JoinEmbed(u discord.User, now time.Time) discord.Embed {
	created := u.ID.Time()
	e := discord.NewEmbed().
		WithTitle("Member joined").
		WithColor(discordfmt.ColorGreen).
		WithDescription(discordfmt.UserLine(u.ID, u.Username)).
		WithThumbnail(u.EffectiveAvatarURL()).
		AddField("Account created", fmt.Sprintf("%s (%s)", discordfmt.Full(created), discordfmt.Relative(created)), false).
		WithTimestamp(now)
	if now.Sub(created) < NewAccountAge {
		e = e.WithColor(discordfmt.ColorOrange).AddField("New account", "Under 7 days old", false)
	}
	if u.Bot {
		e = e.AddField("Bot", "yes", true)
	}
	return e
}

// LeaveEmbed logs a member leaving (or being kicked/banned). member may be zero if not cached.
func LeaveEmbed(u discord.User, member discord.Member, now time.Time) discord.Embed {
	e := discord.NewEmbed().
		WithTitle("Member left").
		WithColor(discordfmt.ColorGrey).
		WithDescription(discordfmt.UserLine(u.ID, u.Username)).
		WithThumbnail(u.EffectiveAvatarURL()).
		WithTimestamp(now)
	if member.JoinedAt != nil {
		e = e.AddField("Joined", fmt.Sprintf("%s (%s)", discordfmt.Full(*member.JoinedAt), discordfmt.Relative(*member.JoinedAt)), false)
	}
	if len(member.RoleIDs) > 0 {
		e = e.AddField("Roles", discordfmt.Truncate(roleMentions(member.RoleIDs), maxFieldValue), false)
	}
	return e
}

func roleMentions(ids []snowflake.ID) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprintf("<@&%d>", id)
	}
	return strings.Join(parts, " ")
}

// RoleDiff returns roles in after but not before, and roles in before but not after.
func RoleDiff(before, after []snowflake.ID) (added, removed []snowflake.ID) {
	for _, r := range after {
		if !slices.Contains(before, r) {
			added = append(added, r)
		}
	}
	for _, r := range before {
		if !slices.Contains(after, r) {
			removed = append(removed, r)
		}
	}
	return added, removed
}

func nick(p *string) string {
	if p == nil || *p == "" {
		return "*(none)*"
	}
	return discordfmt.Escape(*p)
}

func strPtrEq(a, b *string) bool {
	if a == nil || b == nil {
		return (a == nil || *a == "") && (b == nil || *b == "")
	}
	return *a == *b
}

// MemberUpdateEmbeds returns one embed per kind of change between old and cur (nickname,
// roles, server avatar). old must be a cached member; a zero old yields nothing.
func MemberUpdateEmbeds(old, cur discord.Member, now time.Time) []discord.Embed {
	if old.User.ID == 0 {
		return nil
	}
	who := discordfmt.UserLine(cur.User.ID, cur.User.Username)
	var out []discord.Embed
	if !strPtrEq(old.Nick, cur.Nick) {
		out = append(out, discord.NewEmbed().
			WithTitle("Nickname changed").
			WithColor(discordfmt.ColorBlue).
			WithDescription(who).
			AddField("Before", nick(old.Nick), true).
			AddField("After", nick(cur.Nick), true).
			WithTimestamp(now))
	}
	if added, removed := RoleDiff(old.RoleIDs, cur.RoleIDs); len(added)+len(removed) > 0 {
		e := discord.NewEmbed().WithTitle("Roles changed").WithColor(discordfmt.ColorBlue).WithDescription(who).WithTimestamp(now)
		if len(added) > 0 {
			e = e.AddField("Added", discordfmt.Truncate(roleMentions(added), maxFieldValue), false)
		}
		if len(removed) > 0 {
			e = e.AddField("Removed", discordfmt.Truncate(roleMentions(removed), maxFieldValue), false)
		}
		out = append(out, e)
	}
	if !strPtrEq(old.Avatar, cur.Avatar) {
		e := discord.NewEmbed().WithTitle("Server avatar changed").WithColor(discordfmt.ColorBlue).WithDescription(who).WithTimestamp(now)
		if u := cur.AvatarURL(); u != nil {
			e = e.WithThumbnail(*u)
		} else {
			e = e.AddField("After", "*(removed)*", false)
		}
		out = append(out, e)
	}
	return out
}

// ModActionEmbed logs a moderation action. targetName may be empty.
func ModActionEmbed(a auditlog.Action, targetName string, now time.Time) discord.Embed {
	titles := map[string]string{
		"ban": "Member banned", "unban": "Member unbanned", "kick": "Member kicked",
		"timeout": "Member timed out", "untimeout": "Timeout removed",
	}
	colors := map[string]int{
		"ban": discordfmt.ColorRed, "unban": discordfmt.ColorGreen, "kick": discordfmt.ColorOrange, "timeout": discordfmt.ColorOrange, "untimeout": discordfmt.ColorGreen,
	}
	reason := discordfmt.Truncate(discordfmt.Escape(a.Reason), maxFieldValue)
	if reason == "" {
		reason = "*(no reason)*"
	}
	e := discord.NewEmbed().
		WithTitle(titles[a.Kind]).
		WithColor(colors[a.Kind]).
		AddField("Member", discordfmt.UserLine(a.TargetID, targetName), false).
		AddField("Moderator", fmt.Sprintf("<@%d>", a.ModeratorID), true).
		AddField("Reason", reason, false).
		WithTimestamp(now)
	if a.Until != nil {
		e = e.AddField("Until", fmt.Sprintf("%s (%s)", discordfmt.Full(*a.Until), discordfmt.Relative(*a.Until)), true)
	}
	return e
}
