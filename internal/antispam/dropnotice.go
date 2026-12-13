package antispam

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/dropnote"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// The notice of members whose protected actions the queue dropped (ADR 0014 G5 and G17): at a
// full queue, once per period of drops, and at shutdown, once at the end of Drain.

// dropPart is one part of a report that still lists members: the full period or the shutdown
// period.
type dropPart struct {
	shutdown bool
	r        dropnote.Report
}

// dropParts is r's parts with members left, Full first.
func dropParts(r actionq.DropReport) []dropPart {
	parts := make([]dropPart, 0, 2)
	if r.Full.Distinct > 0 {
		parts = append(parts, dropPart{r: r.Full})
	}
	if r.Shutdown.Distinct > 0 {
		parts = append(parts, dropPart{shutdown: true, r: r.Shutdown})
	}
	return parts
}

// reportDropped is the action queue's Config.Report. It logs a warning per part with members,
// the record that survives every failure of the post, then queues one First post to the mod log
// channel read now, if one is set. It makes no Discord call and doesn't block.
func (s *Module) reportDropped(ctx context.Context, r actionq.DropReport) {
	parts := dropParts(r)
	if len(parts) == 0 {
		return // members dropped were all admitted again
	}
	for _, p := range parts {
		s.log.LogAttrs(ctx, slog.LevelWarn, "members with dropped actions", p.attrs()...)
	}
	channel := s.shared.Current().Logs.Mod
	if channel == 0 {
		return
	}
	s.posts.Enqueue(ctx, channel, dropNotice(core.Msg.English, parts, s.now()))
}

// attrs is the warning's attributes for p.
func (p *dropPart) attrs() []slog.Attr {
	reason := "shutdown"
	if !p.shutdown {
		kinds := slices.Sorted(maps.Keys(p.r.Units)) // expired, queue bytes full, queue full
		reason = strings.Join(kinds, ", ")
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
// members' IDs as text, pinging nobody, in logpost's First lane so it reaches the mod log ahead
// of a raid's backlog and within Close at shutdown.
func dropNotice(text func(core.Msg) string, parts []dropPart, now time.Time) logpost.Post {
	embeds := make([]discord.Embed, 0, len(parts))
	for i := range parts {
		embeds = append(embeds, parts[i].embed(text, now))
	}
	return logpost.Post{Embeds: embeds, AllowedMentions: &discord.AllowedMentions{}, First: true}
}

// embed is p's embed: the title, what happened, the IDs listed in a code block (never mentions:
// decision 2 rules out pinging them) and how many more there are.
func (p *dropPart) embed(text func(core.Msg) string, now time.Time) discord.Embed {
	var b strings.Builder
	b.WriteString(text(p.firstLine()))
	b.WriteString("\n```\n")
	for _, id := range p.r.Subjects {
		b.WriteString(id.String())
		b.WriteByte('\n')
	}
	b.WriteString("```")
	switch more := p.r.Distinct - len(p.r.Subjects); {
	case p.r.Capped && more > 0: // capped but at most 100 held after forgets: the plain form, none
		b.WriteString("\n" + text(msgDroppedMoreThan(more)))
	case more > 0:
		b.WriteString("\n" + text(msgDroppedMore(more)))
	}
	return discord.NewEmbed().
		WithTitle(text(msgDroppedTitle(p.r.Distinct))).
		WithColor(discordfmt.ColorOrange).
		WithDescription(b.String()).
		WithTimestamp(now)
}

// firstLine is what happened to p's actions: the bot shut down; or, for the full period, the
// queue was full, they expired (actionq.KindExpired: waited past the queue's MaxAge), or both.
func (p *dropPart) firstLine() core.Msg {
	if p.shutdown {
		return msgDroppedShutdown()
	}
	since, last := discordfmt.Full(p.r.Since), discordfmt.Full(p.r.Last)
	if p.r.Units[actionq.KindExpired] == 0 {
		return msgDroppedFull(since, last)
	}
	full := "no"
	for kind, n := range p.r.Units {
		if kind != actionq.KindExpired && n > 0 {
			full = "yes"
		}
	}
	return msgDroppedExpired(full, since, last)
}
