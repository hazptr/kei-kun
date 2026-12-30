package updates

import (
	"context"
	"log/slog"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// Health implements core.Reporter: how many updates are up, what keeps new ones from being posted, and the posts
// that aren't as they should be.
func (m *Module) Health(ctx context.Context) core.Health {
	var h core.Health
	if problem := m.channelProblem(); problem != nil {
		h.Add(*problem)
	}
	var all []update
	var up, drafts int64
	if err := db.Read(ctx, m.pool, func(q db.DBTX) (err error) {
		if all, err = posts(ctx, q, m.guild); err != nil {
			return err
		}
		if up, err = count(ctx, q, m.guild, StateUp); err != nil {
			return err
		}
		drafts, err = count(ctx, q, m.guild, StateDraft)
		return err
	}); err != nil {
		m.log.WarnContext(ctx, "status updates not read for health", slog.Any("err", err))
		h.Add(core.NoStatus())
		return h
	}
	h.Headline(msgHealthUp(), core.Ratio{N: up, Of: MaxUp})
	h.Figure(msgHealthDrafts(), core.Count(drafts))
	if problem := m.hintsProblem(all); problem != nil {
		h.Add(*problem)
	}
	for i := range all {
		u := &all[i]
		p := core.Problem{State: core.StateDegraded, Subject: core.Literal(u.title)}
		t := m.problem(u)
		switch {
		case t.why.ID != "":
			p.Text, p.Retry = t.why, t.again
		case u.status() == StatusNotConfirmed:
			p.Text = msgHealthNotConfirmed()
		case u.status() == StatusGone:
			p.Text = msgHealthGone()
		default:
			continue
		}
		h.Add(p)
	}
	return h
}

// channelProblem is what keeps new updates from being posted; nil for nothing, and while the server isn't cached.
func (m *Module) channelProblem() *core.Problem {
	fix := core.FixSetting(Name, keyChannel)
	id := m.settings.Current().Channel
	if id == 0 {
		return &core.Problem{State: core.StateDegraded, Text: msgChannelNone(), Fix: fix}
	}
	if !m.cached() {
		return nil
	}
	ch, ok := m.caches.Channel(id)
	if !ok {
		return &core.Problem{State: core.StateDegraded, Text: msgChannelDeleted(), Fix: fix}
	}
	if missing := m.missing(ch, Permissions); len(missing) > 0 {
		return &core.Problem{State: core.StateDegraded, Subject: core.ChannelID(id), Text: core.MsgMissingPermission(strings.Join(missing, ", "))}
	}
	return nil
}
