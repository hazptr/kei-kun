package modlog

import (
	"cmp"
	"context"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/logpost"
)

var _ core.DropObserver = (*Module)(nil)

// missedOrder is the order of the missed events notice's lines: the module's protected events
// as the log categories list them. Another name follows, sorted.
func missedOrder() []string {
	return []string{
		"GuildMessageDelete", "GuildMessageDeleteBulk",
		"GuildMemberJoin", "GuildMemberLeave", "GuildMemberUpdate",
		"GuildAuditLogEntryCreate",
	}
}

// EventsDropped implements core.DropObserver (ADR 0014 G17): it logs the drops at warn, then
// queues one notice to the mod log channel read now, ahead of the channel's waiting posts
// (logpost's First lane), so staff hear of it inside a raid's backlog and at shutdown. It only
// reads settings and enqueues: no REST call.
func (s *Module) EventsDropped(ctx context.Context, d core.EventDrops) {
	s.logMissed(ctx, d)
	ch := s.shared.Current().Logs.Mod
	if ch == 0 {
		return
	}
	s.posts.Enqueue(ctx, ch, logpost.Post{
		Embeds:          []discord.Embed{MissedEmbed(d, core.Msg.English, s.now())},
		AllowedMentions: &discord.AllowedMentions{},
		First:           true,
	})
}

// logMissed is the operator's record of a notice, which survives a post that is lost: the
// span, the discard count and, in the group events, one attribute per event type with its count.
func (s *Module) logMissed(ctx context.Context, d core.EventDrops) {
	attrs := make([]slog.Attr, 0, 3+len(d.Events))
	if !d.Since.IsZero() {
		attrs = append(attrs, slog.Time("since", d.Since), slog.Time("last", d.Last))
	}
	attrs = append(attrs, slog.Int64("discarded", d.Discarded))
	if names := missedEvents(d.Events); len(names) > 0 {
		events := make([]slog.Attr, 0, len(names))
		for _, name := range names {
			events = append(events, slog.Int64(name, d.Events[name]))
		}
		attrs = append(attrs, slog.GroupAttrs("events", events...))
	}
	s.log.LogAttrs(ctx, slog.LevelWarn, "events missed", attrs...)
}

// missedEvents is the event types with a nonzero count, in missedOrder and then by name.
func missedEvents(events map[string]int64) []string {
	order := missedOrder()
	rank := func(name string) int {
		if i := slices.Index(order, name); i >= 0 {
			return i
		}
		return len(order)
	}
	var out []string
	for name, n := range events {
		if n > 0 {
			out = append(out, name)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a, b))
	})
	return out
}

// MissedEmbed is the missed events notice: titled with the events dropped by type (their sum,
// held at the largest int64), the span, a line per event type with its count, and the discard
// line. With only a discard count it is titled as a shutdown notice and has no span. text
// renders a message (English until the module gets a server locale); now is the embed's time.
func MissedEmbed(d core.EventDrops, text func(core.Msg) string, now time.Time) discord.Embed {
	names := missedEvents(d.Events)
	var total int64
	var lines []string
	title := text(msgMissedTitleShutdown())
	if len(names) > 0 {
		lines = append(lines, text(msgMissedSpan(discordfmt.Full(d.Since), discordfmt.Full(d.Last))))
	}
	for _, name := range names {
		n := d.Events[name]
		total = addCapped(total, n)
		lines = append(lines, text(msgMissedEvent(name, int(n))))
	}
	if len(names) > 0 {
		title = text(msgMissedTitle(int(total)))
	}
	if d.Discarded > 0 {
		lines = append(lines, text(msgMissedDiscarded(int(d.Discarded))))
	}
	return discord.NewEmbed().
		WithTitle(title).
		WithColor(discordfmt.ColorOrange).
		WithDescription(strings.Join(lines, "\n")).
		WithTimestamp(now)
}

// addCapped is a + b for counts (b > 0), held at the largest int64 rather than overflowing.
func addCapped(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}
