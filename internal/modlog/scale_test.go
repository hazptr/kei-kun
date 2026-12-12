package modlog

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestScalePurgePlans checks the purge batches' plans on tables seeded to production size (ADR
// 0013 §15.4): each batch reads its rows through the primary key, never the whole table, however
// many rows are past the cutoff. Seeding is slow, so it runs only with KEIKUN_TEST_SCALE set
// (`make test-scale`). It moves to testdb's plan helpers when those land.
func TestScalePurgePlans(t *testing.T) {
	t.Parallel()
	if os.Getenv("KEIKUN_TEST_SCALE") == "" {
		t.Skip("KEIKUN_TEST_SCALE not set; run `make test-scale`")
	}
	pool := testdb.Pool(t)
	ctx := t.Context()
	const rows = 750_000
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `
		INSERT INTO message_log (guild_id, kind, message_id, channel_id, cached, content, sent_at, at)
		SELECT 1, 'deleted', g, 2, true, 'some deleted text', $1::timestamptz + g * interval '1 second',
		       $1::timestamptz + g * interval '1 second'
		FROM generate_series(1, $2) AS g`, base, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO message_cache (message_id, guild_id, channel_id, author_id, content, created_at)
		SELECT $1::bigint + g * 4194304000, 1, 2, 3, 'some text', $2::timestamptz + g * interval '1 second'
		FROM generate_series(1, $3) AS g`, int64(snowflake.New(base)), base, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO member_events (guild_id, user_id, kind, username, event_at, at)
		SELECT 1, g, 'joined', 'someone', $1::timestamptz + g * interval '1 second', $1::timestamptz + g * interval '1 second'
		FROM generate_series(1, $2) AS g`, base, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE message_log; ANALYZE message_cache; ANALYZE member_events`); err != nil {
		t.Fatal(err)
	}
	// Nine tenths of each table past the cutoff: the case that turned IN (...) into a hash join
	// over a sequential scan.
	cutoff := base.Add(rows * 9 / 10 * time.Second)
	tests := []struct {
		name, query, table, index string
		below                     int64
	}{
		{"message log", "purgeMessageLogBatch", "message_log", "message_log_pkey", rows * 9 / 10},
		{"message cache", "purgeMessagesBatch", "message_cache", "message_cache_pkey", int64(snowflake.New(cutoff))},
		{"member events", "purgeMemberEventsBatch", "member_events", "member_events_pkey", rows * 9 / 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }() // EXPLAIN ANALYZE deletes; keep the table
			var out []byte
			if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+generatedQuery(t, tt.query),
				tt.below, purgeBatch).Scan(&out); err != nil {
				t.Fatal(err)
			}
			var doc []struct{ Plan planNode }
			if err := json.Unmarshal(out, &doc); err != nil || len(doc) != 1 {
				t.Fatalf("plan: %v", err)
			}
			var read float64
			usesIndex := false
			for _, n := range doc[0].Plan.all() {
				if n.Relation != tt.table {
					continue
				}
				if strings.HasSuffix(n.Type, "Seq Scan") {
					t.Errorf("%s scanned sequentially:\n%s", tt.table, out)
				}
				usesIndex = usesIndex || n.Index == tt.index
				read += (n.ActualRows + n.RemovedByFilter) * max(n.Loops, 1)
			}
			if !usesIndex {
				t.Errorf("plan doesn't use %s:\n%s", tt.index, out)
			}
			// The batch's ids, then the batch's rows: twice the batch.
			if read > 2*float64(purgeBatch) {
				t.Errorf("read %.0f rows of %s for a batch of %d:\n%s", read, tt.table, purgeBatch, out)
			}
			t.Logf("plan:\n%s", out)
		})
	}
}

type planNode struct {
	Type            string     `json:"Node Type"`
	Relation        string     `json:"Relation Name"`
	Index           string     `json:"Index Name"`
	ActualRows      float64    `json:"Actual Rows"`
	Loops           float64    `json:"Actual Loops"`
	RemovedByFilter float64    `json:"Rows Removed by Filter"`
	Plans           []planNode `json:"Plans"`
}

func (n planNode) all() []planNode {
	out := []planNode{n}
	for _, c := range n.Plans {
		out = append(out, c.all()...)
	}
	return out
}

// generatedQuery is the SQL sqlc generated for the named query, so the plan checked is the one
// the purge runs.
func generatedQuery(tb testing.TB, name string) string {
	tb.Helper()
	src, err := os.ReadFile("internal/queries/queries.sql.go")
	if err != nil {
		tb.Fatal(err)
	}
	m := regexp.MustCompile("(?s)const " + regexp.QuoteMeta(name) + " = `(.*?)`").FindSubmatch(src)
	if m == nil {
		tb.Fatalf("no generated query %s", name)
	}
	return string(m[1])
}
