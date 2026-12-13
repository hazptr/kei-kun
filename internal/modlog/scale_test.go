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

// TestScalePurgePlans checks the purge batches' plans, and a bulk delete's, on tables seeded to
// production size (ADR 0013 §15.4): each reads its rows through the primary key, never the whole
// table, however many rows are past the cutoff. Seeding is slow, so it runs only with KEIKUN_TEST_SCALE set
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
			// The batch's ids, then the batch's rows: twice the batch.
			checkPlan(t, out, tt.table, tt.index, 2*float64(purgeBatch))
			t.Logf("plan:\n%s", out)
		})
	}
	// A bulk delete of 100 cached messages (Discord's most) takes them through the primary key,
	// whatever the cache's size: it runs on a handler's 2 s bound (ADR 0014 §3). The messages are
	// past the cutoff, so the purge plans above, run alongside, lock none of them.
	t.Run("bulk delete", func(t *testing.T) {
		t.Parallel()
		ids := make([]int64, 100)
		sent := make([]time.Time, len(ids))
		for i := range ids {
			g := int64(rows - 200 + i)
			ids[i] = int64(snowflake.New(base)) + g*4194304000
			sent[i] = base.Add(time.Duration(g) * time.Second)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }() // EXPLAIN ANALYZE deletes; keep the table
		var out []byte
		if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+generatedQuery(t, "deleteMessages"),
			ids, nil, true, int64(0), int64(1), int64(2), sent).Scan(&out); err != nil {
			t.Fatal(err)
		}
		checkPlan(t, out, "message_cache", "message_cache_pkey", 2*float64(len(ids)))
		t.Logf("plan:\n%s", out)
	})
}

// checkPlan fails tb unless the plan out reads table through index, never sequentially, and reads
// at most maxRead of its rows.
func checkPlan(tb testing.TB, out []byte, table, index string, maxRead float64) {
	tb.Helper()
	var doc []struct{ Plan planNode }
	if err := json.Unmarshal(out, &doc); err != nil || len(doc) != 1 {
		tb.Fatalf("plan: %v", err)
	}
	var read float64
	usesIndex := false
	for _, n := range doc[0].Plan.all() {
		if n.Relation != table {
			continue
		}
		if strings.HasSuffix(n.Type, "Seq Scan") {
			tb.Errorf("%s scanned sequentially:\n%s", table, out)
		}
		usesIndex = usesIndex || n.Index == index
		read += (n.ActualRows + n.RemovedByFilter) * max(n.Loops, 1)
	}
	if !usesIndex {
		tb.Errorf("plan doesn't use %s:\n%s", index, out)
	}
	if read > maxRead {
		tb.Errorf("read %.0f rows of %s, want at most %.0f:\n%s", read, table, maxRead, out)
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
