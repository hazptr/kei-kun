package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/mod/internal/queries"
)

// The lockdowns' rows (ADR 0025 §8): mod_channel_actions's of the whole server, and their locks'.

// lockdownIndex is the index that allows one running lockdown.
const lockdownIndex = "mod_channel_actions_lockdown_idx"

// uniqueViolation is Postgres's code for a second row under a unique index.
const uniqueViolation = "23505"

// errLockdownRunning is a lockdown started while there is one.
var errLockdownRunning = errors.New("lockdown running")

// insertLockdown records row, a lockdown; errLockdownRunning while there is one. It waits for another
// that is being started or ended.
func insertLockdown(ctx context.Context, q db.DBTX, guild snowflake.ID, row channelAction) (int64, error) {
	id, err := insertAction(ctx, q, guild, row)
	if anotherRuns(err) {
		return 0, errLockdownRunning
	}
	return id, err
}

// anotherRuns reports whether err is that a second lockdown can't run.
func anotherRuns(err error) bool {
	pgErr := (*pgconn.PgError)(nil)
	return errors.As(err, &pgErr) && pgErr.Code == uniqueViolation && pgErr.ConstraintName == lockdownIndex
}

// runningLockdowns are the lockdown, if there is one, and the ends of earlier ones that aren't over.
func runningLockdowns(ctx context.Context, q db.DBTX, guild snowflake.ID) ([]channelAction, error) {
	rows, err := queries.New().RunningLockdowns(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("running lockdowns: %w", err)
	}
	return actionsOf(rows)
}

// resumeLockdown has a lockdown whose row an older version of the bot finished, though it still locks
// channels, run again.
func resumeLockdown(ctx context.Context, q db.DBTX, guild snowflake.ID) error {
	_, err := queries.New().ResumeLockdown(ctx, q, db.ID64(guild))
	if err != nil && !anotherRuns(err) {
		return fmt.Errorf("resume lockdown: %w", err)
	}
	return nil
}

// holdAction is the row id, which nobody else changes until the transaction ends; false when it isn't
// running any more.
func holdAction(ctx context.Context, q db.DBTX, id int64) (a channelAction, ok bool, err error) {
	row, err := queries.New().LockRunningAction(ctx, q, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return channelAction{}, false, nil
	}
	if err != nil {
		return channelAction{}, false, fmt.Errorf("hold channel action %d: %w", id, err)
	}
	a, err = actionOf(row)
	return a, err == nil, err
}

// setDetails stores a's details; a goes on running.
func setDetails(ctx context.Context, q db.DBTX, a channelAction) error {
	details, err := json.Marshal(a.details)
	if err != nil {
		return fmt.Errorf("details: %w", err)
	}
	if err = queries.New().SetChannelActionDetails(ctx, q, queries.SetChannelActionDetailsParams{ID: a.id, Details: details}); err != nil {
		return fmt.Errorf("details of channel action %d: %w", a.id, err)
	}
	return nil
}

// markFailing notes that the mod log is told that the work of the action id keeps failing; false when it
// was before.
func markFailing(ctx context.Context, q db.DBTX, id int64) (bool, error) {
	n, err := queries.New().MarkActionFailing(ctx, q, id)
	if err != nil {
		return false, fmt.Errorf("mark channel action %d failing: %w", id, err)
	}
	return n == 1, nil
}

// countFailing is how many locks of l's lockdown, or of its end, failed at their last attempt.
func countFailing(ctx context.Context, q db.DBTX, l channelLock) (int64, error) {
	n, err := queries.New().CountFailing(ctx, q, queries.CountFailingParams{Lockdown: l.lockdown, Works: l.state})
	if err != nil {
		return 0, fmt.Errorf("count the failing locks of lockdown %d: %w", l.lockdown, err)
	}
	return n, nil
}

// retryLockdownEnd makes the channels an ended lockdown is still unlocking due now, and returns how many
// they are and the newest end's action; 0 for none.
func retryLockdownEnd(ctx context.Context, q db.DBTX, guild snowflake.ID, now time.Time) (n int, end int64, err error) {
	ids, err := queries.New().RetryLockdownEnd(ctx, q, queries.RetryLockdownEndParams{GuildID: db.ID64(guild), Now: now})
	if err != nil {
		return 0, 0, fmt.Errorf("retry a lockdown's end: %w", err)
	}
	for _, id := range ids {
		end = max(end, id)
	}
	return len(ids), end, nil
}

// lockRef is a lock that hasn't ended, as it was read.
type lockRef struct {
	id      int64
	channel snowflake.ID
	state   string
	action  int64
	// relocked: it is being made again by a lockdown, or was by the last.
	relocked bool
}

// openLocks are the locks that haven't ended.
func openLocks(ctx context.Context, q db.DBTX, guild snowflake.ID) ([]lockRef, error) {
	rows, err := queries.New().OpenLocks(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("open channel locks: %w", err)
	}
	out := make([]lockRef, len(rows))
	for i, r := range rows {
		out[i] = lockRef{id: r.ID, channel: db.FromDB(r.ChannelID), state: r.State, action: r.ActionID, relocked: r.Relocked}
	}
	return out, nil
}

// allChanged is err, or errLockChanged when only n of want rows were changed.
func allChanged(n int64, want int, err error) error {
	if err == nil && n != int64(want) {
		return fmt.Errorf("%d of %d: %w", n, want, errLockChanged)
	}
	return err
}

// lockScope makes s's locks those of the lockdown id, and returns the actions that ends;
// errLockChanged when one isn't as s has it any more.
func lockScope(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, s lockdownScope, now time.Time) ([]channelAction, error) {
	again, actions := make([]int64, 0, len(s.again)), make([]int64, 0, len(s.again))
	held, open := make([]int64, 0, len(s.held)+len(s.reopened)), make([]int64, 0, len(s.reopened))
	for _, l := range s.again {
		again, actions = append(again, l.id), append(actions, l.action)
	}
	for _, l := range s.held {
		held = append(held, l.id)
	}
	for _, l := range s.reopened {
		held, open = append(held, l.id), append(open, l.id)
	}
	n, err := queries.New().RelockForLockdown(ctx, q, queries.RelockForLockdownParams{Ids: again, Replaced: actions, Lockdown: id, Now: now})
	if err = allChanged(n, len(again), err); err != nil {
		return nil, fmt.Errorf("lockdown %d: relock: %w", id, err)
	}
	n, err = queries.New().HoldLocks(ctx, q, queries.HoldLocksParams{Ids: held, Open: open, Lockdown: id, Now: now})
	if err = allChanged(n, len(held), err); err != nil {
		return nil, fmt.Errorf("lockdown %d: hold: %w", id, err)
	}
	n, err = queries.New().InsertLockdownLocks(ctx, q, queries.InsertLockdownLocksParams{
		GuildID: db.ID64(guild), Lockdown: id, Channels: ids64(s.lock), Now: now,
	})
	if err = allChanged(n, len(s.lock), err); err != nil {
		return nil, fmt.Errorf("lockdown %d: lock: %w", id, err)
	}
	if err = queries.New().InsertLockdownFailures(ctx, q, queries.InsertLockdownFailuresParams{
		GuildID: db.ID64(guild), Lockdown: id, Channels: ids64(s.lacking), Failure: string(causePermissions), Now: now,
	}); err != nil {
		return nil, fmt.Errorf("lockdown %d: failures: %w", id, err)
	}
	rows, err := queries.New().ReplaceChannelActions(ctx, q, queries.ReplaceChannelActionsParams{
		Ids: actions, FinishedAt: now, Cause: string(causeReplaced),
	})
	if err != nil {
		return nil, fmt.Errorf("lockdown %d: replaced actions: %w", id, err)
	}
	return actionsOf(rows)
}

// liftScope has the locks the lockdown id made taken back by the action end, those it held be their own
// again, and returns how many it takes back.
func liftScope(ctx context.Context, q db.DBTX, id, end int64, now time.Time) (int, error) {
	// Before the others take another action: that is what tells the two apart.
	if err := queries.New().ReleaseLocks(ctx, q, id); err != nil {
		return 0, fmt.Errorf("release the locks of lockdown %d: %w", id, err)
	}
	n, err := queries.New().LiftLockdownLocks(ctx, q, queries.LiftLockdownLocksParams{ActionID: end, Lockdown: id, Now: now})
	if err != nil {
		return 0, fmt.Errorf("lift lockdown %d: %w", id, err)
	}
	return int(n), nil
}

// countLockdown is how far the work of action is, the lockdown id or its end.
func countLockdown(ctx context.Context, q db.DBTX, id, action int64) (queries.CountLockdownRow, error) {
	n, err := queries.New().CountLockdown(ctx, q, queries.CountLockdownParams{Lockdown: id, ActionID: action})
	if err != nil {
		return n, fmt.Errorf("count lockdown %d: %w", id, err)
	}
	return n, nil
}

// lockdownFailure is a channel a lockdown couldn't lock, or left open.
type lockdownFailure struct {
	channel snowflake.ID
	cause   string
}

// lockdownFailures are those of the lockdown id that aren't locked since.
func lockdownFailures(ctx context.Context, q db.DBTX, id int64) ([]lockdownFailure, error) {
	rows, err := queries.New().LockdownFailures(ctx, q, id)
	if err != nil {
		return nil, fmt.Errorf("failures of lockdown %d: %w", id, err)
	}
	out := make([]lockdownFailure, len(rows))
	for i, r := range rows {
		out[i] = lockdownFailure{channel: db.FromDB(r.ChannelID), cause: r.Failure}
	}
	return out, nil
}
