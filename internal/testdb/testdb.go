// Package testdb gives integration tests an isolated, migrated database.
//
// Tests run against the Postgres server named by KEIKUN_TEST_DATABASE_URL. The first Pool on a
// server applies the migrations to a template database, and each Pool is a copy of it, dropped when
// the test ends, so tests can run in parallel and never see each other's rows. The template is
// named by the migration files' hash: a changed migration gets a new one, and building it drops the
// others no process uses. URL gives an empty schema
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
	// setupTimeout bounds creating and dropping one test's database or schema, on a busy machine too.
	setupTimeout = 3 * time.Minute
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
	srv, err := shared()
	if err != nil {
		tb.Fatalf("test database template: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	name := "keikun_test_" + strings.ToLower(rand.Text())
	if _, err = srv.admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE "+srv.template+" STRATEGY "+srv.strategy); err != nil {
		tb.Fatalf("create test database: %v", err)
	}
	tb.Cleanup(func() { srv.drop(tb, name) })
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

// server is the test server as one test process uses it, until the process ends.
type server struct {
	admin    *pgxpool.Pool // creates and drops the tests' databases
	template string
	strategy string
	// using is the session that holds the template's lock, so no other process drops it.
	using *pgx.Conn
}

// adminConns bounds server.admin: `go test` runs a process per package, each with its own.
const adminConns = 4

// shared is the process's server, opened on its first call.
//
//nolint:gochecknoglobals // one template per process, whichever test comes first
var shared = sync.OnceValues(func() (*server, error) { return openServer(os.Getenv(EnvURL)) })

func openServer(base string) (*server, error) {
	hash, err := migrationsHash()
	if err != nil {
		return nil, err
	}
	srv := &server{template: templatePrefix + hash}
	ctx, cancel := context.WithTimeout(context.Background(), templateTimeout)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(base)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", EnvURL, err)
	}
	cfg.MaxConns = adminConns
	if srv.admin, err = pgxpool.NewWithConfig(ctx, cfg); err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	// Copying the files takes less than half the time of the default, which writes every page to the
	// WAL, but pg_tde refuses it for encrypted tables.
	if err = srv.admin.QueryRow(ctx, `SELECT CASE current_setting('default_table_access_method')
		WHEN 'heap' THEN 'FILE_COPY' ELSE 'WAL_LOG' END`).Scan(&srv.strategy); err != nil {
		return nil, fmt.Errorf("read the table access method: %w", err)
	}
	if srv.using, err = useTemplate(ctx, base, srv.template); err != nil {
		return nil, err
	}
	return srv, nil
}

const (
	templatePrefix = "keikun_template_"
	// buildLock is held while a template is looked for, built or dropped.
	buildLock = `hashtextextended('kei-kun testdb template', 0)`
	// nameLock is a template's own, shared by the processes using it.
	nameLock = `hashtextextended($1, 0)`
)

// useTemplate returns a session that keeps the template database name from being dropped, having
// created it unless another process has. It is migrated under another name and renamed when complete,
// so a template that exists is whole and nothing connects to it: Postgres copies no database in use.
func useTemplate(ctx context.Context, base, name string) (_ *pgx.Conn, err error) {
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, conn.Close(ctx)) // which releases its locks
		}
	}()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(`+buildLock+`)`); err != nil {
		return nil, fmt.Errorf("lock templates: %w", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock_shared(`+nameLock+`)`, name); err != nil {
		return nil, fmt.Errorf("lock template: %w", err)
	}
	var have bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&have); err != nil {
		return nil, fmt.Errorf("look up template: %w", err)
	}
	if !have {
		if err := dropUnused(ctx, conn, name); err != nil {
			return nil, err
		}
		if err := buildTemplate(ctx, conn, base, name); err != nil {
			return nil, err
		}
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock(`+buildLock+`)`); err != nil {
		return nil, fmt.Errorf("unlock templates: %w", err)
	}
	return conn, nil
}

// dropUnused drops the templates no process uses, of other migrations than name's or left half built.
// conn holds buildLock.
func dropUnused(ctx context.Context, conn *pgx.Conn, name string) error {
	rows, err := conn.Query(ctx, `SELECT datname::text FROM pg_database WHERE starts_with(datname, $1) AND datname <> $2`, templatePrefix, name)
	if err != nil {
		return fmt.Errorf("list templates: %w", err)
	}
	others, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("list templates: %w", err)
	}
	for _, other := range others {
		var unused bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(`+nameLock+`)`, other).Scan(&unused); err != nil {
			return fmt.Errorf("lock template %s: %w", other, err)
		}
		if !unused {
			continue
		}
		if _, err := conn.Exec(ctx, "DROP DATABASE "+pgx.Identifier{other}.Sanitize()+" WITH (FORCE)"); err != nil {
			return fmt.Errorf("drop template %s: %w", other, err)
		}
		if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock(`+nameLock+`)`, other); err != nil {
			return fmt.Errorf("unlock template %s: %w", other, err)
		}
	}
	return nil
}

// buildTemplate creates and migrates the template name. conn holds buildLock.
func buildTemplate(ctx context.Context, conn *pgx.Conn, base, name string) error {
	building := name + "_building"
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+building); err != nil {
		return fmt.Errorf("create template: %w", err)
	}
	if err := migrate(ctx, base, building); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+building+" RENAME TO "+name); err != nil {
		return fmt.Errorf("finish template: %w", err)
	}
	return nil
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

// drop drops a test's database. FORCE: the test may leave a connection of its own open.
func (s *server) drop(tb testing.TB, name string) {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	if _, err := s.admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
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
