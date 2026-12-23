package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// The work of the channels' locks (ADR 0025 §7). The feeder hands each lock that is due to the
// module's queue; the queue's item looks at the lock and the channel as they are and makes what is
// missing, so one that stopped anywhere is taken up by the next.

const (
	// lockItems is how many locks wait in the queue at most, so purges find room.
	lockItems = 16
	// lockBytes is an item's estimated size.
	lockBytes = 1 << 10
	// unsureFor is how long a change without an answer may still be carried out by Discord. A channel
	// that looks done meanwhile is looked at once more after it.
	unsureFor = time.Minute
	// maxLocks is how many locks a page reads.
	maxLocks = 500
)

// lockLoop feeds the queue: at start, at a signal and every lookEvery.
func (m *Module) lockLoop(ctx context.Context) error {
	doubted := false
	for ctx.Err() == nil {
		wait := lookEvery
		var err error
		switch {
		case !m.knowsServer():
			wait = identityWait
		case !doubted:
			err = doubtLocks(ctx, m.db, m.guild, m.now().Add(unsureFor))
			doubted, wait = err == nil, 0
		default:
			err = m.feedLocks(ctx)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil //nolint:nilerr // a stop, not a failure
			}
			return err
		}
		if wait == 0 {
			continue
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-m.locking.woken:
		case <-t.C:
		}
		t.Stop()
	}
	return nil
}

// knowsServer reports whether the bot knows itself and the server's roles, there from READY on: a
// lock planned without them would take writing from staff.
func (m *Module) knowsServer() bool {
	_, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	return err == nil
}

// feedLocks ends the locks whose time has come and queues the work that is due.
func (m *Module) feedLocks(ctx context.Context) error {
	if err := m.endLocks(ctx); err != nil {
		return err
	}
	busy := m.locking.taken()
	if len(busy) >= lockItems {
		return nil
	}
	due, err := dueLocks(ctx, m.db, m.guild, busy, lockItems-len(busy), m.now())
	if err != nil {
		return err
	}
	for _, channel := range due {
		m.locking.take(channel)
		m.queue.Enqueue(ctx, actionq.Item{
			Key: channel, Name: ActionLock, Size: lockBytes,
			Run: func(ctx context.Context) error {
				err := m.lockItem(ctx, channel)
				if err == nil { // else its row may be as it was: the next minute, not at once
					m.locking.signal()
				}
				return err
			},
			// A full queue: the lock stays due.
			Drop: func() int { m.locking.free(channel); return 1 },
		})
	}
	return nil
}

// endLocks has the locks whose time has come taken back, those not made yet too, and a lockdown's;
// before that it takes note of what the work on a lockdown came to.
func (m *Module) endLocks(ctx context.Context) error {
	if err := m.tendLockdowns(ctx); err != nil {
		return err
	}
	replaced, err := endDueLocks(ctx, m.db, m.guild, m.self.ID(), m.now())
	if err != nil {
		return err
	}
	for i := range replaced {
		m.settled(ctx, replaced[i])
	}
	return nil
}

// lockItem is workLock, with channel free again after it even if it panics.
func (m *Module) lockItem(ctx context.Context, channel snowflake.ID) error {
	defer m.locking.free(channel)
	return m.workLock(ctx, channel)
}

// lockResult is what an attempt on a lock found or did.
type lockResult struct {
	kind discord.ChannelType
	kept int // the permissions someone else changed
	// open: others than staff can still write in the channel, locked, by what someone else allowed.
	open bool
	// none is why there is nothing to lock or to take back: the lock ends; "" when there is.
	none failCause
	// silent: the channel was never locked, so it isn't told either.
	silent bool
}

// workLock makes l's changes, or takes them back, and records what came of it. An error is one that
// couldn't be recorded.
func (m *Module) workLock(ctx context.Context, channel snowflake.ID) error {
	l, ok, err := getLock(ctx, m.db, m.guild, channel)
	if err != nil || !ok || l.state == lockActive {
		return err
	}
	if l.relocked && l.forLockdown() { // Discord's audit log names who started it, not who locked the channel first
		var down channelAction
		if down, ok, err = getAction(ctx, m.db, m.guild, l.lockdown); err != nil {
			return err
		}
		if ok {
			l.asked = &down
		}
	}
	// Before the channel is read: what the read finds is final only then.
	unsure := m.now().Before(l.unsure)
	res, err := m.changeChannel(ctx, &l)
	stopped := err != nil && errors.Is(ctx.Err(), context.Canceled)
	ctx, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	if err != nil {
		err = m.lockFailed(ctx, l, err, stopped)
	} else {
		err = m.lockWorked(ctx, l, res, unsure)
	}
	if errors.Is(err, errLockChanged) { // the next item does what is asked for now
		return nil
	}
	return err
}

// lockWorked records an attempt that found or made l's channel as it should be; unsure when that may
// not last.
func (m *Module) lockWorked(ctx context.Context, l channelLock, res lockResult, unsure bool) error {
	switch {
	case res.none != "":
		return m.endLock(ctx, l, lockEnded, StateFailed, res)
	case unsure:
		return delayLock(ctx, m.db, l)
	case l.state == lockLifting:
		return m.endLock(ctx, l, lockEnded, StateDone, res)
	case res.open:
		return m.endLock(ctx, l, lockActive, StatePartial, res)
	default:
		return m.endLock(ctx, l, lockActive, StateDone, res)
	}
}

// lockFailed records an attempt that failed. Only a refusal gives the lock up, so a rate limit in a
// raid doesn't open the channel; anything else, and a failed lift, is tried again. A lock that was
// active before stays that, as far as it goes.
func (m *Module) lockFailed(ctx context.Context, l channelLock, cause error, stopped bool) error {
	switch {
	case errors.Is(cause, errLockChanged): // unlocked before its plan was stored
		return cause
	case l.state == lockApplying && lockRefused(cause):
		m.log.WarnContext(ctx, "lock refused", slog.Uint64("channel", uint64(l.channel)), slog.Any("err", cause))
		to := lockLifting
		if l.again() {
			to = lockActive
		}
		return m.endLock(ctx, l, to, StateFailed, lockResult{none: lockCause(cause)})
	default:
		return m.retryLock(ctx, l, cause, stopped)
	}
}

// changeError is a change Discord was sent that failed: without a clear answer it may still be made.
type changeError struct{ err error }

func (e *changeError) Error() string { return e.err.Error() }
func (e *changeError) Unwrap() error { return e.err }

// errNotTaken is a change Discord confirmed and doesn't show.
var errNotTaken = errors.New("channel doesn't show the change")

// changeChannel does l's work on Discord, planning it first when it is new; it sets l.plan.
func (m *Module) changeChannel(ctx context.Context, l *channelLock) (lockResult, error) {
	if l.plan == nil && l.state == lockLifting { // unlocked before anything was changed
		return lockResult{silent: true}, nil
	}
	ch, err := m.readChannel(ctx, l.channel)
	if discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownChannel {
		return lockResult{none: causeUnknownChannel}, nil
	}
	if err != nil {
		return lockResult{}, err
	}
	res := lockResult{kind: ch.Type()}
	if l.plan == nil || l.again() && !l.plan.Thread {
		if res.none, err = m.storePlan(ctx, l, ch); err != nil || res.none != "" {
			return res, err
		}
	}
	if l.plan.Thread {
		err = m.changeThread(ctx, ch, *l)
	} else {
		res.kept, res.open, err = m.changeOverwrites(ctx, ch, *l)
	}
	if discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownChannel {
		return lockResult{none: causeUnknownChannel}, nil
	}
	return res, err
}

// storePlan plans l, or a lock made again, from ch and stores that, before anything is changed; none is
// why there is nothing to lock.
func (m *Module) storePlan(ctx context.Context, l *channelLock, ch discord.GuildChannel) (none failCause, err error) {
	plan, nothing, err := m.planLock(ch, l.plan)
	switch {
	case err != nil:
		return "", err
	case nothing:
		return causeAlreadyLocked, nil
	case archived(ch):
		return causeArchived, nil
	}
	if err := setLockPlan(ctx, m.db, *l, plan); err != nil {
		return "", err
	}
	l.plan = &plan
	return "", nil
}

// readChannel is the channel as Discord has it now, not as the cache does.
func (m *Module) readChannel(ctx context.Context, id snowflake.ID) (discord.GuildChannel, error) {
	c, err := m.rest.GetChannel(id, rest.WithCtx(ctx))
	if err != nil {
		return nil, fmt.Errorf("read channel %d: %w", id, err)
	}
	ch, ok := c.(discord.GuildChannel)
	if !ok || ch.GuildID() != m.guild {
		return nil, fmt.Errorf("channel %d is no server channel", id)
	}
	return ch, nil
}

// planLock is what locking ch changes, or closing it once more when was locked it; nil when none did.
// nothing: there is nothing to lock. A plan made again may be empty without that, when all that is
// open was allowed since.
func (m *Module) planLock(ch discord.GuildChannel, was *lockPlan) (plan lockPlan, nothing bool, err error) {
	if th, ok := ch.(discord.GuildThread); ok {
		return lockPlan{Thread: !th.ThreadMetadata.Locked}, th.ThreadMetadata.Locked, nil
	}
	s, err := m.lockScene(ch)
	if err != nil {
		return lockPlan{}, false, err
	}
	if was != nil {
		plan = s.again(*was)
		return plan, plan.empty() && s.open() == 0, nil
	}
	plan = s.plan()
	return plan, plan.empty(), nil
}

// lockScene is ch and the server's roles as they are now.
func (m *Module) lockScene(ch discord.GuildChannel) (lockScene, error) {
	s, err := m.serverScene()
	s.overwrites = overwritesOf(ch)
	return s, err
}

// serverScene is lockScene without a channel.
func (m *Module) serverScene() (lockScene, error) {
	bot, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if err != nil {
		return lockScene{}, fmt.Errorf("bot: %w", err)
	}
	s := lockScene{
		everyone: m.guild, bot: m.self.ID(), botRoles: bot.RoleIDs, exempt: m.access.Roles(ScopeLockExempt),
		roles: map[snowflake.ID]discord.Role{},
	}
	for r := range m.caches.Roles(m.guild) {
		s.roles[r.ID] = r
	}
	return s, nil
}

// changeThread sets the thread's locked flag, or takes it off, opening one archived meanwhile, which
// Discord changes no other way. One someone else unlocked stays as it is.
func (m *Module) changeThread(ctx context.Context, ch discord.GuildChannel, l channelLock) error {
	th, ok := ch.(discord.GuildThread)
	if !ok {
		return fmt.Errorf("channel %d is no thread", ch.ID())
	}
	lock := l.state == lockApplying
	if th.ThreadMetadata.Locked == lock {
		return nil
	}
	update := discord.GuildThreadUpdate{Locked: &lock}
	if th.ThreadMetadata.Archived {
		if lock {
			return errThreadArchived
		}
		open := false
		update.Archived = &open
	}
	if _, err := m.rest.UpdateChannel(l.channel, update, rest.WithCtx(ctx), m.lockReason(l)); err != nil {
		return &changeError{err}
	}
	return nil
}

// errThreadArchived is Discord's own refusal to lock an archived thread, without asking.
var errThreadArchived = errors.New("thread archived")

// lockRefused reports whether err is a definite no, which trying again won't change.
func lockRefused(err error) bool {
	return errors.Is(err, errThreadArchived) || discorderr.Classify(err).Kind == discorderr.Refused
}

// lockCause is why the work on a lock failed.
func lockCause(err error) failCause {
	switch {
	case errors.Is(err, errThreadArchived):
		return causeArchived
	case !discorderr.Classify(err).Definite():
		return causeNoAnswer
	default:
		return channelCause(err)
	}
}

// changeOverwrites makes l's changes one by one, reading the channel again before each: what someone
// else changed in the same overwrite is sent back as it is, but for an edit in the time between that
// read and the write. A last read finds nothing left to do; kept is how many permissions stay as
// someone else set them, open whether others than staff can write in the channel, locked, all the same.
func (m *Module) changeOverwrites(ctx context.Context, ch discord.GuildChannel, l channelLock) (kept int, open bool, err error) {
	plan, lift := *l.plan, l.state == lockLifting
	wrote := map[int]bool{}
	for {
		w, more, kept := plan.next(overwritesOf(ch), lift)
		if !more && lift {
			return kept, false, nil
		}
		if !more {
			s, err := m.lockScene(ch)
			return kept, s.open() != 0, err
		}
		if wrote[w.index] {
			return 0, false, &changeError{errNotTaken}
		}
		wrote[w.index] = true
		err := m.writeOverwrite(ctx, l, w)
		if discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownRole {
			plan = plan.without(w.index) // deleted since: nobody has it
			clear(wrote)
		} else if err != nil && discorderr.Classify(err).Code != rest.JSONErrorCodeUnknownPermissionOverwrite {
			return 0, false, &changeError{err}
		}
		if ch, err = m.readChannel(ctx, l.channel); err != nil {
			return 0, false, err
		}
	}
}

// writeOverwrite is one change on Discord.
func (m *Module) writeOverwrite(ctx context.Context, l channelLock, w overwriteWrite) error {
	opts := []rest.RequestOpt{rest.WithCtx(ctx), m.lockReason(l)}
	if w.remove {
		return m.rest.DeletePermissionOverwrite(l.channel, w.key.id, opts...) //nolint:wrapcheck // one call's error, to classify
	}
	var update discord.PermissionOverwriteUpdate = discord.RolePermissionOverwriteUpdate{Allow: &w.to.Allow, Deny: &w.to.Deny}
	if w.key.member {
		update = discord.MemberPermissionOverwriteUpdate{Allow: &w.to.Allow, Deny: &w.to.Deny}
	}
	return m.rest.UpdatePermissionOverwrite(l.channel, w.key.id, update, opts...) //nolint:wrapcheck // as above
}

// lockReason is what Discord's audit log says about l's changes.
func (m *Module) lockReason(l channelLock) rest.RequestOpt {
	msg := msgLockEndedReason()
	a := l.action
	if l.asked != nil {
		a = *l.asked
	}
	if a.source != cases.SourceExpiry {
		who := m.username(a.moderator)
		if who == "" {
			who = a.moderator.String()
		}
		msg = logReason(who, a.reason)
	}
	return rest.WithReason(discordfmt.Truncate(m.locales.ForServer().Text(msg), maxAuditReason))
}

// endLock turns l to to, its work being over, and ends the action it is for, if that isn't over
// already: state, with what res found. A lockdown isn't over with one of its locks: why it couldn't
// lock the channel, or left it open, is noted on the lock.
func (m *Module) endLock(ctx context.Context, l channelLock, to, state string, res lockResult) error {
	var (
		row   channelAction
		ends  *time.Time
		ended bool // the action, by this
	)
	failure := failCause("")
	switch {
	case !l.forLockdown():
	case res.open:
		failure = causeOpen
	case to != lockEnded:
		failure = res.none
	}
	if err := pgx.BeginFunc(ctx, m.db, func(tx pgx.Tx) error {
		id, at, err := setLockState(ctx, tx, l, to, failure, m.now())
		if err != nil {
			return err
		}
		ends = at
		var ok bool
		if row, ok, err = getAction(ctx, tx, m.guild, id); err != nil || !ok || row.state != StateRunning || row.whole() {
			return err
		}
		done := m.now()
		row.state, row.details.Kept, row.details.Cause, row.finishedAt = state, res.kept, string(res.none), &done
		ended = true
		return finishAction(ctx, tx, row, done)
	}); err != nil {
		return fmt.Errorf("end %s of channel %d: %w", l.state, l.channel, err)
	}
	if !ended {
		return nil
	}
	m.log.InfoContext(ctx, "channel action", slog.Int64("id", row.id), slog.String("action", row.action),
		slog.Uint64("channel", uint64(row.channel)), slog.Uint64("by", uint64(row.moderator)), slog.String("state", row.state),
		slog.String("cause", row.details.Cause))
	m.settled(ctx, row)
	if res.none != "" || res.silent || res.open {
		return nil
	}
	if to == lockActive {
		m.notice(ctx, res.kind, l.channel, lockedNotice(ends))
	} else {
		m.notice(ctx, res.kind, l.channel, msgNoticeUnlocked())
	}
	return nil
}

// settled tells row's end to who waits for it, and the mod log.
func (m *Module) settled(ctx context.Context, row channelAction) {
	m.locking.tell(row)
	m.postAction(ctx, row, m.username(row.moderator))
}

// retryLock records an attempt that failed with cause and when the next comes, tells who waits for
// it, and says so in the mod log at the failingAfter-th in a row; for a lockdown, or its end, once for
// all its channels.
func (m *Module) retryLock(ctx context.Context, l channelLock, cause error, stopped bool) error {
	var end time.Time
	if l.endsAt != nil {
		end = *l.endsAt
	}
	f := lockFailure{cause: lockCause(cause), retryAt: retryAt(m.now(), l.attempts, end), stopped: stopped}
	if sent := (*changeError)(nil); errors.As(cause, &sent) && f.cause == causeNoAnswer {
		f.unsure = m.now().Add(unsureFor)
	}
	m.log.WarnContext(ctx, "work on channel lock failed", slog.Uint64("channel", uint64(l.channel)), slog.String("state", l.state),
		slog.Int("attempt", l.attempts+1), slog.Any("err", cause))
	var n int
	if err := pgx.BeginFunc(ctx, m.db, func(tx pgx.Tx) (err error) {
		n, err = setLockFailed(ctx, tx, l, f)
		return err
	}); err != nil {
		return fmt.Errorf("%s of channel %d: %w", l.state, l.channel, err)
	}
	if n == failingAfter {
		if err := m.tellFailing(ctx, l, f.cause); err != nil {
			return err
		}
	}
	if !stopped && l.action.state == StateRunning {
		row := l.action
		row.details.Cause = string(f.cause)
		m.locking.tell(row)
	}
	return nil
}

// tellFailing says in the mod log that l's work keeps failing for cause; for a lockdown, or its end,
// once, with how many of its channels fail.
func (m *Module) tellFailing(ctx context.Context, l channelLock, cause failCause) error {
	work, n := lockWork(l.state), int64(1)
	if l.byLockdown() || l.forLockdown() {
		of := l.action.id
		if !l.byLockdown() {
			of = l.lockdown
		}
		first, err := markFailing(ctx, m.db, of)
		if err != nil || !first {
			return err
		}
		if n, err = countFailing(ctx, m.db, l); err != nil {
			return err
		}
	}
	if n > 1 {
		m.postLine(ctx, msgLogLockdownFailing(work, int(n), string(cause)))
	} else {
		m.postLine(ctx, msgLogLockFailing(work, "<#"+l.channel.String()+">", string(cause)))
	}
	return nil
}

// lockWork is the action whose work a lock in state is.
func lockWork(state string) string {
	if state == lockApplying {
		return ActionLock
	}
	return ActionUnlock
}

// lockedNotice is what a locked channel is told, with its end if it has one.
func lockedNotice(ends *time.Time) core.Msg {
	if ends == nil {
		return msgNoticeLocked()
	}
	return msgNoticeLockedUntil(discordfmt.Full(*ends))
}

// notice posts msg in a channel of type kind. A forum has no messages of its own. One that fails is
// lost: the lock stands without it.
func (m *Module) notice(ctx context.Context, kind discord.ChannelType, channel snowflake.ID, msg core.Msg) {
	if kind == discord.ChannelTypeGuildForum || kind == discord.ChannelTypeGuildMedia {
		return
	}
	ctx, cancel := bookkeeping(ctx)
	defer cancel()
	mc := discord.NewMessageCreate().WithContent(m.locales.ForServer().Text(msg)).WithAllowedMentions(&discord.AllowedMentions{})
	if _, err := m.rest.CreateMessage(channel, mc, rest.WithCtx(ctx)); err != nil {
		m.log.WarnContext(ctx, "post lock notice", slog.Uint64("channel", uint64(channel)), slog.Any("err", err))
	}
}

// lockHealth adds how many channels are locked to h, those a lockdown couldn't lock, and those that
// making or taking back their lock keeps failing for.
func (m *Module) lockHealth(ctx context.Context, h *core.Health) {
	all, failing, err := countLocks(ctx, m.db, m.guild)
	var (
		down   *channelAction
		failed []lockdownFailure
	)
	if err == nil {
		down, err = m.lockdown(ctx, m.db)
	}
	if err == nil && down != nil {
		failed, err = lockdownFailures(ctx, m.db, down.id)
	}
	if err != nil {
		m.log.WarnContext(ctx, "channel locks not counted", slog.Any("err", err))
		if len(h.Problems) == 0 { // else the temporary bans said so
			h.Add(core.NoStatus())
		}
		return
	}
	if down != nil {
		h.Headline(msgHealthLockdown(), core.Count(int64(down.details.Lockdown.Channels)))
	}
	if all > 0 {
		h.Headline(msgHealthLocks(), core.Count(all))
	}
	if len(failed) != 0 {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthLockdownFailed(len(failed))})
	}
	for _, f := range failing {
		text := msgHealthUnlockFailing(f.n, string(f.cause))
		if f.state == lockApplying {
			text = msgHealthLockFailing(f.n, string(f.cause))
		}
		h.Add(core.Problem{State: core.StateDegraded, Text: text})
	}
}
