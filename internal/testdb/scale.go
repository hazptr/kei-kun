package testdb

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
)

// Scale tests (ADR 0013 §15.4) check a list query's plan against a table seeded to production's
// size. Seeding takes long, so they run under `make test-scale` only, which sets EnvScale; by
// convention their names start with TestScale, which is what the target runs.

// EnvScale enables the scale tests.
const EnvScale = "KEIKUN_TEST_SCALE"

// Scale skips tb unless EnvScale is set. Call it first, before seeding anything.
func Scale(tb testing.TB) {
	tb.Helper()
	if os.Getenv(EnvScale) == "" {
		tb.Skipf("%s not set; run `make test-scale`", EnvScale)
	}
}

// Seed copies n rows into table through COPY, row(i) giving the values of row i (0 to n-1) in the
// order of columns; rows are streamed, never held together. It then ANALYZEs the table, so the
// planner sees its size and distribution.
func Seed(tb testing.TB, pool *pgxpool.Pool, table string, columns []string, n int, row func(i int) []any) {
	tb.Helper()
	ctx := tb.Context()
	i := 0
	src := pgx.CopyFromFunc(func() ([]any, error) {
		if i == n {
			return nil, nil
		}
		v := row(i)
		i++
		return v, nil
	})
	got, err := pool.CopyFrom(ctx, pgx.Identifier{table}, columns, src)
	if err != nil {
		tb.Fatalf("seed %s: %v", table, err)
	}
	if got != int64(n) {
		tb.Fatalf("seed %s: copied %d rows, want %d", table, got, n)
	}
	if _, err := pool.Exec(ctx, "ANALYZE "+pgx.Identifier{table}.Sanitize()); err != nil {
		tb.Fatalf("analyze %s: %v", table, err)
	}
}

// Plan is a query's plan as EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) reports it: the tree, and the
// JSON itself for the failure message and the branch description.
type Plan struct {
	Root Node
	JSON string
}

// Node is one plan node, with the fields a shape check reads. Row counts are per loop, as
// Postgres reports them; block counts are totals, the node's children included.
type Node struct {
	Type             string  `json:"Node Type"`
	Relation         string  `json:"Relation Name"`
	Index            string  `json:"Index Name"`
	ActualRows       float64 `json:"Actual Rows"`
	Loops            float64 `json:"Actual Loops"`
	RemovedByFilter  float64 `json:"Rows Removed by Filter"`
	RemovedByRecheck float64 `json:"Rows Removed by Index Recheck"`
	SharedHit        int64   `json:"Shared Hit Blocks"`
	SharedRead       int64   `json:"Shared Read Blocks"`
	Plans            []Node  `json:"Plans"`
}

// Explain runs query with args under EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) on q (a pool, or the
// transaction of a db.Read) and returns its plan. ANALYZE runs the query, so its counts are what
// it did, not estimates. A statement timeout doesn't apply to it: a plan is judged by its rows, on however
// busy a machine. The plan is the one Postgres makes for these argument values (a custom
// plan); ExplainGeneric gives the one a reused prepared statement may get.
func Explain(tb testing.TB, q db.DBTX, query string, args ...any) Plan {
	tb.Helper()
	return explain(tb, q, query, args...)
}

// genericStatement is the prepared statement ExplainGeneric runs the query as.
const genericStatement = "testdb_generic"

// ExplainGeneric is Explain for the generic plan: the one built without the argument values,
// which a prepared statement may switch to after five executions (pgx prepares and caches every
// statement). It prepares query, sets plan_cache_mode to force_generic_plan and explains EXECUTE
// with args. q must be a transaction (a db.Read's): the setting is SET LOCAL.
func ExplainGeneric(tb testing.TB, q db.DBTX, query string, args ...any) Plan {
	tb.Helper()
	ctx := tb.Context()
	if _, err := q.Exec(ctx, "SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
		tb.Fatalf("explain generic: %v", err)
	}
	var mode string
	if err := q.QueryRow(ctx, "SELECT current_setting('plan_cache_mode')").Scan(&mode); err != nil || mode != "force_generic_plan" {
		tb.Fatalf("explain generic: plan_cache_mode %q (%v): q must be a transaction", mode, err)
	}
	if _, err := q.Exec(ctx, "PREPARE "+genericStatement+" AS "+query); err != nil {
		tb.Fatalf("explain generic: prepare: %v", err)
	}
	defer func() {
		if _, err := q.Exec(ctx, "DEALLOCATE "+genericStatement); err != nil {
			tb.Errorf("explain generic: deallocate: %v", err)
		}
	}()
	// EXPLAIN EXECUTE takes no bind parameters, so each argument goes in as a literal of its
	// parameter's type, quoted by Postgres.
	var types []string
	if err := q.QueryRow(ctx, "SELECT parameter_types::text[] FROM pg_prepared_statements WHERE name = $1",
		genericStatement).Scan(&types); err != nil {
		tb.Fatalf("explain generic: parameter types: %v", err)
	}
	if len(types) != len(args) {
		tb.Fatalf("explain generic: %d parameters, %d arguments", len(types), len(args))
	}
	lits := make([]string, len(types))
	for i, t := range types {
		var lit string
		if err := q.QueryRow(ctx, "SELECT quote_nullable($1::"+t+")", args[i]).Scan(&lit); err != nil {
			tb.Fatalf("explain generic: argument %d: %v", i+1, err)
		}
		lits[i] = lit + "::" + t
	}
	return explain(tb, q, "EXECUTE "+genericStatement+"("+strings.Join(lits, ", ")+")")
}

func explain(tb testing.TB, q db.DBTX, query string, args ...any) Plan {
	tb.Helper()
	ctx := tb.Context()
	// Only a transaction (a db.Read's) has a timeout: the pool's sessions have none.
	var timeout string
	if err := q.QueryRow(ctx, "SELECT current_setting('statement_timeout')").Scan(&timeout); err != nil {
		tb.Fatalf("explain: statement timeout: %v", err)
	}
	setTimeout := func(to string) {
		tb.Helper()
		if _, err := q.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", to); err != nil {
			tb.Fatalf("explain: statement timeout: %v", err)
		}
	}
	if timeout != "0" {
		setTimeout("0")
	}
	var out []byte
	if err := q.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&out); err != nil {
		tb.Fatalf("explain: %v", err)
	}
	if timeout != "0" {
		setTimeout(timeout)
	}
	p, err := ParsePlan(out)
	if err != nil {
		tb.Fatalf("explain: %v", err)
	}
	return p
}

// ParsePlan reads the output of EXPLAIN (FORMAT JSON): an array holding one object whose "Plan"
// is the root node.
func ParsePlan(b []byte) (Plan, error) {
	var doc []struct {
		Plan *Node `json:"Plan"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return Plan{}, fmt.Errorf("parse plan: %w", err)
	}
	if len(doc) != 1 || doc[0].Plan == nil {
		return Plan{}, fmt.Errorf("parse plan: want one plan, got %d", len(doc))
	}
	return Plan{Root: *doc[0].Plan, JSON: string(b)}, nil
}

// Nodes returns every node, depth first from the root.
func (p Plan) Nodes() []Node {
	var out []Node
	var walk func(n Node)
	walk = func(n Node) {
		out = append(out, n)
		for _, c := range n.Plans {
			walk(c)
		}
	}
	walk(p.Root)
	return out
}

// UsesIndex reports whether a node scans index (an Index Scan, Index Only Scan or Bitmap Index
// Scan).
func (p Plan) UsesIndex(index string) bool {
	for _, n := range p.Nodes() {
		if n.Index == index {
			return true
		}
	}
	return false
}

// SeqScans counts the sequential scans of table, parallel ones included.
func (p Plan) SeqScans(table string) int {
	c := 0
	for _, n := range p.Nodes() {
		if n.Relation == table && strings.HasSuffix(n.Type, "Seq Scan") {
			c++
		}
	}
	return c
}

// Buffers is the shared buffers the query touched: the root's hit and read blocks, which count
// every node below it. It counts index pages too, which RowsRead can't see: a scan that walks
// many index entries to return a page shows here.
func (p Plan) Buffers() int64 { return p.Root.SharedHit + p.Root.SharedRead }

// RowsRead is how many rows the plan's scans of table read: each scan node's returned rows plus
// those its filter and index recheck removed, times its loops. Index nodes of a bitmap scan carry
// no relation; the heap scan above them counts the rows. Index entries a scan walks past without
// fetching their rows (a condition on a later index column) aren't counted; Buffers sees them.
func (p Plan) RowsRead(table string) int64 {
	var total float64
	for _, n := range p.Nodes() {
		if n.Relation != table {
			continue
		}
		loops := max(n.Loops, 1)
		total += (n.ActualRows + n.RemovedByFilter + n.RemovedByRecheck) * loops
	}
	return int64(total + 0.5)
}

// GeneratedQuery is the SQL sqlc generated for the named query of the tested package, so the plan a
// test checks is the one the bot runs.
func GeneratedQuery(tb testing.TB, name string) string {
	tb.Helper()
	src, err := os.ReadFile(filepath.Join("internal", "queries", "queries.sql.go"))
	if err != nil {
		tb.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(src), "const "+name+" = `")
	if !ok {
		tb.Fatalf("no generated query %s", name)
	}
	q, _, _ := strings.Cut(rest, "`")
	return q
}
