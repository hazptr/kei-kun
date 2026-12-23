package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/mod/internal/queries"
)

// The channels' locks (mod_channel_locks, ADR 0025 §7).

// The states of a lock; an ended one is history.
const (
	lockApplying = LockApplying
	lockActive   = LockActive
	lockLifting  = LockLifting
	lockEnded    = "ended"
)

// channelLock is a lock that hasn't ended.
type channelLock struct {
	id      int64
	channel snowflake.ID
	state   string
	plan    *lockPlan // what it changes; nil until the channel was read
	action  channelAction
	asked   *channelAction // a lockdown that only has l made again; nil for action itself
	// lockdown is the one it is part of, which made it (byLockdown) or found it there; 0 for none.
	lockdown int64
	// relocked: that one found its channel open, and has it made again as it is.
	relocked  bool
	endsAt    *time.Time
	attempts  int       // failed in a row
	lastError failCause // the last one's; "" for none
	nextTry   time.Time
	unsure    time.Time // until then a change without an answer may still be carried out; zero for none
	createdAt time.Time
}

// byLockdown reports whether l's work is a lockdown's, or its end's, and not one channel's own.
func (l *channelLock) byLockdown() bool { return l.action.whole() }

// forLockdown reports whether a lockdown counts what making l comes to.
func (l *channelLock) forLockdown() bool {
	return l.state == lockApplying && l.lockdown != 0 && (l.byLockdown() || l.relocked)
}

// again reports whether l was active before, and is only made again.
func (l *channelLock) again() bool {
	return l.state == lockApplying && (l.action.details.Again || l.relocked)
}

// errLockChanged is a lock that isn't as it was read.
var errLockChanged = errors.New("channel lock changed meanwhile")

func lockOf(l queries.ModChannelLock, a queries.ModChannelAction) (channelLock, error) {
	out := channelLock{
		id: l.ID, channel: db.FromDB(l.ChannelID), state: l.State, relocked: l.Relocked, endsAt: l.EndsAt,
		attempts: int(l.Attempts), nextTry: l.NextTryAt, createdAt: l.CreatedAt,
	}
	if l.LastError != nil {
		out.lastError = failCause(*l.LastError)
	}
	if l.LockdownID != nil {
		out.lockdown = *l.LockdownID
	}
	if l.UnsureUntil != nil {
		out.unsure = *l.UnsureUntil
	}
	if l.Plan != nil {
		if err := json.Unmarshal(l.Plan, &out.plan); err != nil {
			return channelLock{}, fmt.Errorf("plan of channel lock %d: %w", l.ID, err)
		}
	}
	var err error
	out.action, err = actionOf(a)
	return out, err
}

// getLock is channel's lock; false without one that hasn't ended.
func getLock(ctx context.Context, q db.DBTX, guild, channel snowflake.ID) (l channelLock, ok bool, err error) {
	row, err := queries.New().GetChannelLock(ctx, q, queries.GetChannelLockParams{GuildID: db.ID64(guild), ChannelID: db.ID64(channel)})
	if errors.Is(err, pgx.ErrNoRows) {
		return channelLock{}, false, nil
	}
	if err != nil {
		return channelLock{}, false, fmt.Errorf("get lock of channel %d: %w", channel, err)
	}
	l, err = lockOf(row.ModChannelLock, row.ModChannelAction)
	return l, err == nil, err
}

// listLocks are the locks that haven't ended, the newest first, at most limit.
func listLocks(ctx context.Context, q db.DBTX, guild snowflake.ID, limit int) ([]channelLock, error) {
	rows, err := queries.New().ListChannelLocks(ctx, q, queries.ListChannelLocksParams{
		GuildID: db.ID64(guild), MaxRows: int32(limit), //nolint:gosec // maxLocks
	})
	if err != nil {
		return nil, fmt.Errorf("list channel locks: %w", err)
	}
	out := make([]channelLock, len(rows))
	for i := range rows {
		if out[i], err = lockOf(rows[i].ModChannelLock, rows[i].ModChannelAction); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// changedLock is a change of one lock: errLockChanged when it found none to change.
func changedLock(what string, id, n int64, err error) error {
	switch {
	case err != nil:
		return fmt.Errorf("%s channel lock %d: %w", what, id, err)
	case n == 0:
		return fmt.Errorf("%s channel lock %d: %w", what, id, errLockChanged)
	default:
		return nil
	}
}

// insertLock starts a lock of a's channel; errLockChanged when it has one.
func insertLock(ctx context.Context, q db.DBTX, guild snowflake.ID, a channelAction, now time.Time) error {
	n, err := queries.New().InsertChannelLock(ctx, q, queries.InsertChannelLockParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(a.channel), ActionID: a.id, EndsAt: a.endsAt, Now: now,
	})
	return changedLock("insert", 0, n, err)
}

// moveLockEnd gives l, which is or will be active, a's end.
func moveLockEnd(ctx context.Context, q db.DBTX, l channelLock, a channelAction) error {
	n, err := queries.New().MoveLockEnd(ctx, q, queries.MoveLockEndParams{ID: l.id, EndsAt: a.endsAt})
	return changedLock("move the end of", l.id, n, err)
}

// relock has l, active or being lifted, made again: a asks for it.
func relock(ctx context.Context, q db.DBTX, l channelLock, a channelAction, now time.Time) error {
	n, err := queries.New().RelockChannel(ctx, q, queries.RelockChannelParams{
		ID: l.id, ActionID: a.id, EndsAt: a.endsAt, Now: now, Replaced: l.action.id,
	})
	return changedLock("relock", l.id, n, err)
}

// unlock turns l, applying or active, to lifting: a asks for it.
func unlock(ctx context.Context, q db.DBTX, l channelLock, a channelAction, now time.Time) error {
	n, err := queries.New().UnlockChannel(ctx, q, queries.UnlockChannelParams{
		ID: l.id, ActionID: a.id, Now: now, Replaced: l.action.id,
	})
	return changedLock("unlock", l.id, n, err)
}

// retryUnlock makes l, being lifted, due now.
func retryUnlock(ctx context.Context, q db.DBTX, l channelLock, now time.Time) error {
	n, err := queries.New().RetryUnlock(ctx, q, queries.RetryUnlockParams{ID: l.id, Now: now})
	return changedLock("retry", l.id, n, err)
}

// replaceAction ends the action id, which another takes the place of; false when it was over.
func replaceAction(ctx context.Context, q db.DBTX, id int64, at time.Time) (a channelAction, ok bool, err error) {
	row, err := queries.New().InterruptChannelAction(ctx, q, queries.InterruptChannelActionParams{
		ID: id, FinishedAt: at, Cause: string(causeReplaced),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return channelAction{}, false, nil
	}
	if err != nil {
		return channelAction{}, false, fmt.Errorf("replace channel action %d: %w", id, err)
	}
	a, err = actionOf(row)
	return a, err == nil, err
}

// endDueLocks turns the locks whose end has come to lifting, each with an unlock by bot, and returns
// the actions of those not made yet, which that ends.
func endDueLocks(ctx context.Context, q db.DBTX, guild, bot snowflake.ID, now time.Time) ([]channelAction, error) {
	rows, err := queries.New().EndDueLocks(ctx, q, queries.EndDueLocksParams{
		GuildID: db.ID64(guild), Bot: db.ID64(bot), Now: now, Cause: string(causeReplaced),
	})
	if err != nil {
		return nil, fmt.Errorf("end due channel locks: %w", err)
	}
	out := make([]channelAction, len(rows))
	for i := range rows {
		if out[i], err = actionOf(rows[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// dueLocks are the channels to work on at now, at most limit, but for the busy ones.
func dueLocks(ctx context.Context, q db.DBTX, guild snowflake.ID, busy []snowflake.ID, limit int, now time.Time) ([]snowflake.ID, error) {
	skip := ids64(busy)
	if skip == nil {
		skip = []int64{} // NULL would match nothing
	}
	rows, err := queries.New().DueLocks(ctx, q, queries.DueLocksParams{
		GuildID: db.ID64(guild), Now: now, Busy: skip, MaxRows: int32(limit), //nolint:gosec // lockItems at most
	})
	if err != nil {
		return nil, fmt.Errorf("due channel locks: %w", err)
	}
	out := make([]snowflake.ID, len(rows))
	for i, id := range rows {
		out[i] = db.FromDB(id)
	}
	return out, nil
}

// setLockPlan stores what l will change, before the first change; errLockChanged when it is no
// longer applying for the same action.
func setLockPlan(ctx context.Context, q db.DBTX, l channelLock, p lockPlan) error {
	data, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("plan of channel lock %d: %w", l.id, err)
	}
	n, err := queries.New().SetLockPlan(ctx, q, queries.SetLockPlanParams{ID: l.id, ActionID: l.action.id, Plan: data})
	return changedLock("plan", l.id, n, err)
}

// setLockState turns l from the state it was worked on in to to, noting why its lockdown couldn't lock
// the channel, if so. It returns the action the lock is
// for and its end as they are then, which a later command may have changed.
func setLockState(ctx context.Context, q db.DBTX, l channelLock, to string, failure failCause, now time.Time,
) (action int64, endsAt *time.Time, err error) {
	row, err := queries.New().SetLockState(ctx, q, queries.SetLockStateParams{ID: l.id, Leaves: l.state, State: to, Failure: string(failure), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, changedLock("end the work on", l.id, 0, nil)
	}
	if err != nil {
		return 0, nil, changedLock("end the work on", l.id, 0, err)
	}
	return row.ActionID, row.EndsAt, nil
}

// delayLock has l, with nothing left to do, looked at again once nothing can be under way any more.
func delayLock(ctx context.Context, q db.DBTX, l channelLock) error {
	n, err := queries.New().DelayLock(ctx, q, queries.DelayLockParams{ID: l.id, Works: l.state})
	return changedLock("delay", l.id, n, err)
}

// lockFailure is an attempt that failed.
type lockFailure struct {
	cause   failCause
	unsure  time.Time // until when its last change may still be carried out; zero for no doubt
	retryAt time.Time
	// stopped: the bot is stopping, which is no attempt.
	stopped bool
}

// setLockFailed records f on l and on the action it is for, and returns how many attempts failed in a
// row. What f leaves in doubt counts even when l has another state by now; the attempt doesn't: 0.
func setLockFailed(ctx context.Context, q db.DBTX, l channelLock, f lockFailure) (int, error) {
	p := queries.SetLockFailedParams{ID: l.id, Works: l.state, LastError: string(f.cause), RetryAt: f.retryAt, WasDue: l.nextTry}
	if f.stopped {
		p.Works = "" // no state: only the doubt
	}
	if !f.unsure.IsZero() {
		p.UnsureUntil = &f.unsure
	}
	row, err := queries.New().SetLockFailed(ctx, q, p)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, changedLock("record the failure of", l.id, 0, nil)
	}
	if err != nil {
		return 0, changedLock("record the failure of", l.id, 0, err)
	}
	if row.State != p.Works {
		return 0, nil
	}
	if err = queries.New().SetChannelActionCause(ctx, q, queries.SetChannelActionCauseParams{ID: row.ActionID, Cause: string(f.cause)}); err != nil {
		return 0, fmt.Errorf("record the failure of channel action %d: %w", row.ActionID, err)
	}
	return int(row.Attempts), nil
}

// doubtLocks has the locks at work looked at once more after until before they count as done.
func doubtLocks(ctx context.Context, q db.DBTX, guild snowflake.ID, until time.Time) error {
	if _, err := queries.New().DoubtLocks(ctx, q, queries.DoubtLocksParams{GuildID: db.ID64(guild), UnsureUntil: until}); err != nil {
		return fmt.Errorf("doubt channel locks: %w", err)
	}
	return nil
}

// failingLocks are locks that keep failing for the same reason.
type failingLocks struct {
	state string // lockApplying or lockLifting
	cause failCause
	n     int
}

// countLocks are how many locks there are, and those that keep failing to be made or taken back.
func countLocks(ctx context.Context, q db.DBTX, guild snowflake.ID) (all int64, failing []failingLocks, err error) {
	rows, err := queries.New().CountLocks(ctx, q, queries.CountLocksParams{GuildID: db.ID64(guild), Failing: failingAfter})
	if err != nil {
		return 0, nil, fmt.Errorf("count channel locks: %w", err)
	}
	for _, r := range rows {
		all += r.Locks
		if r.Failing != "" {
			failing = append(failing, failingLocks{state: r.Failing, cause: failCause(r.Cause), n: int(r.Locks)})
		}
	}
	return all, failing, nil
}
