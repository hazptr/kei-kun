// Package extannouncetest writes announcement outbox rows for tests outside the module (the
// /status row's bounds need rows of exact shapes); tests only.
package extannouncetest

import (
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
)

// Waiting stores an unsent outbox row of url for the change changeID, created now by the
// database's clock, with no changes, its channel waiting until next after attempts failures of
// lastError.
func Waiting(tb testing.TB, pool *pgxpool.Pool, guild snowflake.ID, changeID int64, url string, next time.Time,
	attempts int, lastError string,
) {
	tb.Helper()
	if _, err := pool.Exec(tb.Context(), `INSERT INTO extannounce_posts
		(guild_id, change_id, url, created_at, diff, next_at, attempts, last_error)
		VALUES ($1, $2, $3, now(), '{"changes":[]}', $4, $5, $6)`,
		db.ID64(guild), changeID, url, next, attempts, lastError); err != nil {
		tb.Fatal(err)
	}
}
