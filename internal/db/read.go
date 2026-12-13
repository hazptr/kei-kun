package db

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ReadTimeout is the statement timeout of a Read: a history query that needs longer was asked
// too broadly, and the request should say so rather than hold a connection.
const ReadTimeout = 2 * time.Second

// ErrReadTimeout is a statement of a Read cancelled by Postgres (SQLSTATE 57014, query_canceled)
// while the caller's context was still live: ReadTimeout in practice, though an operator's
// pg_cancel_backend reads the same. The dashboard answers it 422 too_broad (ADR 0013 §3); the
// wrapped error, which its log carries, says which it was.
var ErrReadTimeout = errors.New("read: statement timeout")

// sqlstateQueryCanceled is query_canceled.
const sqlstateQueryCanceled = "57014"

// Read runs fn in a READ ONLY transaction whose statements are each bounded by ReadTimeout and
// planned for their values (plan_cache_mode force_custom_plan), then
// commits it (nothing to keep; it ends the snapshot). READ ONLY guards against a query that
// writes by mistake; it isn't a sandbox for fn, which gets the transaction as a DBTX (no Commit
// or Rollback methods) and is trusted not to change its settings.
//
// A statement Postgres cancels is ErrReadTimeout. If ctx has ended by the time Read returns, the
// error wraps ctx.Err() and its cause instead, whatever Postgres said: pgx's default deadline
// watcher answers a context ending mid-query by closing the connection (an error wrapping the
// context's), and a 57014 that races the context's end belongs to the context.
func Read(ctx context.Context, pool *pgxpool.Pool, fn func(q DBTX) error) error {
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		// Both settings for this transaction only, in one round trip. Custom plans: a statement pgx
		// prepared may switch to a generic plan after five runs, and a generic plan can't see a
		// list's values (a range, a text pattern), so it may scan serially where a custom plan
		// runs in parallel; history reads are few, so planning each costs little.
		if _, err := tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true), set_config('plan_cache_mode', 'force_custom_plan', true)",
			strconv.FormatInt(ReadTimeout.Milliseconds(), 10)); err != nil {
			return fmt.Errorf("set statement timeout: %w", err)
		}
		return fn(tx)
	})
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		if cause := context.Cause(ctx); !errors.Is(cause, ctx.Err()) {
			return fmt.Errorf("read: %w (%w: %w)", err, ctx.Err(), cause)
		}
		return fmt.Errorf("read: %w (%w)", err, ctx.Err())
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == sqlstateQueryCanceled {
		return fmt.Errorf("%w: %w", ErrReadTimeout, err)
	}
	return fmt.Errorf("read: %w", err)
}
