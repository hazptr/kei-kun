package mod

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
)

// Locking and unlocking a channel (ADR 0025 §7): the command's or route's side. It only records what
// is asked for; the work on Discord is lockwork.go's, so that whatever stops it is taken up again.

const (
	// minLock and maxLock bound how long a lock with an end is for.
	minLock = time.Minute
	maxLock = 28 * duration.Day
	// lockTries is how often a command reads the lock again that something else changed meanwhile.
	lockTries = 5
)

// prepareLock checks locking p for forText, as written ("" until it is unlocked). Run records it, has
// the feeder do it and waits a while for the result; one still being made only gets another end.
func (m *Module) prepareLock(a Actor, p place, forText, reason string) (Prepared, core.Msg, error) {
	r := lockKindRefusal(p)
	if archived(p.ch) {
		r = msgSlowmodeArchived()
	}
	if refused(r) {
		return Prepared{}, r, nil
	}
	r, err := m.lockPlaceRefusal(a, p)
	if err != nil || refused(r) {
		return Prepared{}, r, err
	}
	length, reason, r := lockTerms(forText, reason)
	if refused(r) {
		return Prepared{}, r, nil
	}
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) {
		row := newAction(a, p.ch.ID(), ActionLock, placeDetails(p), m.now())
		row.reason = reason
		if length != 0 {
			end := row.createdAt.Add(length)
			row.endsAt = &end
		}
		return m.runLockAction(ctx, row, m.askLock)
	}}, core.Msg{}, nil
}

// lockTerms are how long a lock or lockdown is for (0: until it is ended) and why, as typed, or why
// they can't be.
func lockTerms(forText, reason string) (length time.Duration, why string, refusal core.Msg) {
	if forText = strings.TrimSpace(forText); forText != "" {
		var err error
		if length, err = duration.Parse(forText); err != nil || length < minLock || length > maxLock {
			return 0, "", msgLockRange(minLock, maxLock)
		}
	}
	why = strings.TrimSpace(reason)
	return length, why, textRefusal(why, core.Msg{}, msgReasonLong(cases.MaxReason)) // empty is none
}

// prepareUnlock checks unlocking p. Run is prepareLock's, but for a channel the bot didn't lock, which
// is its refusal.
func (m *Module) prepareUnlock(a Actor, p place) (Prepared, core.Msg, error) {
	if r := lockKindRefusal(p); refused(r) {
		return Prepared{}, r, nil
	}
	if r, err := m.lockPlaceRefusal(a, p); err != nil || refused(r) {
		return Prepared{}, r, err
	}
	return m.unlockOf(a, p.ch.ID(), placeDetails(p)), core.Msg{}, nil
}

// unlockOf is a's unlocking of channel, whose checks passed; d is what is known of it now.
func (m *Module) unlockOf(a Actor, channel snowflake.ID, d actionDetails) Prepared {
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) {
		return m.runLockAction(ctx, newAction(a, channel, ActionUnlock, d, m.now()), m.askUnlock)
	}}
}

// lockKindRefusal is why nobody can lock p: it is of a kind nobody writes in.
func lockKindRefusal(p place) core.Msg {
	switch p.ch.Type() {
	case discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildForum, discord.ChannelTypeGuildMedia,
		discord.ChannelTypeGuildVoice, discord.ChannelTypeGuildStageVoice,
		discord.ChannelTypeGuildNewsThread, discord.ChannelTypeGuildPublicThread, discord.ChannelTypeGuildPrivateThread:
		return core.Msg{}
	default:
		return msgLockNoneHere()
	}
}

// lockPermission is what locking p takes of a moderator, slowmodePermission's.
func lockPermission(p place) discord.Permissions { return slowmodePermission(p) }

// lockPlaceRefusal is why a or the bot can't lock or unlock p. In a channel the bot needs Manage
// Roles, and must hold itself what it sets there, server-wide or in the channel.
func (m *Module) lockPlaceRefusal(a Actor, p place) (core.Msg, error) {
	if core.IsThread(p.ch.Type()) {
		return m.placeRefusal(a, p, lockPermission(p), discord.PermissionManageThreads)
	}
	if missing := m.actorLacks(a.Member, p, lockPermission(p)); missing != 0 {
		return msgMissingHere(permissionList(missing)), nil
	}
	missing, err := m.botLacksToLock(p)
	if err != nil || missing == 0 {
		return core.Msg{}, err
	}
	return msgBotLacksHere(permissionList(missing)), nil
}

// botLacksToLock are the permissions the bot lacks to lock p, which is no thread.
func (m *Module) botLacksToLock(p place) (discord.Permissions, error) {
	if missing, err := m.botLacks(p, discord.PermissionManageRoles); err != nil || missing != 0 {
		return missing, err
	}
	here, err := m.botLacks(p, lockPermissions)
	if err != nil {
		return 0, err
	}
	bot, err := core.EffectivePermissions(m.caches, m.guild, m.self.ID())
	if err != nil {
		return 0, fmt.Errorf("bot: %w", err)
	}
	return here & lockPermissions &^ bot, nil
}

// newAction is a's action on a channel, not recorded yet.
func newAction(a Actor, channel snowflake.ID, action string, d actionDetails, at time.Time) channelAction {
	return channelAction{
		channel: channel, action: action, moderator: a.Member.UserID, source: a.Via, state: StateRunning, details: d, createdAt: at,
	}
}

// placeDetails are p's name and, for a thread, who can see it.
func placeDetails(p place) actionDetails {
	d := actionDetails{Name: p.ch.Name()}
	if p.perms.ID() != p.ch.ID() {
		d.Parent, d.Private = p.perms.ID(), p.private()
	}
	return d
}

// lockAsked is what recording a lock or unlock came to.
type lockAsked struct {
	row      channelAction
	refusal  core.Msg
	over     bool           // nothing is left to do on Discord
	endMoved bool           // an active lock has another end now
	replaced *channelAction // the action the row took the place of
	wait     <-chan channelAction
}

// askFunc records row, in one transaction; errLockChanged when the lock it read had changed.
type askFunc func(ctx context.Context, tx pgx.Tx, row channelAction) (lockAsked, error)

// runLockAction records row through ask, wakes the feeder and waits dashboardWait for the result: with
// none by then the work goes on, and the answer is that it is queued.
func (m *Module) runLockAction(ctx context.Context, row channelAction, ask askFunc) (Outcome, core.Msg, error) {
	asked, err := m.recordLock(ctx, row, ask)
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	if asked.replaced != nil {
		m.settled(ctx, *asked.replaced)
	}
	if !asked.over {
		m.locking.signal()
	}
	if refused(asked.refusal) {
		return Outcome{}, asked.refusal, nil
	}
	if asked.over {
		m.postAction(ctx, asked.row, m.username(asked.row.moderator))
		return lockOutcome(asked.row), core.Msg{}, nil
	}
	defer m.locking.forget(asked.row.id)
	wait := time.NewTimer(cmp.Or(m.purgeWait, dashboardWait))
	defer wait.Stop()
	select {
	case asked.row = <-asked.wait:
	case <-wait.C:
	case <-ctx.Done():
	}
	out := lockOutcome(asked.row)
	cause := asked.row.details.Cause
	ended := cause == string(causeUnknownChannel) || cause == string(causeAlreadyLocked)
	if asked.endMoved && asked.row.state == StateFailed && !ended {
		out.Msg = msgLockFailedEnd(cause, lockUntil(asked.row.endsAt))
	}
	return out, core.Msg{}, nil
}

// recordLock is ask in a transaction, once more while the lock it reads is changed by another.
func (m *Module) recordLock(ctx context.Context, row channelAction, ask askFunc) (lockAsked, error) {
	var err error
	for range lockTries {
		var asked lockAsked
		err = pgx.BeginFunc(ctx, m.db, func(tx pgx.Tx) (err error) {
			asked, err = ask(ctx, tx, row)
			return err
		})
		if err == nil {
			return asked, nil
		}
		m.locking.forget(asked.row.id)
		if !errors.Is(err, errLockChanged) {
			break
		}
	}
	return lockAsked{}, fmt.Errorf("%s channel %d: %w", row.action, row.channel, err)
}

// begun records row as running, with someone waiting for its result.
func (m *Module) begun(ctx context.Context, tx pgx.Tx, row channelAction) (lockAsked, error) {
	var err error
	if row.id, err = insertAction(ctx, tx, m.guild, row); err != nil {
		return lockAsked{}, err
	}
	return lockAsked{row: row, wait: m.locking.await(row.id)}, nil
}

// askLock is /lock: a new lock, one active or being lifted made again with its plan, or another end
// for one being made.
func (m *Module) askLock(ctx context.Context, tx pgx.Tx, row channelAction) (lockAsked, error) {
	l, ok, err := getLock(ctx, tx, m.guild, row.channel)
	if err != nil {
		return lockAsked{}, err
	}
	if ok && l.lockdown != 0 && l.state != lockLifting {
		return lockAsked{refusal: msgLockLockdown(), over: true}, nil
	}
	if ok && l.state == lockApplying {
		return m.askLockEnd(ctx, tx, l, row)
	}
	row.details.Again = ok && l.state == lockActive
	asked, err := m.begun(ctx, tx, row)
	if err != nil {
		return asked, err
	}
	if !ok {
		return asked, insertLock(ctx, tx, m.guild, asked.row, row.createdAt)
	}
	err = relock(ctx, tx, l, asked.row, row.createdAt)
	if err != nil {
		return asked, err
	}
	asked.endMoved = row.details.Again && !sameEnd(l.endsAt, row.endsAt)
	asked.replaced, err = replaced(ctx, tx, l, row.createdAt)
	return asked, err
}

// sameEnd reports whether two ends of a lock, nil for none, are the same.
func sameEnd(a, b *time.Time) bool {
	return a == b || a != nil && b != nil && a.Equal(*b)
}

// lockUntil is a lock's end for msgLockFailedEnd.
func lockUntil(end *time.Time) string {
	if end == nil {
		return "none"
	}
	return discordfmt.Full(*end)
}

// askLockEnd gives l, being made, row's end. That changes nothing on Discord, so the row is done at
// once and l's work stays the one's that asked for it.
func (m *Module) askLockEnd(ctx context.Context, tx pgx.Tx, l channelLock, row channelAction) (lockAsked, error) {
	if err := moveLockEnd(ctx, tx, l, row); err != nil {
		return lockAsked{}, err
	}
	var err error
	if row.id, err = insertAction(ctx, tx, m.guild, row); err != nil {
		return lockAsked{}, err
	}
	at := row.createdAt
	row.state, row.details.EndChanged, row.finishedAt = StateDone, true, &at
	return lockAsked{row: row, over: true}, finishAction(ctx, tx, row, at)
}

// askUnlock is /unlock. One under way is only tried again now.
func (m *Module) askUnlock(ctx context.Context, tx pgx.Tx, row channelAction) (lockAsked, error) {
	l, ok, err := getLock(ctx, tx, m.guild, row.channel)
	switch {
	case err != nil:
		return lockAsked{}, err
	case !ok:
		return lockAsked{refusal: msgUnlockNone(), over: true}, nil
	case l.state == lockLifting:
		return lockAsked{refusal: msgUnlockRunning()}, retryUnlock(ctx, tx, l, row.createdAt)
	}
	if d := l.action.details; !l.byLockdown() { // else its action is about no channel
		row.details = actionDetails{Name: d.Name, Parent: d.Parent, Private: d.Private}
	}
	asked, err := m.begun(ctx, tx, row)
	if err != nil {
		return asked, err
	}
	err = unlock(ctx, tx, l, asked.row, row.createdAt)
	if err != nil {
		return asked, err
	}
	asked.replaced, err = replaced(ctx, tx, l, row.createdAt)
	return asked, err
}

// replaced ends l's action if it wasn't over; nil when it was.
func replaced(ctx context.Context, q db.DBTX, l channelLock, at time.Time) (*channelAction, error) {
	a, ok, err := replaceAction(ctx, q, l.action.id, at)
	if err != nil || !ok {
		return nil, err
	}
	return &a, nil
}

// lockOutcome is row as an Outcome: the action was taken on, and its row says how it went.
func lockOutcome(row channelAction) Outcome {
	out := Outcome{Asked: row.action, Action: row.action, Done: true, Row: row}
	out.Audit = msgAuditLock(row.action, channelText(row.channel), row.state)
	cause := row.details.Cause
	switch {
	case row.state == StateRunning && cause != "":
		out.Msg = msgLockFailing(row.action, cause)
	case row.state == StateRunning:
		out.Msg = msgQueued()
	case row.state == StateInterrupted:
		out.Msg = msgLockReplaced()
	case cause == string(causeAlreadyLocked):
		out.Msg = msgLockAlready()
	case row.state == StateFailed:
		out.Msg = msgChannelFailed(row.action, cause)
	case row.details.EndChanged:
		out.Msg = msgLockEndChanged()
	case row.state == StatePartial:
		out.Msg = msgLockPartly(row.details.Kept)
	case row.action == ActionUnlock:
		out.Msg = msgUnlockDone(row.details.Kept)
	default:
		out.Msg = msgLockDone(row.details.Kept)
	}
	return out
}

// uncachedPlace is the place of a thread the cache doesn't hold, an archived one, read from Discord;
// gone when there is no such channel. It is refused when it isn't one of the server's threads or the
// bot can't see it.
func (m *Module) uncachedPlace(ctx context.Context, id snowflake.ID) (p place, gone bool, refusal core.Msg, err error) {
	ch, err := m.rest.GetChannel(id, rest.WithCtx(ctx))
	switch {
	case err == nil:
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownChannel:
		return place{}, true, msgChannelUnknown(), nil
	default:
		refusal, err = readRefusal(ctx, err)
		return place{}, false, refusal, err
	}
	th, ok := ch.(discord.GuildThread)
	if !ok || th.GuildID() != m.guild {
		return place{}, false, msgChannelUnknown(), nil
	}
	p, err = m.placeOf(th, false)
	return p, false, core.Msg{}, err
}

// username is a cached member's; "" when they aren't.
func (m *Module) username(id snowflake.ID) string {
	mem, _ := m.caches.Member(m.guild, id)
	return mem.User.Username
}

// lockDesk is what the commands and the feeder share: the work in the queue, who waits for a result,
// and the feeder's wake-up.
type lockDesk struct {
	mu      sync.Mutex
	busy    map[snowflake.ID]bool // the channels queued or at work
	waiting map[int64]chan channelAction
	woken   chan struct{} // holds one token
}

func newLockDesk() *lockDesk {
	return &lockDesk{busy: map[snowflake.ID]bool{}, waiting: map[int64]chan channelAction{}, woken: make(chan struct{}, 1)}
}

// signal wakes the feeder.
func (d *lockDesk) signal() {
	select {
	case d.woken <- struct{}{}:
	default: // one is waiting already
	}
}

// await is where the result of the action id comes, until forget.
func (d *lockDesk) await(id int64) <-chan channelAction {
	d.mu.Lock()
	defer d.mu.Unlock()
	ch := make(chan channelAction, 1)
	d.waiting[id] = ch
	return ch
}

func (d *lockDesk) forget(id int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.waiting, id)
}

// tell gives row to who waits for it, if anyone: its first news is what they answer with.
func (d *lockDesk) tell(row channelAction) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ch, ok := d.waiting[row.id]; ok {
		ch <- row
		delete(d.waiting, row.id)
	}
}

// take marks channel busy.
func (d *lockDesk) take(channel snowflake.ID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.busy[channel] = true
}

// free is take's end.
func (d *lockDesk) free(channel snowflake.ID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.busy, channel)
}

// taken are the busy channels.
func (d *lockDesk) taken() []snowflake.ID {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]snowflake.ID, 0, len(d.busy))
	for id := range d.busy {
		out = append(out, id)
	}
	return out
}
