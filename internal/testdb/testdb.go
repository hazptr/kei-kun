// Package testdb gives integration tests an isolated, migrated database.
//
// Tests run against the Postgres server named by KEIKUN_TEST_DATABASE_URL. Each call creates a
// fresh schema on that server, points a new connection pool at it through search_path, and
// drops the schema when the test ends, so tests can run in parallel and never see each
// other's rows. The extensions migrations rely on (pg_trgm, ADR 0013 §5) are created in the
// server's public schema before the first schema is made, as production's database has them.
// Without KEIKUN_TEST_DATABASE_URL the test is skipped, unless KEIKUN_TEST_DB_REQUIRED is set (CI
// sets it), in which case it fails.
//
// `make test-db` starts a throwaway server and sets both variables.
package testdb

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
)

// Environment variables read by this package.
const (
	EnvURL      = "KEIKUN_TEST_DATABASE_URL"
	EnvRequired = "KEIKUN_TEST_DB_REQUIRED"
)

// setupTimeout bounds creating, migrating and dropping a test schema.
const setupTimeout = 30 * time.Second

// URL returns a connection URL whose search_path is a new, empty schema that is dropped
// when t ends. It skips t (or fails it, under KEIKUN_TEST_DB_REQUIRED) when no test database
// is configured.
func URL(tb testing.TB) string {
	tb.Helper()
	base := os.Getenv(EnvURL)
	if base == "" {
		if os.Getenv(EnvRequired) != "" {
			tb.Fatalf("%s is set but %s is not", EnvRequired, EnvURL)
		}
		tb.Skipf("%s not set; run `make test-db`", EnvURL)
	}

	u, err := url.Parse(base)
	if err != nil {
		tb.Fatalf("parse %s: %v", EnvURL, err)
	}
	// Lower case: search_path folds unquoted names.
	schema := "keikun_test_" + strings.ToLower(rand.Text())

	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		tb.Fatalf("connect to test database: %v", err)
	}
	defer closeConn(ctx, tb, admin)
	if err := ensureExtensions(ctx, admin); err != nil {
		tb.Fatalf("test database extensions: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		tb.Fatalf("create schema %s: %v", schema, err)
	}
	tb.Cleanup(func() { dropSchema(tb, base, schema) })

	// pgx passes unknown URL parameters to the server as run-time parameters.
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// Pool returns a pool connected to a fresh schema with every migration applied. The pool is
// closed and the schema dropped when t ends.
func Pool(tb testing.TB) *pgxpool.Pool {
	tb.Helper()
	dsn := URL(tb)
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		tb.Fatalf("open database: %v", err)
	}
	// Registered after the schema drop, so it runs first.
	tb.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool, slog.New(slog.DiscardHandler)); err != nil {
		tb.Fatalf("migrate: %v", err)
	}
	return pool
}

// extensionsLock is the advisory lock key under which ensureExtensions creates what is missing:
// CREATE EXTENSION IF NOT EXISTS from parallel tests can still collide on the catalog.
const extensionsLock = `hashtextextended('kei-kun testdb extensions', 0)`

// ensureExtensions creates pg_trgm in the public schema, once per test database: a check first,
// and the create under extensionsLock only when it is missing. Migrations write its operator
// classes schema-qualified (public.gin_trgm_ops), so each test's search_path needn't include
// public.
func ensureExtensions(ctx context.Context, conn *pgx.Conn) error {
	var have bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_trgm')`).Scan(&have); err != nil {
		return fmt.Errorf("look up pg_trgm: %w", err)
	}
	if have {
		return nil
	}
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+extensionsLock+`)`); err != nil {
			return fmt.Errorf("lock: %w", err)
		}
		if _, err := tx.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public`); err != nil {
			return fmt.Errorf("create pg_trgm: %w", err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("ensure pg_trgm: %w", err)
	}
	return nil
}

func dropSchema(tb testing.TB, base, schema string) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		tb.Errorf("drop schema %s: %v", schema, err)
		return
	}
	defer closeConn(ctx, tb, conn)
	if _, err := conn.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
		tb.Errorf("drop schema %s: %v", schema, err)
	}
}

// closeConn closes an admin connection, failing tb if that goes wrong.
func closeConn(ctx context.Context, tb testing.TB, conn *pgx.Conn) {
	tb.Helper()
	if err := conn.Close(ctx); err != nil {
		tb.Errorf("close test database connection: %v", err)
	}
}
