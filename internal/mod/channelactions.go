package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// What staff do to a channel (ADR 0025 §4): each action's row is running before anything changes on
// Discord and gets its result once, with a post in the mod log. Purges and the work of
// locks run on the module's queue, one at a time in a channel.

// The queue's bounds (ADR 0025 §4).
const (
	purgeWorkers = 4
	purgeItems   = 64
	purgeBytes   = 1 << 20
	purgeTimeout = 2 * time.Minute
	// maxQueued is how long a purge may wait in the queue: with a preview's life and purgeTimeout it
	// stays within ageMargin, so no picked message grows too old for a bulk delete meanwhile.
	maxQueued = 2 * time.Minute
)

// queueConfig is the queue's configuration: held by global. It pauses no route: a purge ends at its
// first failure, and holding the next ones would only age what they picked.
func queueConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: purgeWorkers, MaxItems: purgeItems, MaxBytes: purgeBytes, Timeout: purgeTimeout,
		Bookkeeping: bookkeepingTimeout, BacklogDepth: purgeItems / 2, BacklogAge: maxQueued / 2, Global: global,
	}
}

// Drain implements core.Drainer: the groups of native cases still counting are posted, and the queued
// purges, locks and saved commands run within ctx. A purge dropped keeps its row running, for the next start to end; a
// lock is taken up again by it.
func (m *Module) Drain(ctx context.Context) error {
	m.postGroupLines(ctx, true)
	saved := make(chan error, 1)
	go func() { saved <- m.savedQueue.Drain(ctx) }() // ends by ctx's deadline, the queue's cut
	err := m.queue.Drain(ctx)
	if err != nil {
		err = fmt.Errorf("channel actions: %w", err)
	}
	if serr := <-saved; serr != nil {
		err = errors.Join(err, fmt.Errorf("saved commands: %w", serr))
	}
	return err
}

// interrupt ends the purges and slowmodes an earlier run left running, which stopped before it knew
// their result, and posts each.
func (m *Module) interrupt(ctx context.Context) error {
	rows, err := interruptActions(ctx, m.db, m.guild, m.started, m.now())
	if err != nil {
		return err
	}
	for i := range rows {
		m.log.WarnContext(ctx, "channel action interrupted", slog.Int64("id", rows[i].id), slog.String("action", rows[i].action))
		m.postAction(ctx, rows[i], "")
	}
	return nil
}

// begin records a's action on p as running. An error means nothing may be done.
func (m *Module) begin(ctx context.Context, a Actor, p place, action string, d actionDetails) (channelAction, error) {
	at := placeDetails(p)
	d.Name, d.Parent, d.Private = at.Name, at.Parent, at.Private
	row := newAction(a, p.ch.ID(), action, d, m.now())
	var err error
	if row.id, err = insertAction(ctx, m.db, m.guild, row); err != nil {
		return channelAction{}, fmt.Errorf("%s in %d: %w", action, row.channel, err)
	}
	return row, nil
}

// awaitResult is what comes on result within wait, or row as it is: the work goes on without anyone waiting.
func awaitResult(ctx context.Context, row channelAction, result <-chan channelAction, wait time.Duration) channelAction {
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case row = <-result:
	case <-t.C:
	case <-ctx.Done():
	}
	return row
}

// finish records row's result, posts it and returns the row with its end. One that couldn't be ended
// stays running in the database, and the next start ends it.
func (m *Module) finish(ctx context.Context, row channelAction, moderator string) channelAction {
	at := m.now()
	row.finishedAt = &at
	if err := finishAction(ctx, m.db, row, at); err != nil {
		m.log.ErrorContext(ctx, "record channel action", slog.Int64("id", row.id), slog.String("action", row.action),
			slog.String("state", row.state), slog.Any("err", err))
	}
	m.log.InfoContext(ctx, "channel action", slog.Int64("id", row.id), slog.String("action", row.action),
		slog.Uint64("channel", uint64(row.channel)), slog.Uint64("by", uint64(row.moderator)), slog.String("state", row.state),
		slog.String("cause", row.details.Cause))
	m.postAction(ctx, row, moderator)
	return row
}

// postAction posts row's result in the mod log, in the server's language; moderator is their
// username, "" when not known.
func (m *Module) postAction(ctx context.Context, row channelAction, moderator string) {
	p := m.locales.ForServer()
	var fields []discord.EmbedField
	add := func(name, value core.Msg) {
		fields = append(fields, discord.EmbedField{Name: p.Text(name), Value: p.Text(value)})
	}
	raw := func(name core.Msg, value string) {
		fields = append(fields, discord.EmbedField{Name: p.Text(name), Value: value})
	}
	if !row.whole() {
		raw(msgLogChannel(), "<#"+row.channel.String()+">")
	}
	raw(msgLogModerator(), discordfmt.UserLine(row.moderator, moderator))
	if row.reason != "" {
		raw(msgLogReasonField(), discordfmt.Escape(row.reason))
	}
	if row.endsAt != nil {
		raw(msgLogUntil(), endsText(*row.endsAt))
	}
	if r := row.details.Purge; r != nil {
		if r.Filters.Member != 0 {
			raw(msgLogMember(), discordfmt.UserLine(r.Filters.Member, ""))
		}
		if r.Filters.Only != "" {
			add(msgLogOnly(), msgOnly(r.Filters.Only))
		}
		if r.Filters.Contains != "" {
			raw(msgLogContains(), discordfmt.Escape(r.Filters.Contains))
		}
		add(msgLogMessages(), msgLogSpan(discordfmt.Full(r.Oldest.Time()), discordfmt.Full(r.Newest.Time())))
	}
	add(msgLogResult(), row.result())
	at := row.createdAt
	e := discord.Embed{Title: p.Text(msgLogTitle(row.action)), Color: row.color(), Fields: fields, Timestamp: &at}
	if row.source == cases.SourceDashboard {
		e.Footer = &discord.EmbedFooter{Text: p.Text(msgLogDashboard())}
	}
	m.posts.Enqueue(context.WithoutCancel(ctx), m.shared.Current().Logs.Mod, logpost.Post{Embeds: []discord.Embed{e}})
}

// color is row's colour in the mod log.
func (row channelAction) color() int {
	if d := row.details.Lockdown; row.state == StateDone || d != nil && d.Failed == 0 {
		return discordfmt.ColorBlue
	}
	return discordfmt.ColorOrange
}

// result is what came of row, in the mod log.
func (row channelAction) result() core.Msg {
	switch row.action {
	case ActionLock, ActionUnlock, ActionLockdown, ActionLockdownEnd:
		return row.lockResult()
	}
	d := row.details
	switch {
	case row.state == StateInterrupted && !d.Unclear:
		return msgLogInterrupted()
	case row.state == StateFailed:
		return msgLogFailed(d.Cause)
	case d.Purge != nil && d.Unclear:
		return msgLogUnconfirmed(d.Purge.Deleted, d.Purge.Asked)
	case d.Purge != nil && (row.state == StatePartial || d.Purge.Deleted < d.Purge.Asked):
		return msgLogPartial(d.Purge.Deleted, d.Purge.Asked, d.Cause)
	case d.Purge != nil:
		return msgLogDeleted(d.Purge.Deleted)
	case d.Delay == nil:
		return msgLogInterrupted()
	case d.Unclear:
		return msgLogDelayUnconfirmed(seconds(*d.Delay))
	case *d.Delay == 0:
		return msgLogDelayOff()
	default:
		return msgLogDelay(seconds(*d.Delay))
	}
}

// lockResult is result for a lock or unlock, of one channel or many.
func (row channelAction) lockResult() core.Msg {
	d := row.details
	switch {
	case d.Lockdown != nil:
		return msgLogLockdown(row.action, d.Lockdown.Done, d.Lockdown.Failed)
	case d.Cause == string(causeReplaced), d.Cause == string(causeAlreadyLocked):
		return msgLogLock(d.Cause, 0)
	case row.state == StateFailed:
		return msgLogFailed(d.Cause)
	case d.EndChanged:
		return msgLogLock("end_changed", 0)
	case row.state == StatePartial:
		return msgLogLock("partly", d.Kept)
	case row.action == ActionUnlock:
		return msgLogLock("unlocked", d.Kept)
	default:
		return msgLogLock("locked", d.Kept)
	}
}

// seconds is n seconds.
func seconds(n int) time.Duration { return time.Duration(n) * time.Second }

// Why a channel action stopped, beside the member actions' causes: keys of the catalog's selects.
const (
	causeRateLimited    failCause = "rate_limited"
	causeUnknownChannel failCause = "unknown_channel"
	causeArchived       failCause = "archived"
	causeStopped        failCause = "stopped" // out of time or shutting down, between two calls
	causeBusy           failCause = "busy"    // never started
	causeLogChannel     failCause = "log_channel"
	causePins           failCause = "pins" // they couldn't be read
	causeNoAnswer       failCause = "no_answer"
	causeAlreadyLocked  failCause = "already"  // nobody a lock is for could write
	causeReplaced       failCause = "replaced" // a later lock or unlock took its place
	causeOpen           failCause = "open"     // locked by a lockdown, but someone allowed others to write in it
)

// channelCause is why Discord refused a call about a channel.
func channelCause(err error) failCause {
	f := discorderr.Classify(err)
	switch {
	case discorderr.MissingPermissions(err):
		return causePermissions
	case f.Kind == discorderr.RateLimited:
		return causeRateLimited
	case f.Code == rest.JSONErrorCodeUnknownChannel:
		return causeUnknownChannel
	case f.Code == rest.JSONErrorCodeOperationOnArchivedThread:
		return causeArchived
	default:
		return causeOther
	}
}

// auditReason is what Discord's audit log says about a channel action.
func (m *Module) auditReason(a Actor) rest.RequestOpt {
	return rest.WithReason(m.locales.ForServer().Text(logReason(a.Username, "")))
}

// channelText is a channel's ID for the audit trail.
func channelText(id snowflake.ID) string { return strconv.FormatUint(uint64(id), 10) }
