package levels

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/dropnote"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// The notices of members whose XP was dropped (ADR 0015 §5, ADR 0014 G5): at the buffer's bound,
// once per period of refusals (kind kindNotRecorded), and at shutdown, once at the end of Drain
// (kind kindLost). Lost XP is not protected moderation work, so the post is an ordinary one, not
// logpost's First lane.

// The drop periods' kinds.
const (
	kindNotRecorded = "xp not recorded"
	kindLost        = "xp lost at shutdown"
)

// dropPart is one closed period that lists members.
type dropPart struct {
	lost bool // the shutdown period
	r    dropnote.Report
}

// reportNotRecorded is the not-recorded period's OnClose, on its timer's goroutine: it hands the
// notice off and never blocks.
func (m *Module) reportNotRecorded(r dropnote.Report) {
	m.report(m.baseCtx(), []dropPart{{r: r}})
}

// report logs a warning per part with members, the record that survives every failure of the
// post, then queues one post to the mod log channel read now, if one is set, rendered for the
// server. It makes no Discord call and doesn't block.
func (m *Module) report(ctx context.Context, parts []dropPart) {
	kept := parts[:0:0]
	for _, p := range parts {
		if p.r.Distinct > 0 {
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		return
	}
	for _, p := range kept {
		m.log.LogAttrs(ctx, slog.LevelWarn, "members with xp dropped", p.attrs()...)
	}
	channel := m.shared.Current().Logs.Mod
	if channel == 0 {
		return
	}
	m.posts.Enqueue(ctx, channel, dropNotice(m.locales.ForServer().Text, kept, m.now()))
}

// attrs is the warning's attributes for p.
func (p *dropPart) attrs() []slog.Attr {
	reason := kindNotRecorded
	if p.lost {
		reason = kindLost
	}
	members := strconv.Itoa(p.r.Distinct)
	if p.r.Capped {
		members += "+"
	}
	ids := make([]string, len(p.r.Subjects))
	for i, id := range p.r.Subjects {
		ids[i] = id.String()
	}
	return []slog.Attr{
		slog.String("reason", reason), slog.String("members", members), slog.String("ids", strings.Join(ids, " ")),
		slog.Time("since", p.r.Since), slog.Time("last", p.r.Last),
	}
}

// dropNotice is the post of parts (at least one), rendered by text: an embed per part, the
// members' IDs as text, pinging nobody.
func dropNotice(text func(core.Msg) string, parts []dropPart, now time.Time) logpost.Post {
	embeds := make([]discord.Embed, 0, len(parts))
	for i := range parts {
		embeds = append(embeds, parts[i].embed(text, now))
	}
	return logpost.Post{Embeds: embeds, AllowedMentions: &discord.AllowedMentions{}}
}

// embed is p's embed: the title, what happened, the IDs in a code block and how many more there
// are.
func (p *dropPart) embed(text func(core.Msg) string, now time.Time) discord.Embed {
	title, first := msgNotRecordedTitle(p.r.Distinct), msgNotRecorded(discordfmt.Full(p.r.Since), discordfmt.Full(p.r.Last))
	if p.lost {
		title, first = msgLostTitle(p.r.Distinct), msgLost()
	}
	var b strings.Builder
	b.WriteString(text(first))
	b.WriteString("\n```\n")
	for _, id := range p.r.Subjects {
		b.WriteString(id.String())
		b.WriteByte('\n')
	}
	b.WriteString("```")
	switch more := p.r.Distinct - len(p.r.Subjects); {
	case p.r.Capped && more > 0:
		b.WriteString("\n" + text(msgMoreThan(more)))
	case more > 0:
		b.WriteString("\n" + text(msgMore(more)))
	}
	return discord.NewEmbed().
		WithTitle(text(title)).
		WithColor(discordfmt.ColorOrange).
		WithDescription(b.String()).
		WithTimestamp(now)
}
