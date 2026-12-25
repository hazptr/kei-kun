package db_test

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/hazptr/kei-kun/internal/testdb"
)

// testDataMigration runs migration v over the rows of a database at the version before it, takes it back
// and runs it again; check looks at the rows after each run.
func testDataMigration(t *testing.T, v int64, rows string, check func(t *testing.T, pool *pgxpool.Pool)) {
	t.Helper()
	pool := openURL(t, testdb.URL(t))
	sqlDB := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = sqlDB.Close() }) // the pool closes the connections
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS("migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(t.Context(), v-1); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := p.UpTo(t.Context(), v); err != nil {
			t.Fatal(err)
		}
		check(t, pool)
		if _, err := p.DownTo(t.Context(), v-1); err != nil {
			t.Fatal(err)
		}
	}
}

// wantText compares the text query returns.
func wantText(t *testing.T, pool *pgxpool.Pool, query, want string) {
	t.Helper()
	var got string
	if err := pool.QueryRow(t.Context(), query).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("%s = %s, want %s", query, got, want)
	}
}

// TestMigrateMemberEventsNames (00070): a row without folded names gets them, one with them keeps them, and
// none can be without.
func TestMigrateMemberEventsNames(t *testing.T) {
	t.Parallel()
	testDataMigration(t, 70, `
		INSERT INTO member_events (guild_id, user_id, kind, username, global_name, nick, names_folded, event_at) VALUES
			(1, 10, 'joined', 'Anna', NULL, 'Bee', NULL, now()),
			(1, 11, 'joined', 'Carl', NULL, NULL, 'folded', now())`,
		func(t *testing.T, pool *pgxpool.Pool) {
			t.Helper()
			wantText(t, pool, `SELECT string_agg(names_folded, ',' ORDER BY user_id) FROM member_events`, "anna bee,folded")
			wantText(t, pool, `SELECT is_nullable FROM information_schema.columns
				WHERE table_schema = current_schema() AND table_name = 'member_events' AND column_name = 'names_folded'`, "NO")
		})
}

// TestMigrateFilingReason (00071): a filing waiting as untrusted waits as not_allowed; other reasons stay.
func TestMigrateFilingReason(t *testing.T) {
	t.Parallel()
	testDataMigration(t, 71, `
		INSERT INTO github_filings (guild_id, number, draft_id, user_id, repo_id, repo, file, form, account_id, title, body,
			labels, assignees, issue_type, mark, repeat_hash, reason, submitted_at, next_at)
		SELECT 1, n, 'd' || n, 10, 20, 'o/r', 'f.yml', 'Form', 30, 'Title', 'Body', '{}', '{}', '', decode(lpad(n::text, 32, '0'), 'hex'), '',
			reason, now(), now()
		FROM (VALUES (1, 'untrusted'), (2, 'offline'), (3, '')) AS f (n, reason)`,
		func(t *testing.T, pool *pgxpool.Pool) {
			t.Helper()
			wantText(t, pool, `SELECT string_agg(reason, ',' ORDER BY number) FROM github_filings`, "not_allowed,offline,")
		})
}
