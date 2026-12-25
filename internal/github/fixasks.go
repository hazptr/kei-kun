package github

import (
	"context"
	"log/slog"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discorderr"
)

// Whether someone still asks (ADR 0027 §3): the messages naming an issue are read again before a reply,
// so one deleted or edited since counts for nothing, whether or not the bot saw that happen.

// stillAsked are ms with the message to reply to and whom to ping, read from Discord within sctx; one
// nobody asks about any more is settled as gone. Without any left, done is false when ch has to be tried
// again. Only a database error is returned.
func (m *Module) stillAsked(sctx, ctx context.Context, s *Settings, ch snowflake.ID, ms []dueMention) (left []dueMention, done bool, err error) {
	asks, err := listAsks(ctx, m.pool, m.guild, ch, refsOf(ms))
	if err != nil {
		return nil, false, err
	}
	gone, result, readErr := m.readAsks(sctx, s, ch, asks, ms)
	err = deleteAsks(ctx, m.pool, m.guild, ch, gone)
	if err != nil {
		return nil, false, err
	}
	switch {
	case readErr != nil:
		m.log.WarnContext(ctx, "fixed reply waits: message not read", slog.Uint64("channel", uint64(ch)), slog.Any("err", readErr))
		return nil, false, nil
	case result != "":
		return nil, true, m.recordTold(ctx, ch, ms, result, nil)
	}
	var none []dueMention
	for i := range ms {
		if ms[i].message == 0 {
			none = append(none, ms[i])
		} else {
			left = append(left, ms[i])
		}
	}
	if len(none) > 0 {
		err = m.recordTold(ctx, ch, none, FixResultGone, nil)
	}
	return left, true, err
}

// readAsks sets each of ms' message and asker, one still in the server, from asks, the newest first, reading no more of them than
// that takes, each message once. gone are the ones that don't name their issue any more. A result is why ch
// can't be told, an error one to try again.
func (m *Module) readAsks(ctx context.Context, s *Settings, ch snowflake.ID, asks []ask, ms []dueMention) (gone []ask, result FixResult, err error) {
	repos := newRefRepos(s.Repositories, nil)
	read := map[snowflake.ID]*discord.Message{}
	for i := range asks {
		a := &asks[i]
		d := &ms[slices.IndexFunc(ms, func(d dueMention) bool { return d.refKey == a.ref })]
		asker := a.asker
		if !m.inServer(asker) {
			asker = 0 // the one before may still be there
		}
		if d.message != 0 && (d.asker != 0 || asker == 0) {
			continue
		}
		if _, ok := read[a.message]; !ok {
			msg, err := m.discord.REST.GetMessage(ch, a.message, rest.WithCtx(ctx))
			switch {
			case err == nil:
				read[a.message] = msg
			case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownMessage:
				read[a.message] = nil
			default:
				result, err = m.readResult(ctx, ch, err)
				return gone, result, err
			}
		}
		if !a.stands(read[a.message], repos, m.formerNames()) {
			gone = append(gone, *a)
			continue
		}
		if d.message == 0 {
			d.message = a.message
		}
		if asker != 0 {
			d.asker, d.askedAt = asker, a.at
		}
	}
	return gone, "", nil
}

// stands reports whether msg, a's message as it is now (nil: deleted), still names its issue. Only an edit
// can have dropped it; the text isn't read otherwise, since what a short reference means can have changed
// with the settings.
func (a *ask) stands(msg *discord.Message, repos refRepos, names map[string]string) bool {
	if msg == nil {
		return false
	}
	return a.hint || msg.EditedTimestamp == nil || slices.Contains(mentionedIssues(msg.Content, repos, names), a.ref)
}
