package levels

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
)

// upsertRows is how many rows one statement of a flush writes (ADR 0015 §5).
const upsertRows = 5000

// flushDB is where flushes land: a transaction at a time.
type flushDB interface {
	// inTx runs fn in one transaction on ctx: committed when fn returns nil, else rolled back.
	// An error may come after the commit landed (a timed-out commit, a lost connection).
	inTx(ctx context.Context, fn func(tx flushTx) error) error
}

// flushTx is what a flush does inside its transaction.
type flushTx interface {
	// lockSeq creates the guild's levels_flush row with seq 0 when missing and returns its seq,
	// the row locked until the transaction ends.
	lockSeq(ctx context.Context) (int64, error)
	// advance moves seq from n - 1 to n; false when the row read anything else (no row matched).
	advance(ctx context.Context, n int64) (bool, error)
	// addXP adds rows (sorted by user) to the members' xp rows, upsertRows per statement, and
	// returns each member's XP after it, in no particular order.
	addXP(ctx context.Context, rows []row) ([]stored, error)
	// queueLevelUps gives each of ups (sorted by user) whose levels crossed a rewarded one a
	// level-up sync, merged into a row already there (ADR 0015 §6), and returns how many it gave.
	queueLevelUps(ctx context.Context, ups []levelUp) (int64, error)
}

// stored is a member's XP as a batch's statement left it.
type stored struct {
	user snowflake.ID
	xp   int64
}

// pgFlush is flushDB over the pool, for guild.
type pgFlush struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgFlush) inTx(ctx context.Context, fn func(tx flushTx) error) error {
	return db.InTx(ctx, p.pool, func(tx pgx.Tx) error {
		return fn(pgFlushTx{q: tx, guild: p.guild})
	})
}

// pgFlushTx is flushTx in one transaction.
type pgFlushTx struct {
	q     db.DBTX
	guild snowflake.ID
}

func (t pgFlushTx) lockSeq(ctx context.Context) (int64, error) {
	if err := queries.New().CreateFlushRow(ctx, t.q, db.ID64(t.guild)); err != nil {
		return 0, fmt.Errorf("create flush row: %w", err)
	}
	seq, err := queries.New().LockFlushSeq(ctx, t.q, db.ID64(t.guild))
	if err != nil {
		return 0, fmt.Errorf("read flush seq: %w", err)
	}
	return seq, nil
}

func (t pgFlushTx) advance(ctx context.Context, n int64) (bool, error) {
	got, err := queries.New().AdvanceFlushSeq(ctx, t.q, queries.AdvanceFlushSeqParams{GuildID: db.ID64(t.guild), Seq: n})
	if err != nil {
		return false, fmt.Errorf("advance flush seq to %d: %w", n, err)
	}
	return got == 1, nil
}

func (t pgFlushTx) addXP(ctx context.Context, rows []row) ([]stored, error) {
	out := make([]stored, 0, len(rows))
	for len(rows) > 0 {
		part := rows[:min(len(rows), upsertRows)]
		rows = rows[len(part):]
		p := queries.AddXPParams{
			GuildID: db.ID64(t.guild), MaxXp: MaxXP,
			UserIds: make([]int64, len(part)), Xps: make([]int64, len(part)),
			Msgs: make([]int64, len(part)), LastMs: make([]int64, len(part)),
		}
		for i := range part {
			p.UserIds[i], p.Xps[i] = db.ID64(part[i].user), int64(part[i].xp)
			p.Msgs[i], p.LastMs[i] = int64(part[i].msgs), part[i].last
		}
		got, err := queries.New().AddXP(ctx, t.q, p)
		if err != nil {
			return nil, fmt.Errorf("add xp: %w", err)
		}
		for i := range got {
			out = append(out, stored{user: db.FromDB(got[i].UserID), xp: got[i].Xp})
		}
	}
	return out, nil
}

func (t pgFlushTx) queueLevelUps(ctx context.Context, ups []levelUp) (int64, error) {
	p := queries.QueueLevelUpsParams{
		GuildID: db.ID64(t.guild), UserIds: make([]int64, len(ups)),
		FromLevels: make([]int32, len(ups)), ToLevels: make([]int32, len(ups)),
	}
	for i := range ups {
		p.UserIds[i] = db.ID64(ups[i].user)
		p.FromLevels[i], p.ToLevels[i] = int32(ups[i].from), int32(ups[i].level) //nolint:gosec // levels are at most MaxLevel
	}
	n, err := queries.New().QueueLevelUps(ctx, t.q, p)
	if err != nil {
		return 0, fmt.Errorf("queue level-up syncs: %w", err)
	}
	return n, nil
}

// pgMembers is membersDB over the pool, for guild: each call one statement.
type pgMembers struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgMembers) markLeft(ctx context.Context, users []snowflake.ID) (int64, error) {
	n, err := queries.New().MarkLeft(ctx, p.pool, queries.MarkLeftParams{GuildID: db.ID64(p.guild), UserIds: ids64(users)})
	if err != nil {
		return 0, fmt.Errorf("mark left: %w", err)
	}
	return n, nil
}

func (p pgMembers) markBack(ctx context.Context, users []snowflake.ID) (cleared, queued int64, err error) {
	r, err := queries.New().MarkBack(ctx, p.pool, queries.MarkBackParams{GuildID: db.ID64(p.guild), UserIds: ids64(users)})
	if err != nil {
		return 0, 0, fmt.Errorf("mark back: %w", err)
	}
	return r.Cleared, r.Queued, nil
}

func (p pgMembers) rejoin(ctx context.Context, user snowflake.ID) (bool, error) {
	n, err := queries.New().Rejoin(ctx, p.pool, queries.RejoinParams{GuildID: db.ID64(p.guild), UserID: db.ID64(user)})
	if err != nil {
		return false, fmt.Errorf("rejoin: %w", err)
	}
	return n > 0, nil
}

func (p pgMembers) leftPage(ctx context.Context, after snowflake.ID, limit int) ([]storedMember, error) {
	rows, err := queries.New().LeftPage(ctx, p.pool, queries.LeftPageParams{
		GuildID: db.ID64(p.guild), After: db.ID64(after), PageSize: int32(min(limit, math.MaxInt32)), //nolint:gosec // bounded by min
	})
	if err != nil {
		return nil, fmt.Errorf("read xp page after %d: %w", after, err)
	}
	out := make([]storedMember, len(rows))
	for i, r := range rows {
		out[i] = storedMember{user: db.FromDB(r.UserID), left: r.LeftServer}
	}
	return out, nil
}

// ids64 is users as stored.
func ids64(users []snowflake.ID) []int64 {
	out := make([]int64, len(users))
	for i, u := range users {
		out[i] = db.ID64(u)
	}
	return out
}

// pgRoles is rolesDB over the pool, for guild: each call one statement.
type pgRoles struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

func (p pgRoles) dueSyncs(ctx context.Context, queued []snowflake.ID, limit int) ([]syncRow, error) {
	rows, err := queries.New().DueSyncs(ctx, p.pool, queries.DueSyncsParams{
		GuildID: db.ID64(p.guild), Queued: ids64(queued), RowLimit: int32(min(limit, math.MaxInt32)), //nolint:gosec // bounded by min
	})
	if err != nil {
		return nil, fmt.Errorf("read due syncs: %w", err)
	}
	out := make([]syncRow, len(rows))
	for i, r := range rows {
		out[i] = syncRow{user: db.FromDB(r.UserID), full: r.FromLevel == nil, attempts: int(r.Attempts), gen: r.Gen}
		if r.FromLevel != nil {
			out[i].from = int(*r.FromLevel)
		}
	}
	return out, nil
}

func (p pgRoles) syncState(ctx context.Context, user snowflake.ID) (int64, []reward, error) {
	rows, err := queries.New().SyncState(ctx, p.pool, queries.SyncStateParams{GuildID: db.ID64(p.guild), UserID: db.ID64(user)})
	if err != nil {
		return 0, nil, fmt.Errorf("read sync state of %d: %w", user, err)
	}
	var xp int64
	out := make([]reward, len(rows))
	for i, r := range rows {
		out[i], xp = reward{role: db.FromDB(r.RoleID), level: int(r.Level)}, r.Xp
	}
	return xp, out, nil
}

func (p pgRoles) rewards(ctx context.Context) ([]reward, error) {
	rows, err := queries.New().Rewards(ctx, p.pool, db.ID64(p.guild))
	if err != nil {
		return nil, fmt.Errorf("read rewards: %w", err)
	}
	out := make([]reward, len(rows))
	for i, r := range rows {
		out[i] = reward{role: db.FromDB(r.RoleID), level: int(r.Level)}
	}
	return out, nil
}

func (p pgRoles) deleteSync(ctx context.Context, user snowflake.ID, gen int64) (bool, error) {
	n, err := queries.New().DeleteSync(ctx, p.pool, queries.DeleteSyncParams{GuildID: db.ID64(p.guild), UserID: db.ID64(user), Gen: gen})
	if err != nil {
		return false, fmt.Errorf("delete sync of %d: %w", user, err)
	}
	return n == 1, nil
}

func (p pgRoles) clearSyncs(ctx context.Context, queued []snowflake.ID) (int64, error) {
	n, err := queries.New().ClearSyncs(ctx, p.pool, queries.ClearSyncsParams{GuildID: db.ID64(p.guild), Queued: ids64(queued)})
	if err != nil {
		return 0, fmt.Errorf("clear role syncs: %w", err)
	}
	return n, nil
}

func (p pgRoles) backOff(ctx context.Context, user snowflake.ID, gen int64, delay time.Duration) (bool, error) {
	n, err := queries.New().BackOffSync(ctx, p.pool, queries.BackOffSyncParams{
		GuildID: db.ID64(p.guild), UserID: db.ID64(user), Gen: gen, DelayMs: delay.Milliseconds(),
	})
	if err != nil {
		return false, fmt.Errorf("back off sync of %d: %w", user, err)
	}
	return n == 1, nil
}

func (p pgRoles) addReward(ctx context.Context, role snowflake.ID, level, limit int) (addOutcome, error) {
	var out addOutcome
	err := db.InTx(ctx, p.pool, func(tx pgx.Tx) error {
		q := queries.New()
		if err := q.LockRewards(ctx, tx, db.ID64(p.guild)); err != nil {
			return fmt.Errorf("lock rewards: %w", err)
		}
		slot, err := q.RewardSlot(ctx, tx, queries.RewardSlotParams{GuildID: db.ID64(p.guild), RoleID: db.ID64(role)})
		if err != nil {
			return fmt.Errorf("read rewards: %w", err)
		}
		switch {
		case slot.Existing > 0:
			out.existing = int(slot.Existing)
			return nil
		case slot.N >= int64(limit):
			out.full = true
			return nil
		}
		err = q.InsertReward(ctx, tx, queries.InsertRewardParams{
			GuildID: db.ID64(p.guild), RoleID: db.ID64(role), Level: int32(min(level, math.MaxInt32)), //nolint:gosec // bounded by min
		})
		if err != nil {
			return fmt.Errorf("insert reward: %w", err)
		}
		return nil
	})
	if err != nil {
		return addOutcome{}, fmt.Errorf("add reward %d: %w", role, err)
	}
	return out, nil
}

func (p pgRoles) removeReward(ctx context.Context, role snowflake.ID) (bool, error) {
	n, err := queries.New().DeleteReward(ctx, p.pool, queries.DeleteRewardParams{GuildID: db.ID64(p.guild), RoleID: db.ID64(role)})
	if err != nil {
		return false, fmt.Errorf("remove reward %d: %w", role, err)
	}
	return n > 0, nil
}

func (p pgRoles) resync(ctx context.Context, member snowflake.ID) (int64, error) {
	return Resync(ctx, p.pool, p.guild, member)
}

func (p pgRoles) resyncCount(ctx context.Context, member snowflake.ID) (int64, error) {
	return ResyncCount(ctx, p.pool, p.guild, member)
}

func (p pgRoles) outbox(ctx context.Context) (due, retrying int64, err error) {
	r, err := queries.New().SyncOutbox(ctx, p.pool, db.ID64(p.guild))
	if err != nil {
		return 0, 0, fmt.Errorf("read role syncs: %w", err)
	}
	return r.Due, r.Retrying, nil
}

// DeleteMember deletes what levels keeps about member (ADR 0013, amendment delete-member-data); the
// syncs after the row, as a flush locks them. A running module writes its unsaved XP first (Settle).
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	qs, id := queries.New(), db.ID64(member)
	if err := qs.DeleteMemberXP(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's xp: %w", err)
	}
	if err := qs.DeleteMemberSyncs(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's role sync: %w", err)
	}
	if err := qs.DeleteMemberChanges(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's xp changes: %w", err)
	}
	return nil
}
