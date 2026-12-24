package filing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/filing/internal/queries"
)

// The package's statements, each on the db.DBTX it is given.

// account is the connected account as stored. connectedAt names the connection: a write about an
// earlier one changes nothing.
type account struct {
	id          int64
	login       string
	avatar      string
	expires     time.Time // zero: none reported
	state       State
	connectedBy snowflake.ID
	connectedAt time.Time
	checkedAt   time.Time
	notice      int
}

// target is a stored target; problem is why it is unavailable, "" when it isn't.
type target struct {
	id          int64
	name        string
	role        Role
	problem     problem
	formsSource string
	formsTag    string
	formsRead   time.Time // zero: never
}

// stateOK is a target's stored state while it has no problem.
const stateOK = "ok"

// readAccount is the connected account; false without one.
func readAccount(ctx context.Context, q db.DBTX, guild snowflake.ID) (account, bool, error) {
	r, err := queries.New().GetAccount(ctx, q, db.ID64(guild))
	if errors.Is(err, pgx.ErrNoRows) {
		return account{}, false, nil
	}
	if err != nil {
		return account{}, false, fmt.Errorf("read filing account: %w", err)
	}
	return account{
		id: r.AccountID, login: r.Login, avatar: r.Avatar, expires: fromTime(r.ExpiresAt), state: State(r.State),
		connectedBy: db.FromDB(r.ConnectedBy), connectedAt: r.ConnectedAt, checkedAt: r.CheckedAt, notice: int(r.ExpiryNotice),
	}, true, nil
}

func putAccount(ctx context.Context, q db.DBTX, guild snowflake.ID, a *account) error {
	err := queries.New().PutAccount(ctx, q, queries.PutAccountParams{
		GuildID: db.ID64(guild), AccountID: a.id, Login: a.login, Avatar: a.avatar, ExpiresAt: toTime(a.expires),
		ConnectedBy: db.ID64(a.connectedBy), Now: a.connectedAt,
	})
	if err != nil {
		return fmt.Errorf("put filing account: %w", err)
	}
	return nil
}

// deleteAccount deletes the account, its targets and their forms; false without one.
func deleteAccount(ctx context.Context, q db.DBTX, guild snowflake.ID) (bool, error) {
	n, err := queries.New().DeleteAccount(ctx, q, db.ID64(guild))
	if err != nil {
		return false, fmt.Errorf("delete filing account: %w", err)
	}
	return n > 0, nil
}

// checkedAccount stores what a check read of the account of a.connectedAt.
func checkedAccount(ctx context.Context, q db.DBTX, guild snowflake.ID, a *account) error {
	err := queries.New().CheckedAccount(ctx, q, queries.CheckedAccountParams{
		GuildID: db.ID64(guild), ConnectedAt: a.connectedAt, Login: a.login, ExpiresAt: toTime(a.expires), CheckedAt: a.checkedAt,
	})
	if err != nil {
		return fmt.Errorf("update filing account: %w", err)
	}
	return nil
}

// setAccountState puts the connection of connectedAt in state; false when it was in it already.
func setAccountState(ctx context.Context, q db.DBTX, guild snowflake.ID, connectedAt time.Time, state State, now time.Time) (bool, error) {
	n, err := queries.New().SetAccountState(ctx, q, queries.SetAccountStateParams{
		GuildID: db.ID64(guild), ConnectedAt: connectedAt, State: string(state), CheckedAt: now,
	})
	if err != nil {
		return false, fmt.Errorf("set filing account state: %w", err)
	}
	return n > 0, nil
}

// setExpiryNotice records the notice of days before the end; false when it was recorded already.
func setExpiryNotice(ctx context.Context, q db.DBTX, guild snowflake.ID, connectedAt time.Time, days int) (bool, error) {
	n, err := queries.New().SetExpiryNotice(ctx, q, queries.SetExpiryNoticeParams{
		GuildID: db.ID64(guild), ConnectedAt: connectedAt, ExpiryNotice: int32(days), //nolint:gosec // one of noticeDays
	})
	if err != nil {
		return false, fmt.Errorf("set expiry notice: %w", err)
	}
	return n > 0, nil
}

// listTargets are the targets in the order they were chosen.
func listTargets(ctx context.Context, q db.DBTX, guild snowflake.ID) ([]target, error) {
	rows, err := queries.New().ListTargets(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("list filing targets: %w", err)
	}
	out := make([]target, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = target{
			id: r.RepoID, name: r.Name, role: Role(r.Role), formsSource: r.FormsSource, formsTag: r.FormsEtag,
			formsRead: fromTime(r.FormsReadAt),
		}
		if r.State != stateOK {
			out[i].problem = problem(r.State)
		}
	}
	return out, nil
}

// replaceTargets makes ts the targets; the forms of those that stay are kept.
func replaceTargets(ctx context.Context, q db.DBTX, guild snowflake.ID, ts []found) error {
	keep := make([]int64, len(ts))
	for i := range ts {
		keep[i] = ts[i].id
	}
	if err := queries.New().DeleteOtherTargets(ctx, q, queries.DeleteOtherTargetsParams{GuildID: db.ID64(guild), Keep: keep}); err != nil {
		return fmt.Errorf("delete filing targets: %w", err)
	}
	for i := range ts {
		err := queries.New().PutTarget(ctx, q, queries.PutTargetParams{
			GuildID: db.ID64(guild), RepoID: ts[i].id, Name: ts[i].name, Role: string(ts[i].role), Position: int32(i),
		})
		if err != nil {
			return fmt.Errorf("put filing target: %w", err)
		}
	}
	return nil
}

func checkedTarget(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, role Role, p problem) error {
	state := stateOK
	if p != "" {
		state = string(p)
	}
	err := queries.New().CheckedTarget(ctx, q, queries.CheckedTargetParams{GuildID: db.ID64(guild), RepoID: id, Role: string(role), State: state})
	if err != nil {
		return fmt.Errorf("update filing target: %w", err)
	}
	return nil
}

// lockTarget holds target id's row for the transaction; false when it is gone.
func lockTarget(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) (bool, error) {
	_, err := queries.New().LockTarget(ctx, q, queries.LockTargetParams{GuildID: db.ID64(guild), RepoID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock filing target: %w", err)
	}
	return true, nil
}

func setTargetForms(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, source, tag string, now time.Time) error {
	err := queries.New().SetTargetForms(ctx, q, queries.SetTargetFormsParams{
		GuildID: db.ID64(guild), RepoID: id, FormsSource: source, FormsEtag: tag, ReadAt: now,
	})
	if err != nil {
		return fmt.Errorf("set target forms: %w", err)
	}
	return nil
}

// formRow is a stored form without its text.
type formRow struct {
	repo int64
	file string
	sha  string
	size int
}

// listForms are the stored forms by target and file.
func listForms(ctx context.Context, q db.DBTX, guild snowflake.ID) ([]formRow, error) {
	rows, err := queries.New().ListForms(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("list issue forms: %w", err)
	}
	out := make([]formRow, len(rows))
	for i, r := range rows {
		out[i] = formRow{repo: r.RepoID, file: r.File, sha: r.Sha, size: int(r.Size)}
	}
	return out, nil
}

// formBody is a stored form's text; false when it is gone.
func formBody(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, name string) (string, bool, error) {
	s, err := queries.New().FormBody(ctx, q, queries.FormBodyParams{GuildID: db.ID64(guild), RepoID: id, File: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read issue form: %w", err)
	}
	return s, true, nil
}

func putForm(ctx context.Context, q db.DBTX, guild snowflake.ID, r *formRow, body string) error {
	err := queries.New().PutForm(ctx, q, queries.PutFormParams{
		GuildID: db.ID64(guild), RepoID: r.repo, File: r.file, Sha: r.sha, Size: int32(min(r.size, 1<<30)), Body: body, //nolint:gosec // bounded
	})
	if err != nil {
		return fmt.Errorf("put issue form: %w", err)
	}
	return nil
}

// deleteOtherForms deletes target id's forms but keep.
func deleteOtherForms(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, keep []string) error {
	if keep == nil {
		keep = []string{} // NULL would keep every row
	}
	err := queries.New().DeleteOtherForms(ctx, q, queries.DeleteOtherFormsParams{GuildID: db.ID64(guild), RepoID: id, Keep: keep})
	if err != nil {
		return fmt.Errorf("delete issue forms: %w", err)
	}
	return nil
}

// revocation is the last replaced or disconnected token's. accepted is when GitHub took the request
// to revoke it, zero until then; finished is zero while state is running.
type revocation struct {
	login    string
	state    RevocationState
	started  time.Time
	accepted time.Time
	finished time.Time
}

// running reports whether the token is still to be revoked.
func (r *revocation) running() bool { return r.state == RevocationStateRunning }

// readRevocation is the last revocation; false for none.
func readRevocation(ctx context.Context, q db.DBTX, guild snowflake.ID) (revocation, bool, error) {
	r, err := queries.New().GetRevocation(ctx, q, db.ID64(guild))
	if errors.Is(err, pgx.ErrNoRows) {
		return revocation{}, false, nil
	}
	if err != nil {
		return revocation{}, false, fmt.Errorf("read revocation: %w", err)
	}
	return revocation{
		login: r.Login, state: RevocationState(r.State), started: r.StartedAt, accepted: fromTime(r.AcceptedAt),
		finished: fromTime(r.FinishedAt),
	}, true, nil
}

// putRevocation makes r, just started or over at once, the last revocation.
func putRevocation(ctx context.Context, q db.DBTX, guild snowflake.ID, r *revocation) error {
	err := queries.New().PutRevocation(ctx, q, queries.PutRevocationParams{
		GuildID: db.ID64(guild), Login: r.login, State: string(r.state), StartedAt: r.started, FinishedAt: toTime(r.finished),
	})
	if err != nil {
		return fmt.Errorf("put revocation: %w", err)
	}
	return nil
}

// acceptRevocation records that GitHub took the running revocation's request at now.
func acceptRevocation(ctx context.Context, q db.DBTX, guild snowflake.ID, now time.Time) error {
	if err := queries.New().AcceptRevocation(ctx, q, queries.AcceptRevocationParams{GuildID: db.ID64(guild), AcceptedAt: now}); err != nil {
		return fmt.Errorf("accept revocation: %w", err)
	}
	return nil
}

// finishRevocation ends the running revocation in state.
func finishRevocation(ctx context.Context, q db.DBTX, guild snowflake.ID, state RevocationState, now time.Time) error {
	err := queries.New().FinishRevocation(ctx, q, queries.FinishRevocationParams{GuildID: db.ID64(guild), State: string(state), FinishedAt: now})
	if err != nil {
		return fmt.Errorf("finish revocation: %w", err)
	}
	return nil
}

// deleteRevocation deletes the last revocation once it is over and returns its login; false when
// there is none or it still runs.
func deleteRevocation(ctx context.Context, q db.DBTX, guild snowflake.ID) (login string, ok bool, err error) {
	login, err = queries.New().DeleteRevocation(ctx, q, db.ID64(guild))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("delete revocation: %w", err)
	}
	return login, true, nil
}

// fromTime is t, zero for NULL.
func fromTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// toTime is t as stored, NULL for zero.
func toTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// DeleteMember deletes member's draft and what they submitted but the issues on GitHub, whose rows it
// empties of them; blocks deletes their block too.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID, blocks bool) error {
	qs, id := queries.New(), db.ID64(member)
	if err := qs.DeleteMemberDrafts(ctx, q, id); err != nil { // before the filings, as a submit locks them
		return fmt.Errorf("delete a member's draft: %w", err)
	}
	if err := qs.DeleteMemberUnfiled(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's filings: %w", err)
	}
	if err := qs.BlankMemberFiled(ctx, q, id); err != nil {
		return fmt.Errorf("take a member out of filed issues: %w", err)
	}
	if !blocks {
		return nil
	}
	if err := qs.DeleteMemberBlocks(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's filing block: %w", err)
	}
	return nil
}
