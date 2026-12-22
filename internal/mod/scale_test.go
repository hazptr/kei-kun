package mod

import (
	"context"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// queryOf keeps the last query run through it.
type queryOf struct {
	db.DBTX
	sql  string
	args []any
}

func (q *queryOf) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql, q.args = sql, args
	return q.DBTX.Query(ctx, sql, args...)
}

// TestScaleChannelActions: the history's pages are read newest first through an index, no more rows
// than the page and those the filter leaves out before it, of 100,000 actions (some 130 a day for two years).
func TestScaleChannelActions(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	const (
		rows     = 100_000
		channels = 200
		mods     = 20
		limit    = 51
	)
	pool := testdb.Pool(t)
	newest := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	cols := []string{"guild_id", "channel_id", "action", "moderator_id", "source", "state", "details", "created_at", "finished_at"}
	testdb.Seed(t, pool, "mod_channel_actions", cols, rows, func(i int) []any {
		at := newest.Add(time.Duration(i-rows) * 11 * time.Minute)
		action := ActionPurge
		if i%3 == 0 {
			action = ActionSlowmode
		}
		return []any{int64(discordtest.GuildID), int64(1000 + i%channels), action, int64(100 + i%mods), "bot", StateDone, map[string]any{}, at, at}
	})
	all := make([]snowflake.ID, channels)
	for i := range all {
		all[i] = snowflake.ID(1000 + i)
	}
	everyone := visibility{all: true}
	const table = "mod_channel_actions"
	for _, tt := range []struct {
		name string
		f    actionFilter
		vis  visibility
		read int64 // at most
	}{
		{"newest", actionFilter{}, everyone, limit},
		{"some channels visible", actionFilter{}, visibility{sees: all[:20]}, limit * channels / 20 * 2},
		{"deep", actionFilter{before: rows / 2}, everyone, limit},
		{"a channel", actionFilter{channels: all[:1]}, everyone, limit * channels},
		{"a moderator", actionFilter{moderators: []snowflake.ID{100}}, everyone, limit * mods},
		{"slowmodes", actionFilter{actions: []string{ActionSlowmode}}, everyone, limit * 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.f.limit = limit
			if err := db.Read(t.Context(), pool, func(q db.DBTX) error {
				seen := &queryOf{DBTX: q}
				got, err := listActions(t.Context(), seen, discordtest.GuildID, tt.f, tt.vis)
				if err != nil {
					return err
				}
				if len(got) != limit {
					t.Errorf("%d rows, want %d", len(got), limit)
				}
				p := testdb.Explain(t, q, seen.sql, seen.args...)
				t.Logf("read %d, buffers %d", p.RowsRead(table), p.Buffers())
				if p.SeqScans(table) != 0 || p.RowsRead(table) > tt.read {
					t.Errorf("read %d of at most %d:\n%s", p.RowsRead(table), tt.read, p.JSON)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
