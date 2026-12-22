package testdb_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/testdb"
)

func TestPoolsAreIsolated(t *testing.T) {
	t.Parallel()
	a, b := testdb.Pool(t), testdb.Pool(t)
	ctx := t.Context()
	if _, err := a.Exec(ctx, `INSERT INTO case_counters (guild_id, last_number) VALUES (1, 41)`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := b.QueryRow(ctx, `SELECT count(*) FROM case_counters`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("second pool sees %d rows (err %v), want 0", n, err)
	}
}

func TestDatabaseDroppedAfterTest(t *testing.T) {
	t.Parallel()
	var name string
	// The parent's cleanup runs once the subtest and its own cleanups have finished.
	t.Cleanup(func() {
		if name == "" {
			return // the subtest skipped or failed
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, os.Getenv(testdb.EnvURL))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := conn.Close(ctx); err != nil {
				t.Errorf("close connection: %v", err)
			}
		}()
		var exists bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists {
			t.Errorf("database %s still exists after its test ended", name)
		}
	})
	t.Run("inner", func(t *testing.T) {
		t.Parallel()
		pool := testdb.Pool(t)
		if err := pool.QueryRow(t.Context(), `SELECT current_database()`).Scan(&name); err != nil {
			t.Fatal(err)
		}
	})
}
