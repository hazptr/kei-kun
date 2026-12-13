package levels

import (
	"context"
	"fmt"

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
	// addXP adds rows (sorted by user) to the members' xp rows, upsertRows per statement.
	addXP(ctx context.Context, rows []row) error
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

func (t pgFlushTx) addXP(ctx context.Context, rows []row) error {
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
		if err := queries.New().AddXP(ctx, t.q, p); err != nil {
			return fmt.Errorf("add xp: %w", err)
		}
	}
	return nil
}
