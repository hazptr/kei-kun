package dashboard

import (
	"math"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// auditDistribution is how a seeded dashboard_audit spreads across servers: the bound server's
// rows are the indexes [start, start+count), every other row is another server's (one the
// deployment was bound to before or after).
type auditDistribution struct {
	name         string
	start, count int
}

// TestScaleAuditList checks the audit list's plans on a seeded dashboard_audit (ADR 0013 §15.4):
// 400,000 rows, about four years at the most the ADR expects, across 20 members, in two
// distributions: the bound server's 300,000 rows after another server's 100,000, and the bound
// server's 2,000 rows in the middle of another server's. The newest page, the deepest, one
// member's, a date range (its id bounds and the page) and a member's date range each read a page
// through the named index, in the plan for their values and in the generic plan a reused
// statement may get. The section and failed filters have no index of their own (§10): a hit walks
// the bound server's id index until a page is found, reading the page over the filter's share of
// rows. A section that matches nothing reads every row of the bound server through the index, or,
// when the planner expects no match, the whole table in one sequential scan; db.Read bounds it.
func TestScaleAuditList(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	for _, dist := range []auditDistribution{
		{"bound after another", 100_000, 300_000},
		{"few rows in the middle", 200_000, 2_000},
	} {
		t.Run(dist.name, func(t *testing.T) {
			t.Parallel()
			scaleAuditList(t, dist)
		})
	}
}

// scaleAuditList seeds dist and checks each list query's plan on it.
func scaleAuditList(t *testing.T, dist auditDistribution) {
	t.Helper()
	pool := testdb.Pool(t)
	const (
		rows, users, guild = 400_000, 20, 7
		limit              = 51 // a page and the row that tells whether there is another
		step               = 5 * time.Minute
		failedEvery        = 97
		// The index's descent and leaf pages, the heap pages of 51 rows, with room.
		maxBuffers = 80
	)
	base := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	sections := []any{"mod", "settings", "modlog", nil}
	testdb.Seed(t, pool, "dashboard_audit",
		[]string{"guild_id", "user_id", "method", "route", "section", "status", "summary", "at"}, rows,
		func(i int) []any {
			status := 200
			if i%failedEvery == 0 {
				status = 403
			}
			g := int64(guild - 1)
			if i >= dist.start && i < dist.start+dist.count {
				g = guild
			}
			return []any{
				g, int64(1 + i%users), "PATCH", "/api/m/settings/groups/{group}", sections[i%len(sections)],
				status, "settings antispam: revision 9: dup_timeout", base.Add(time.Duration(i) * step),
			}
		})
	list, byUser := generatedQuery(t, "listAudit"), generatedQuery(t, "listAuditByUser")
	first, last := generatedQuery(t, "auditFirstIDFrom"), generatedQuery(t, "auditLastIDBefore")
	// Ids are the row's index plus 1. A range a third of the way into the bound server's rows:
	// a month, or a third of its rows if fewer.
	firstID := int64(dist.start + 1)
	rangeStart := dist.start + dist.count/3
	rangeLen := min(30*24*int(time.Hour/step), dist.count/3)
	from := base.Add(time.Duration(rangeStart) * step)
	to := base.Add(time.Duration(rangeStart+rangeLen) * step)
	rangeBefore := int64(rangeStart + rangeLen + 1)
	str := func(s string) *string { return &s }
	tests := []struct {
		name, query, index string
		args               []any
		maxRead            int  // rows read from dashboard_audit at most
		page               bool // a page's reads: also at most maxBuffers buffers
		seqOK              bool // a sequential scan instead of the index is allowed
	}{
		{"newest", list, "dashboard_audit_id_idx", []any{[]int64{guild}, int64(math.MaxInt64), (*string)(nil), false, limit}, limit, true, false},
		{"deepest", list, "dashboard_audit_id_idx", []any{[]int64{guild}, firstID + 30, (*string)(nil), false, limit}, limit, true, false},
		{"range", list, "dashboard_audit_id_idx", []any{[]int64{guild}, rangeBefore, (*string)(nil), false, limit}, limit, true, false},
		{"member", byUser, "dashboard_audit_user_idx", []any{[]int64{guild}, int64(7), int64(math.MaxInt64), (*string)(nil), false, limit}, limit, true, false},
		{"member deepest", byUser, "dashboard_audit_user_idx", []any{[]int64{guild}, int64(7), firstID + 600, (*string)(nil), false, limit}, limit, true, false},
		{"member range", byUser, "dashboard_audit_user_idx", []any{[]int64{guild}, int64(7), rangeBefore, (*string)(nil), false, limit}, limit, true, false},
		{"range start", first, "dashboard_audit_at", []any{int64(guild), from}, limit, true, false},
		{"range end", last, "dashboard_audit_at", []any{int64(guild), to}, limit, true, false},
		// One row in len(sections) is "modlog", one in failedEvery failed: a page reads the page
		// over that share of the bound server's rows, or all of them if fewer match.
		{
			"section", list, "dashboard_audit_id_idx",
			[]any{[]int64{guild}, int64(math.MaxInt64), str("modlog"), false, limit},
			min(limit*len(sections), dist.count), false, false,
		},
		{
			"failed", list, "dashboard_audit_id_idx",
			[]any{[]int64{guild}, int64(math.MaxInt64), (*string)(nil), true, limit},
			min(limit*failedEvery, dist.count), false, false,
		},
		{
			"section miss", list, "dashboard_audit_id_idx",
			[]any{[]int64{guild}, int64(math.MaxInt64), str("nothing"), false, limit},
			rows, false, true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := db.Read(t.Context(), pool, func(q db.DBTX) error {
				for _, e := range []struct {
					kind    string
					explain func(testing.TB, db.DBTX, string, ...any) testdb.Plan
				}{{"custom", testdb.Explain}, {"generic", testdb.ExplainGeneric}} {
					p := e.explain(t, q, tt.query, tt.args...)
					read := p.RowsRead("dashboard_audit")
					t.Logf("%s plan: rows read %d, buffers %d\n%s", e.kind, read, p.Buffers(), p.JSON)
					seq := p.SeqScans("dashboard_audit")
					if (seq != 0 && !tt.seqOK) || (seq == 0 && !p.UsesIndex(tt.index)) || read > int64(tt.maxRead) ||
						(tt.page && p.Buffers() > maxBuffers) {
						t.Errorf("%s: seq scans %d, %s %v, rows read %d (at most %d), buffers %d\n%s", e.kind,
							seq, tt.index, p.UsesIndex(tt.index), read, tt.maxRead, p.Buffers(), p.JSON)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// generatedQuery is the SQL sqlc generated for the named query.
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
