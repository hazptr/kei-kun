package testdb_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// planJSON is EXPLAIN (ANALYZE, FORMAT JSON) output trimmed to the fields a check reads: a limit
// over a nested loop whose inner index scan ran 3 times, and a bitmap scan with removed rows; the
// root's block counts cover the whole tree.
const planJSON = `[{"Plan": {"Node Type": "Limit", "Actual Rows": 10, "Actual Loops": 1,
	"Shared Hit Blocks": 7, "Shared Read Blocks": 2, "Plans": [
	{"Node Type": "Nested Loop", "Actual Rows": 10, "Actual Loops": 1, "Plans": [
		{"Node Type": "Seq Scan", "Relation Name": "small", "Actual Rows": 3, "Actual Loops": 1,
			"Rows Removed by Filter": 7},
		{"Node Type": "Index Scan", "Relation Name": "big", "Index Name": "big_pkey",
			"Actual Rows": 2, "Actual Loops": 3, "Rows Removed by Filter": 1}]},
	{"Node Type": "Bitmap Heap Scan", "Relation Name": "big", "Actual Rows": 4, "Actual Loops": 1,
		"Rows Removed by Index Recheck": 5, "Rows Removed by Filter": 6, "Plans": [
		{"Node Type": "Bitmap Index Scan", "Index Name": "big_trgm", "Actual Rows": 15, "Actual Loops": 1}]},
	{"Node Type": "Parallel Seq Scan", "Relation Name": "small", "Actual Rows": 0, "Actual Loops": 0}]},
	"Planning Time": 0.1, "Execution Time": 0.2}]`

func TestParsePlan(t *testing.T) {
	t.Parallel()
	p, err := testdb.ParsePlan([]byte(planJSON))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(p.Nodes()); got != 7 {
		t.Errorf("%d nodes, want 7", got)
	}
	if p.Root.Type != "Limit" || p.JSON != planJSON {
		t.Errorf("root %q", p.Root.Type)
	}
	for _, tt := range []struct {
		index string
		want  bool
	}{{"big_pkey", true}, {"big_trgm", true}, {"small_pkey", false}} {
		if got := p.UsesIndex(tt.index); got != tt.want {
			t.Errorf("UsesIndex(%q) = %v", tt.index, got)
		}
	}
	if got := p.Buffers(); got != 9 {
		t.Errorf("Buffers = %d, want 9", got)
	}
	if got := p.SeqScans("small"); got != 2 {
		t.Errorf("SeqScans(small) = %d, want 2", got)
	}
	if got := p.SeqScans("big"); got != 0 {
		t.Errorf("SeqScans(big) = %d, want 0", got)
	}
	// big: (2+1)*3 from the index scan, 4+5+6 from the bitmap heap scan.
	if got := p.RowsRead("big"); got != 24 {
		t.Errorf("RowsRead(big) = %d, want 24", got)
	}
	if got := p.RowsRead("small"); got != 10 {
		t.Errorf("RowsRead(small) = %d, want 10", got)
	}
	for _, bad := range []string{``, `{}`, `[]`, `[{}]`, `[{"Plan":{}},{"Plan":{}}]`} {
		if _, err := testdb.ParsePlan([]byte(bad)); err == nil {
			t.Errorf("ParsePlan(%q) succeeded", bad)
		}
	}
}

// TestTrigramExtension: pg_trgm is there for every test schema, and an index written with the
// schema-qualified operator class builds under a search_path without public.
func TestTrigramExtension(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	var path string
	if err := pool.QueryRow(ctx, `SHOW search_path`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	if path == "public" || path == `"$user", public` {
		t.Fatalf("search_path %q: want the test's own schema only", path)
	}
	for _, q := range []string{
		`CREATE TABLE trgm_probe (id bigint PRIMARY KEY, body text NOT NULL)`,
		`CREATE INDEX trgm_probe_body ON trgm_probe USING gin (body public.gin_trgm_ops)`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var sim float32
	if err := pool.QueryRow(ctx, `SELECT public.similarity('spammer', 'spam')`).Scan(&sim); err != nil || sim <= 0 {
		t.Errorf("similarity = %v, %v", sim, err)
	}
}

// probe is a history-shaped table: an identity key, the guild every list filters by, a time with
// the guild's keyset index on (time, identity), and an unindexed note. Row i is at probeStart plus
// i seconds. Rows go round guilds 1 to guilds in turn, as rows of
// earlier bindings stay keyed by their guild (ADR 0012).
func probe(tb testing.TB, pool *pgxpool.Pool, rows, guilds int) {
	tb.Helper()
	for _, q := range []string{
		`CREATE TABLE list_probe (id bigint PRIMARY KEY, guild_id bigint NOT NULL, at timestamptz NOT NULL, note text NOT NULL)`,
		`CREATE INDEX list_probe_guild_at ON list_probe (guild_id, at DESC, id DESC)`,
	} {
		if _, err := pool.Exec(tb.Context(), q); err != nil {
			tb.Fatal(err)
		}
	}
	testdb.Seed(tb, pool, "list_probe", []string{"id", "guild_id", "at", "note"}, rows, func(i int) []any {
		return []any{int64(i + 1), int64(1 + i%guilds), probeAt(int64(i + 1)), "note " + strconv.Itoa(i)}
	})
}

// probeAt is the time of the row with id.
func probeAt(id int64) time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(id-1) * time.Second)
}

// keysetQuery is a list continued by time with the identity as tie-break (ADR 0013 §3): the
// guild's page after the cursor's (at, id).
const keysetQuery = `SELECT id FROM list_probe WHERE guild_id = $1 AND (at, id) < ($2, $3)
	ORDER BY at DESC, id DESC LIMIT $4`

// TestSeedAndExplain: Seed fills and analyzes the table; Explain reports a keyset page as an index
// scan reading about a page, and an unindexed filter as the sequential scan it is.
func TestSeedAndExplain(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ctx := t.Context()
	const rows = 20_000
	probe(t, pool, rows, 1)

	var n, analyzed int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM list_probe`).Scan(&n); err != nil || n != rows {
		t.Fatalf("seeded %d rows (%v), want %d", n, err, rows)
	}
	if err := pool.QueryRow(ctx, `SELECT reltuples::bigint FROM pg_class WHERE oid = 'list_probe'::regclass`).Scan(&analyzed); err != nil ||
		analyzed != rows {
		t.Errorf("reltuples %d (%v): not analyzed", analyzed, err)
	}

	err := db.Read(ctx, pool, func(q db.DBTX) error {
		page := testdb.Explain(t, q, `SELECT id FROM list_probe WHERE id < $1 ORDER BY id DESC LIMIT $2`, int64(rows/2), 50)
		if !page.UsesIndex("list_probe_pkey") || page.SeqScans("list_probe") != 0 || page.RowsRead("list_probe") > 51 {
			t.Errorf("keyset page: index %v, seq scans %d, rows read %d\n%s", page.UsesIndex("list_probe_pkey"),
				page.SeqScans("list_probe"), page.RowsRead("list_probe"), page.JSON)
		}
		if page.Buffers() <= 0 {
			t.Errorf("keyset page: no buffers counted\n%s", page.JSON)
		}
		generic := testdb.ExplainGeneric(t, q, keysetQuery, int64(1), probeAt(rows/2), int64(rows/2), 50)
		if !strings.Contains(generic.JSON, "$1") || generic.SeqScans("list_probe") != 0 || generic.RowsRead("list_probe") != 50 {
			t.Errorf("generic keyset page: not generic, or seq scans %d, rows read %d\n%s",
				generic.SeqScans("list_probe"), generic.RowsRead("list_probe"), generic.JSON)
		}
		scan := testdb.Explain(t, q, `SELECT count(*) FROM list_probe WHERE note = 'none'`)
		if scan.SeqScans("list_probe") == 0 || scan.RowsRead("list_probe") != rows {
			t.Errorf("unindexed filter: seq scans %d, rows read %d\n%s", scan.SeqScans("list_probe"),
				scan.RowsRead("list_probe"), scan.JSON)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestExplainTimeout: a transaction's statement timeout doesn't end an explained statement, and applies again
// after it.
func TestExplainTimeout(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	err := db.Read(t.Context(), pool, func(q db.DBTX) error {
		if _, err := q.Exec(t.Context(), `SET LOCAL statement_timeout = 200`); err != nil {
			return err
		}
		testdb.Explain(t, q, `SELECT pg_sleep($1::float8)`, 0.4)
		testdb.ExplainGeneric(t, q, `SELECT pg_sleep($1::float8)`, 0.4)
		_, err := q.Exec(t.Context(), `SELECT pg_sleep(30)`)
		return err
	})
	if !errors.Is(err, db.ErrReadTimeout) {
		t.Errorf("a statement after them: %v, want db.ErrReadTimeout", err)
	}
}

// TestScaleKeyset: at a million rows spread over ten guilds, one guild's newest page, one in the
// middle and the deepest each read a page through the guild's index, never the table, in the
// plan for their values and in the generic plan a reused statement may get. A query the index
// can't bound by the cursor (the comparison written as at < $2 OR (at = $2 AND id < $3) reads
// about 50,000 rows for the middle page) fails the bounds.
func TestScaleKeyset(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	pool := testdb.Pool(t)
	const rows, guilds, guild = 1_000_000, 10, 3
	probe(t, pool, rows, guilds)
	const (
		limit = 50
		// The index's descent and leaf pages for 50 entries, the heap pages holding 50 rows ten
		// rows apart, with room.
		maxBuffers = 20
	)
	tests := []struct {
		name   string
		cursor int64 // the id of the cursor's row
	}{
		{"newest", rows + 1},
		{"middle", rows / 2},
		{"last", 500}, // 50 rows left: with a few more, the plan may read them all and sort
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := db.Read(t.Context(), pool, func(q db.DBTX) error {
				for _, e := range []struct {
					kind    string
					explain func(testing.TB, db.DBTX, string, ...any) testdb.Plan
				}{{"custom", testdb.Explain}, {"generic", testdb.ExplainGeneric}} {
					p := e.explain(t, q, keysetQuery, int64(guild), probeAt(tt.cursor), tt.cursor, limit)
					if !p.UsesIndex("list_probe_guild_at") || p.SeqScans("list_probe") != 0 ||
						p.RowsRead("list_probe") > limit || p.Buffers() > maxBuffers {
						t.Errorf("%s: list_probe_guild_at %v, seq scans %d, rows read %d, buffers %d\n%s", e.kind,
							p.UsesIndex("list_probe_guild_at"), p.SeqScans("list_probe"), p.RowsRead("list_probe"), p.Buffers(), p.JSON)
					}
					t.Logf("%s plan: rows read %d, buffers %d\n%s", e.kind, p.RowsRead("list_probe"), p.Buffers(), p.JSON)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
