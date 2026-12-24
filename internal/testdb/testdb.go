// Package testdb gives integration tests an isolated, migrated database.
//
// Tests run against the Postgres server named by KEIKUN_TEST_DATABASE_URL. The first Pool on a
// server applies the migrations to a template database, and each Pool is a copy of it, dropped when
// the test ends, so tests can run in parallel and never see each other's rows. The template is
// named by the migration files' hash: a changed migration gets a new one. URL gives an empty schema
// instead, for tests that run migrations themselves. The extensions migrations rely on (pg_trgm,
// ADR 0013 §5) are created in the public schema first, as production's database has them.
// Without KEIKUN_TEST_DATABASE_URL the test is skipped, unless KEIKUN_TEST_DB_REQUIRED is set (CI
// sets it), in which case it fails.
//
// `make test-db` starts a throwaway server and sets both variables.
package testdb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

const (
	// setupTimeout bounds creating and dropping one test's database or schema.
	setupTimeout = 30 * time.Second
	// templateTimeout bounds the wait for the template: every migration, on a busy machine, in
	// this process or another.
	templateTimeout = 5 * time.Minute
	// poolSchema holds a test database's tables. It is the whole search_path, so SQL that needs
	// public (the extensions') without naming it fails.
	poolSchema = "keikun"
)

// serverURL is the test server's URL. It skips tb (or fails it, under KEIKUN_TEST_DB_REQUIRED)
// when none is configured.
func serverURL(tb testing.TB) string {
	tb.Helper()
	base := os.Getenv(EnvURL)
	if base == "" {
		if os.Getenv(EnvRequired) != "" {
			tb.Fatalf("%s is set but %s is not", EnvRequired, EnvURL)
		}
		tb.Skipf("%s not set; run `make test-db`", EnvURL)
	}
	return base
}

// Need skips tb (or fails it, under KEIKUN_TEST_DB_REQUIRED) when no test database is configured: for
// a test whose subtests open one and that checks what they did.
func Need(tb testing.TB) {
	tb.Helper()
	serverURL(tb)
}

// URL returns a connection URL whose search_path is a new, empty schema that is dropped
// when t ends. It skips t (or fails it, under KEIKUN_TEST_DB_REQUIRED) when no test database
// is configured.
func URL(tb testing.TB) string {
	tb.Helper()
	base := serverURL(tb)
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

// Pool returns a pool connected to a new database with every migration applied. The pool is
// closed and the database dropped when t ends.
func Pool(tb testing.TB) *pgxpool.Pool {
	tb.Helper()
	base := serverURL(tb)
	template, err := migrated()
	if err != nil {
		tb.Fatalf("test database template: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	name := "keikun_test_" + strings.ToLower(rand.Text())
	if err = adminExec(ctx, base, "CREATE DATABASE "+name+" TEMPLATE "+template); err != nil {
		tb.Fatalf("create test database: %v", err)
	}
	tb.Cleanup(func() { dropDatabase(tb, base, name) })
	dsn, err := withDatabase(base, name)
	if err != nil {
		tb.Fatal(err)
	}
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		tb.Fatalf("open database: %v", err)
	}
	// Registered after the drop, so it runs first.
	tb.Cleanup(pool.Close)
	return pool
}

// migrated is the name of the server's template database, made on a process's first call.
//
//nolint:gochecknoglobals // one template per process, whichever test comes first
var migrated = sync.OnceValues(func() (string, error) { return ensureTemplate(os.Getenv(EnvURL)) })

// ensureTemplate creates the template database unless another process has. It is migrated under
// another name and renamed when complete, so a template that exists is whole and nothing connects
// to it: Postgres copies no database in use.
func ensureTemplate(base string) (string, error) {
	hash, err := migrationsHash()
	if err != nil {
		return "", err
	}
	name := "keikun_template_" + hash
	building := name + "_building"
	ctx, cancel := context.WithTimeout(context.Background(), templateTimeout)
	defer cancel()
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		return "", fmt.Errorf("connect: %w", err)
	}
	// Closing the session releases the lock; an error closing it changes nothing here.
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended('kei-kun testdb template', 0))`); err != nil {
		return "", fmt.Errorf("lock: %w", err)
	}
	var have bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&have); err != nil {
		return "", fmt.Errorf("look up template: %w", err)
	}
	if have {
		return name, nil
	}
	for _, q := range []string{"DROP DATABASE IF EXISTS " + building + " WITH (FORCE)", "CREATE DATABASE " + building} {
		if _, err := conn.Exec(ctx, q); err != nil {
			return "", fmt.Errorf("create template: %w", err)
		}
	}
	if err := migrate(ctx, base, building); err != nil {
		return "", err
	}
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+building+" RENAME TO "+name); err != nil {
		return "", fmt.Errorf("finish template: %w", err)
	}
	return name, nil
}

// migrate applies every migration to database and leaves no connection to it.
func migrate(ctx context.Context, base, database string) error {
	dsn, err := withDatabase(base, database)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("open template: %w", err)
	}
	defer pool.Close()
	if err := pool.AcquireFunc(ctx, func(c *pgxpool.Conn) error { return ensureExtensions(ctx, c.Conn()) }); err != nil {
		return fmt.Errorf("template extensions: %w", err)
	}
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+poolSchema); err != nil {
		return fmt.Errorf("template schema: %w", err)
	}
	if err := db.Migrate(ctx, pool, slog.New(slog.DiscardHandler)); err != nil {
		return fmt.Errorf("migrate template: %w", err)
	}
	return nil
}

// migrationsHash names the migrations by content: each file's name and bytes, read from the
// source tree the test was built from.
func migrationsHash() (string, error) {
	_, self, _, _ := runtime.Caller(0)
	files, err := filepath.Glob(filepath.Join(filepath.Dir(self), "..", "db", "migrations", "*.sql"))
	if err != nil {
		return "", fmt.Errorf("list migrations: %w", err)
	}
	if len(files) == 0 {
		return "", errors.New("no migration files next to testdb's source")
	}
	h := sha256.New()
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // our own source tree
		if err != nil {
			return "", fmt.Errorf("read migration: %w", err)
		}
		_, _ = fmt.Fprintf(h, "%s %d\n%s", filepath.Base(f), len(b), b)
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

// withDatabase is base pointing at poolSchema of another database of its server.
func withDatabase(base, name string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", EnvURL, err)
	}
	u.Path = "/" + name
	q := u.Query()
	q.Set("search_path", poolSchema)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// adminExec runs one statement on a connection of its own to base.
func adminExec(ctx context.Context, base, query string) error {
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	_, err = conn.Exec(ctx, query)
	return errors.Join(err, conn.Close(ctx))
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

// dropDatabase drops a test's database. FORCE: the test may leave a connection of its own open.
func dropDatabase(tb testing.TB, base, name string) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	if err := adminExec(ctx, base, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
		tb.Errorf("drop database %s: %v", name, err)
	}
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
