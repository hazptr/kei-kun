package mod

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/mod/internal/queries"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Lockdown (ADR 0025 §10).

// getLockdown answers GET /lockdown. The numbers are everyone's, the names of the channels that failed
// those of who sees them.
func (m *Module) getLockdown(r *http.Request) (LockdownStatus, error) {
	var (
		ctx      = r.Context()
		out      LockdownStatus
		down     *channelAction
		n        queries.CountLockdownRow
		failures []lockdownFailure
	)
	if err := m.section.Read(ctx, func(q db.DBTX) error {
		rows, err := runningLockdowns(ctx, q, m.guild)
		if err != nil {
			return err
		}
		for i := range rows {
			if rows[i].action == ActionLockdown {
				down = &rows[i]
				continue
			}
			if n, err = countLockdown(ctx, q, rows[i].details.Lockdown.Of, rows[i].id); err != nil {
				return err
			}
			out.Unlocking += int(n.Lifting)
		}
		if down == nil {
			return nil
		}
		if n, err = countLockdown(ctx, q, down.id, down.id); err != nil {
			return err
		}
		failures, err = lockdownFailures(ctx, q, down.id)
		return err
	}); err != nil {
		return LockdownStatus{}, fmt.Errorf("lockdown: %w", err)
	}
	if down == nil {
		out.People = m.names(ctx, nil)
		return out, nil
	}
	l := &Lockdown{
		ID:          strconv.FormatInt(down.id, 10),
		ModeratorID: down.moderator, Reason: down.reason, StartedAt: down.createdAt, EndsAt: down.endsAt,
		Channels: down.details.Lockdown.Channels, Locked: int(n.Active), Locking: int(n.Applying), Failed: []LockdownFailure{},
	}
	vis := m.visibilityOf(webapi.ViewerOf(r).Member)
	for _, f := range failures {
		ch, ok := m.channel(f.channel)
		if !ok || !vis.shows(f.channel, 0, false) {
			l.HiddenFailed++
			continue
		}
		l.Failed = append(l.Failed, LockdownFailure{ChannelID: f.channel, ChannelName: ch.Name(), Type: int(ch.Type()), Cause: f.cause})
	}
	out.Lockdown, out.People = l, m.names(ctx, []snowflake.ID{down.moderator})
	return out, nil
}

// previewLockdownRoute answers POST /lockdown/preview.
func (m *Module) previewLockdownRoute(r *http.Request, _ NoOptions) (LockdownPreview, error) {
	a, err := viewerActor(r)
	if err != nil {
		return LockdownPreview{}, err
	}
	s, refusal, err := m.previewLockdown(r.Context())
	if failure := m.notTried(r, ActionLockdown, refusal, err); failure != nil {
		return LockdownPreview{}, failure
	}
	return LockdownPreview{
		Count: s.count(), Held: s.already, Lacking: len(s.lacking), Silenced: m.silences(a.Member), Version: s.version(),
	}, nil
}

// startLockdownRoute answers POST /lockdown.
func (m *Module) startLockdownRoute(r *http.Request, req StartLockdown) (ChannelAction, error) {
	a, err := viewerActor(r)
	if err != nil {
		return ChannelAction{}, err
	}
	length, reason, refusal := lockTerms(req.For, req.Reason)
	out, err := m.carryOut(r, ActionLockdown, m.startLockdown(a, lockdownAsk{length: length, reason: reason, version: req.Version}), refusal, nil)
	if errors.Is(err, errLockdownChanged) {
		return ChannelAction{}, &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict}
	}
	if err != nil {
		return ChannelAction{}, err
	}
	return m.wireAction(out.Row), nil
}

// endLockdownRoute answers POST /lockdown/end.
func (m *Module) endLockdownRoute(r *http.Request, req EndLockdown) (ChannelAction, error) {
	a, err := viewerActor(r)
	if err != nil {
		return ChannelAction{}, err
	}
	id := int64(noLockdown)
	if req.ID != "" {
		if id, err = strconv.ParseInt(req.ID, 10, 64); err != nil || id <= 0 {
			return ChannelAction{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
		}
	}
	out, err := m.carryOut(r, ActionLockdownEnd, m.stopLockdown(a, id), core.Msg{}, nil)
	if errors.Is(err, errOtherLockdown) {
		return ChannelAction{}, &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict}
	}
	if err != nil {
		return ChannelAction{}, err
	}
	return m.wireAction(out.Row), nil
}
