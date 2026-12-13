package db_test

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestReadBounds: a Read is a READ ONLY transaction with the statement timeout and custom plans
// set, and all end with it.
func TestReadBounds(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	if db.ReadTimeout != 2*time.Second {
		t.Errorf("ReadTimeout %v, want 2s (ADR 0013 §3)", db.ReadTimeout)
	}
	var timeout, readOnly, planMode string
	err := db.Read(ctx, pool, func(q db.DBTX) error {
		return q.QueryRow(ctx, `SELECT current_setting('statement_timeout'), current_setting('transaction_read_only'),
			current_setting('plan_cache_mode')`).Scan(&timeout, &readOnly, &planMode)
	})
	if err != nil || timeout != "2s" || readOnly != "on" || planMode != "force_custom_plan" {
		t.Errorf("inside: statement_timeout %q, read only %q, plan_cache_mode %q (%v)", timeout, readOnly, planMode, err)
	}
	if err := pool.QueryRow(ctx, `SELECT current_setting('statement_timeout'), current_setting('plan_cache_mode')`).
		Scan(&timeout, &planMode); err != nil || timeout != "0" || planMode != "auto" {
		t.Errorf("after: statement_timeout %q, plan_cache_mode %q (%v), want the session's 0 and auto", timeout, planMode, err)
	}
}

// conn is what a Read leaves its connection as.
type conn int

const (
	connSame   conn = iota // back in the pool, clean
	connClosed             // closed: pgx's answer to a context ending
)

// errCustom is a context cause of the caller's own.
var errCustom = errors.New("custom cause")

// statementTimeout lowers the timeout so the test needn't wait for ReadTimeout (checked in
// TestReadBounds) and runs into it, returning Postgres's 57014.
func statementTimeout(ctx context.Context, q db.DBTX) error {
	if _, err := q.Exec(ctx, `SET LOCAL statement_timeout = 1`); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `SELECT pg_sleep(30)`)
	return err
}

func TestReadErrors(t *testing.T) {
	t.Parallel()
	errFail := errors.New("fail")
	tests := []struct {
		name string
		// ctx is fn's context, cancel ends it with a cause.
		fn           func(ctx context.Context, cancel context.CancelCauseFunc, q db.DBTX) error
		deadline     bool // the context's deadline passes while fn's pg_sleep runs
		tooBroad     bool // ErrReadTimeout
		is           []error
		wantSQLSTATE string
		conn         conn
	}{
		{
			name: "statement timeout",
			fn: func(ctx context.Context, _ context.CancelCauseFunc, q db.DBTX) error {
				return statementTimeout(ctx, q)
			},
			tooBroad: true, wantSQLSTATE: "57014",
		},
		{
			// The context ending after Postgres's 57014 decides: the error is the context's.
			name: "57014 then cancelled",
			fn: func(ctx context.Context, cancel context.CancelCauseFunc, q db.DBTX) error {
				err := statementTimeout(ctx, q)
				cancel(nil)
				return err
			},
			is: []error{context.Canceled}, wantSQLSTATE: "57014", conn: connClosed,
		},
		{
			// A custom cause keeps context.Canceled in the chain, so the dashboard still knows it.
			name: "57014 then cancelled with a cause",
			fn: func(ctx context.Context, cancel context.CancelCauseFunc, q db.DBTX) error {
				err := statementTimeout(ctx, q)
				cancel(errCustom)
				return err
			},
			is: []error{context.Canceled, errCustom}, wantSQLSTATE: "57014", conn: connClosed,
		},
		{
			name: "context ends mid-query",
			fn: func(ctx context.Context, _ context.CancelCauseFunc, q db.DBTX) error {
				_, err := q.Exec(ctx, `SELECT pg_sleep(30)`)
				return err
			},
			deadline: true, is: []error{context.DeadlineExceeded}, conn: connClosed,
		},
		{
			name: "write refused",
			fn: func(ctx context.Context, _ context.CancelCauseFunc, q db.DBTX) error {
				_, err := q.Exec(ctx, `INSERT INTO case_counters (guild_id, last_number) VALUES (1, 1)`)
				return err
			},
			wantSQLSTATE: "25006",
		},
		{
			name: "fn's error",
			fn:   func(context.Context, context.CancelCauseFunc, db.DBTX) error { return errFail },
			is:   []error{errFail},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := onePool(t)
			parent := t.Context()
			var exp *expiring
			if tt.deadline {
				exp = newExpiring(t)
				parent = exp
			}
			ctx, cancel := context.WithCancelCause(parent)
			defer cancel(nil)
			var pid uint32
			var watch sync.WaitGroup
			watchCtx, stopWatch := context.WithCancel(t.Context())
			err := db.Read(ctx, pool, func(q db.DBTX) error {
				if err := q.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
					return err
				}
				if exp != nil {
					watch.Go(func() { expireInSleep(watchCtx, t, pool, pid, exp) })
				}
				return tt.fn(ctx, cancel, q)
			})
			stopWatch()
			watch.Wait()
			if err == nil {
				t.Fatal("no error")
			}
			if got := errors.Is(err, db.ErrReadTimeout); got != tt.tooBroad {
				t.Errorf("ErrReadTimeout: %v, want %v (%v)", got, tt.tooBroad, err)
			}
			for _, want := range tt.is {
				if !errors.Is(err, want) {
					t.Errorf("err %v, want %v in it", err, want)
				}
			}
			if tt.wantSQLSTATE != "" {
				if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != tt.wantSQLSTATE {
					t.Errorf("err %v, want SQLSTATE %s", err, tt.wantSQLSTATE)
				}
			}
			checkConn(t, pool, pid, tt.conn)
		})
	}
}

// expiring is a context that passes its deadline when expire is called rather than at a time
// on the clock, so a test decides what is running when it ends. Err and Cause are then
// context.DeadlineExceeded, as for a context.WithDeadline that ran out.
type expiring struct {
	context.Context //nolint:containedctx // is the context: the test's values, never done, so Cause falls back to Err
	done            chan struct{}
	once            sync.Once
}

// newExpiring is an expiring context with tb's values, expired when tb ends.
func newExpiring(tb testing.TB) *expiring {
	tb.Helper()
	c := &expiring{Context: context.WithoutCancel(tb.Context()), done: make(chan struct{})}
	tb.Cleanup(c.expire)
	return c
}

func (c *expiring) Done() <-chan struct{} { return c.done }

func (c *expiring) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *expiring) expire() { c.once.Do(func() { close(c.done) }) }

// expireInSleep expires exp once backend pid is waiting in pg_sleep, watching pg_stat_activity
// over a connection of its own. It stops without expiring when ctx ends.
func expireInSleep(ctx context.Context, tb testing.TB, pool *pgxpool.Pool, pid uint32, exp *expiring) {
	tb.Helper()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		if ctx.Err() == nil {
			tb.Errorf("watch connection: %v", err)
			exp.expire()
		}
		return
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	for {
		var sleeping bool
		err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
			WHERE pid = $1 AND state = 'active' AND wait_event = 'PgSleep')`, pid).Scan(&sleeping)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			tb.Errorf("watch pg_stat_activity: %v", err)
			exp.expire()
			return
		case sleeping:
			exp.expire()
			return
		}
	}
}

// onePool is a pool of one connection on a migrated schema, so the check after a Read sees the
// connection the Read used (or its replacement).
func onePool(tb testing.TB) *pgxpool.Pool {
	tb.Helper()
	cfg := testdb.Pool(tb).Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(tb.Context(), cfg)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(pool.Close)
	return pool
}

// checkConn: the pool's one connection is the Read's (pid) with the session's settings, or a new
// one when the Read's was closed. pgxpool closes a connection released inside a transaction, so
// the same pid also means the transaction ended.
func checkConn(tb testing.TB, pool *pgxpool.Pool, pid uint32, want conn) {
	tb.Helper()
	if pid == 0 {
		tb.Fatal("fn never ran")
	}
	var now uint32
	var timeout, readOnly string
	if err := pool.QueryRow(tb.Context(), `SELECT pg_backend_pid(), current_setting('statement_timeout'),
		current_setting('transaction_read_only')`).Scan(&now, &timeout, &readOnly); err != nil {
		tb.Fatal(err)
	}
	if same := now == pid; same != (want == connSame) {
		tb.Errorf("connection after: pid %d, the Read's %d; want same %v", now, pid, want == connSame)
	}
	if timeout != "0" || readOnly != "off" {
		tb.Errorf("connection after: statement_timeout %q, read only %q", timeout, readOnly)
	}
}

// utf8Locale matches a libc locale name with a UTF-8 codeset, however it is spelled
// (en_US.utf8, en_US.UTF-8, C.UTF-8).
var utf8Locale = regexp.MustCompile(`(?i)\.utf-?8(@.*)?$`)

// TestDatabaseLocale: the database's LC_CTYPE is a UTF-8 locale. pg_trgm decides which
// characters are word characters (so get trigrams) and ILIKE folds case by it: under C or POSIX
// only ASCII letters fold and other scripts get no trigrams, so member names and case reasons in
// them can't be searched (ADR 0013 §5, operations.md).
func TestDatabaseLocale(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		want bool
	}{
		{"en_US.utf8", true},
		{"en_US.UTF-8", true},
		{"C.UTF-8", true},
		{"de_DE.utf8@euro", true},
		{"C", false},
		{"POSIX", false},
		{"en_US", false},
		{"en_US.ISO-8859-1", false},
		{"utf8", false},
	} {
		if got := utf8Locale.MatchString(tt.name); got != tt.want {
			t.Errorf("utf8Locale(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}

	pool := testdb.Pool(t)
	var ctype, encoding string
	if err := pool.QueryRow(t.Context(), `SELECT datctype, pg_encoding_to_char(encoding) FROM pg_database WHERE datname = current_database()`).
		Scan(&ctype, &encoding); err != nil {
		t.Fatal(err)
	}
	if encoding != "UTF8" || !utf8Locale.MatchString(ctype) {
		t.Fatalf("database LC_CTYPE %q, encoding %q: want a UTF-8 locale (en_US.utf8 in the compose image). "+
			"Under another, pg_trgm gives non-ASCII text no trigrams and ILIKE folds ASCII only, so names and "+
			"reasons in other scripts can't be searched; create the database with a UTF-8 LC_CTYPE "+
			"(docs/operations.md)", ctype, encoding)
	}
}
