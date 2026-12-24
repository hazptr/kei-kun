package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/mod/internal/queries"
)

// The ends of temporary bans in scheduled_actions (queries.sql).

// How a row ends.
const (
	unbanDone      = "done"      // the bot lifted the ban at its end
	unbanCancelled = "cancelled" // anything else: lifted before, permanent now, or never banned
)

// unbanPayload is what a row holds beside its columns, so a look can open the ban's case.
type unbanPayload struct {
	Marker    string       `json:"marker,omitempty"` // InsertUnban writes it
	Reason    string       `json:"reason"`
	Moderator snowflake.ID `json:"moderator"`
	Source    string       `json:"source"`
	DM        cases.DM     `json:"dm"`
	// Certain is from when on no ban means none: before, Discord may still be placing it.
	Certain time.Time `json:"certain"`
}

// unban is a pending row: the end of a temporary ban.
type unban struct {
	unbanPayload
	id      int64
	caseID  int64 // the tempban case; 0 until it is opened
	target  snowflake.ID
	runAt   time.Time // the ban's end
	wakeAt  time.Time // the next look
	created time.Time // by the database's clock, as cases' opening times
	started bool      // the bot began lifting the ban
	attempt int       // looks failed in a row
	cause   failCause // the last one's; "" for none
}

// errUnbanChanged is a row that isn't as it was read: ended, or with another end.
var errUnbanChanged = errors.New("scheduled unban changed meanwhile")

func unbanFrom(r queries.ScheduledAction) (unban, error) {
	u := unban{
		id: r.ID, target: db.FromDB(r.TargetID), runAt: r.RunAt, wakeAt: r.WakeAt, created: r.CreatedAt,
		started: r.StartedAt != nil, attempt: int(r.Attempts),
	}
	if r.CaseID != nil {
		u.caseID = *r.CaseID
	}
	if r.LastError != nil {
		u.cause = failCause(*r.LastError)
	}
	if err := json.Unmarshal(r.Payload, &u.unbanPayload); err != nil {
		return unban{}, fmt.Errorf("payload of scheduled unban %d: %w", r.ID, err)
	}
	if u.Marker == "" { // no ban could be told ours
		return unban{}, fmt.Errorf("scheduled unban %d has no marker", r.ID)
	}
	return u, nil
}

// foundUnban is a query's row; false without one.
func foundUnban(r queries.ScheduledAction, err error, what string) (unban, bool, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return unban{}, false, nil
	}
	if err != nil {
		return unban{}, false, fmt.Errorf("%s: %w", what, err)
	}
	u, err := unbanFrom(r)
	return u, err == nil, err
}

// insertUnban writes the row of a ban about to be placed on target, first looked at at look: until then no ban
// may be one on its way.
func insertUnban(ctx context.Context, q db.DBTX, guild, target snowflake.ID, p unbanPayload, runAt, look time.Time) (unban, error) {
	p.Certain = look
	payload, err := json.Marshal(p)
	if err != nil {
		return unban{}, fmt.Errorf("encode scheduled unban of %d: %w", target, err)
	}
	r, err := queries.New().InsertUnban(ctx, q, queries.InsertUnbanParams{
		GuildID: db.ID64(guild), TargetID: db.ID64(target), Payload: payload, Marker: banMarker, RunAt: runAt, WakeAt: look,
	})
	if err != nil {
		return unban{}, fmt.Errorf("schedule unban of %d: %w", target, err)
	}
	return unbanFrom(r)
}

// pendingUnban is target's pending row; false without one.
func pendingUnban(ctx context.Context, q db.DBTX, guild, target snowflake.ID) (unban, bool, error) {
	r, err := queries.New().GetPendingUnban(ctx, q, queries.GetPendingUnbanParams{GuildID: db.ID64(guild), TargetID: db.ID64(target)})
	return foundUnban(r, err, fmt.Sprintf("scheduled unban of %d", target))
}

// nextUnban is the row to look at now; false when none is due a look.
func nextUnban(ctx context.Context, q db.DBTX, guild snowflake.ID, now time.Time) (unban, bool, error) {
	r, err := queries.New().NextUnban(ctx, q, queries.NextUnbanParams{GuildID: db.ID64(guild), Now: now})
	return foundUnban(r, err, "next scheduled unban")
}

// nextWake is when the next look is due; false without pending rows.
func nextWake(ctx context.Context, q db.DBTX, guild snowflake.ID) (time.Time, bool, error) {
	at, err := queries.New().NextUnbanWake(ctx, q, db.ID64(guild))
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("next look at scheduled unbans: %w", err)
	}
	return at, true, nil
}

// setUnbanCase gives u its case and moves its next look to its end.
func setUnbanCase(ctx context.Context, q db.DBTX, u unban, caseID int64) (unban, error) {
	r, err := queries.New().SetUnbanCase(ctx, q, queries.SetUnbanCaseParams{ID: u.id, CaseID: caseID, Looked: u.wakeAt})
	out, ok, err := foundUnban(r, err, fmt.Sprintf("case of scheduled unban %d", u.id))
	if err == nil && !ok {
		err = fmt.Errorf("case of scheduled unban %d: %w", u.id, errUnbanChanged)
	}
	return out, err
}

// setUnbanDM records what became of the ban's DM, for a look to open its case with.
func setUnbanDM(ctx context.Context, q db.DBTX, u unban, dm cases.DM) error {
	if _, err := queries.New().SetUnbanDM(ctx, q, queries.SetUnbanDMParams{ID: u.id, Dm: string(dm)}); err != nil {
		return fmt.Errorf("DM of scheduled unban %d: %w", u.id, err)
	}
	return nil
}

// moveUnban gives u another end, told by caseID.
func moveUnban(ctx context.Context, q db.DBTX, u unban, runAt time.Time, caseID int64) error {
	n, err := queries.New().MoveUnban(ctx, q, queries.MoveUnbanParams{
		ID: u.id, RunAt: u.runAt, NewRunAt: runAt, CaseID: caseID, Looked: u.wakeAt,
	})
	return changedOne(n, err, "move", u)
}

// endUnban ends u as state.
func endUnban(ctx context.Context, q db.DBTX, u unban, state string, now time.Time) error {
	n, err := queries.New().EndUnban(ctx, q, queries.EndUnbanParams{ID: u.id, RunAt: u.runAt, State: state, Now: now})
	return changedOne(n, err, "end", u)
}

// startUnban records that the bot is about to lift u's ban, whose end has come.
func startUnban(ctx context.Context, q db.DBTX, u unban, now time.Time) error {
	n, err := queries.New().StartUnban(ctx, q, queries.StartUnbanParams{ID: u.id, RunAt: u.runAt, Now: now})
	return changedOne(n, err, "start", u)
}

// stopUnban takes startUnban back: Discord refused to lift the ban.
func stopUnban(ctx context.Context, q db.DBTX, u unban) error {
	n, err := queries.New().StopUnban(ctx, q, u.id)
	return changedOne(n, err, "stop", u)
}

func changedOne(n int64, err error, what string, u unban) error {
	switch {
	case err != nil:
		return fmt.Errorf("%s scheduled unban %d: %w", what, u.id, err)
	case n == 0:
		return fmt.Errorf("%s scheduled unban %d: %w", what, u.id, errUnbanChanged)
	default:
		return nil
	}
}

// unbanLooked records a look that found u's ban in place; the next is at its end.
func unbanLooked(ctx context.Context, q db.DBTX, u unban) error {
	if _, err := queries.New().SetUnbanLooked(ctx, q, queries.SetUnbanLookedParams{ID: u.id, Looked: u.wakeAt}); err != nil {
		return fmt.Errorf("look at scheduled unban %d: %w", u.id, err)
	}
	return nil
}

// unbanFailed records a look that failed with cause, the next at retry, and returns how many did in
// a row; false when u ended meanwhile.
func unbanFailed(ctx context.Context, q db.DBTX, u unban, cause failCause, retry time.Time) (int, bool, error) {
	n, err := queries.New().SetUnbanFailed(ctx, q, queries.SetUnbanFailedParams{ID: u.id, LastError: string(cause), Looked: u.wakeAt, RetryAt: retry})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("failure of scheduled unban %d: %w", u.id, err)
	}
	return int(n), true, nil
}

// delayUnban moves u's next look to at.
func delayUnban(ctx context.Context, q db.DBTX, u unban, at time.Time) error {
	if _, err := queries.New().DelayUnban(ctx, q, queries.DelayUnbanParams{ID: u.id, WakeAt: at, Looked: u.wakeAt}); err != nil {
		return fmt.Errorf("delay scheduled unban %d: %w", u.id, err)
	}
	return nil
}

// wakeUnban makes target's pending row, if any, due a look at once; it reports whether there is one.
func wakeUnban(ctx context.Context, q db.DBTX, guild, target snowflake.ID, now time.Time) (bool, error) {
	n, err := queries.New().WakeUnban(ctx, q, queries.WakeUnbanParams{GuildID: db.ID64(guild), TargetID: db.ID64(target), Now: now})
	if err != nil {
		return false, fmt.Errorf("wake scheduled unban of %d: %w", target, err)
	}
	return n > 0, nil
}

// unbanCursor is a place in the list of pending rows: the last row's end and ID.
type unbanCursor struct {
	RunAt time.Time `json:"runAt"`
	ID    int64     `json:"id"`
}

// listUnbans are up to limit pending rows after a place, by their end; target's alone unless 0.
func listUnbans(ctx context.Context, q db.DBTX, guild, target snowflake.ID, after unbanCursor, limit int) ([]unban, error) {
	p := queries.ListUnbansParams{
		GuildID: db.ID64(guild), AfterRunAt: after.RunAt, AfterID: after.ID, MaxRows: int32(limit), //nolint:gosec // at most webapi.MaxLimit + 1
	}
	if target != 0 {
		id := db.ID64(target)
		p.TargetID = &id
	}
	rows, err := queries.New().ListUnbans(ctx, q, p)
	if err != nil {
		return nil, fmt.Errorf("list scheduled unbans: %w", err)
	}
	out := make([]unban, len(rows))
	for i := range rows {
		if out[i], err = unbanFrom(rows[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// countUnbans is how many temporary bans are pending, and how many of them failed failingAfter
// looks or more in a row.
func countUnbans(ctx context.Context, q db.DBTX, guild snowflake.ID) (pending, failing int64, err error) {
	r, err := queries.New().CountUnbans(ctx, q, queries.CountUnbansParams{GuildID: db.ID64(guild), Failing: failingAfter})
	if err != nil {
		return 0, 0, fmt.Errorf("count scheduled unbans: %w", err)
	}
	return r.Pending, r.Failing, nil
}

// auditCursors are how far the audit log was read, by entry type.
func auditCursors(ctx context.Context, q db.DBTX, guild snowflake.ID) (map[discord.AuditLogEvent]snowflake.ID, error) {
	rows, err := queries.New().ListAuditCursors(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("audit log cursors: %w", err)
	}
	out := make(map[discord.AuditLogEvent]snowflake.ID, len(rows))
	for _, r := range rows {
		out[discord.AuditLogEvent(r.ActionType)] = db.FromDB(r.LastID)
	}
	return out, nil
}

// setAuditCursors has the entries of kinds after last read next.
func setAuditCursors(ctx context.Context, q db.DBTX, guild, last snowflake.ID, kinds ...discord.AuditLogEvent) error {
	types := make([]int32, len(kinds))
	for i, k := range kinds {
		types[i] = int32(k) //nolint:gosec // Discord's constants, under 200
	}
	if err := queries.New().SetAuditCursors(ctx, q, queries.SetAuditCursorsParams{
		GuildID: db.ID64(guild), LastID: db.ID64(last), ActionTypes: types,
	}); err != nil {
		return fmt.Errorf("move audit log cursors: %w", err)
	}
	return nil
}

// DeleteMember deletes the ended temporary bans of member and takes them out of the purges of their
// messages. A temporary ban in force keeps its end.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	qs, id := queries.New(), db.ID64(member)
	if err := qs.DeleteEndedUnbans(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's ended bans: %w", err)
	}
	if err := qs.BlankPurges(ctx, q, id); err != nil {
		return fmt.Errorf("take a member out of purges: %w", err)
	}
	return nil
}
