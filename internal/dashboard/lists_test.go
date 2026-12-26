package dashboard_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// listDashboard is a dashboard on pool whose gate lets everyone through as v, with deps changed
// by over.
func listDashboard(t *testing.T, pool *pgxpool.Pool, v webapi.Viewer, over func(*dashboard.Deps)) (*dashboard.Dashboard, *logtest.Log) {
	t.Helper()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{
		BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	l := &logtest.Log{}
	var dbtx db.DBTX = noDB{}
	if pool != nil {
		dbtx = pool
	}
	deps := testDeps(t, slog.New(l), dbtx, &fakeAccess{})
	if over != nil {
		over(&deps)
	}
	d, err := dashboard.New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.SetGate(d, allow(v))
	return d, l
}

// auditSeed is one dashboard_audit row to insert.
type auditSeed struct {
	guild   snowflake.ID
	user    snowflake.ID
	section string // "" NULL
	status  int
	summary string // "" NULL
	at      time.Time
}

// seedAudit inserts rows in order, so ids follow the slice.
func seedAudit(t *testing.T, pool *pgxpool.Pool, rows []auditSeed) {
	t.Helper()
	for _, r := range rows {
		var section, summary *string
		if r.section != "" {
			section = &r.section
		}
		if r.summary != "" {
			summary = &r.summary
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO dashboard_audit (guild_id, user_id, method, route, section, status, summary, at)
			VALUES ($1, $2, 'POST', '/api/m/x/y', $3, $4, $5, $6)`,
			int64(r.guild), int64(r.user), section, r.status, summary, r.at); err != nil {
			t.Fatal(err)
		}
	}
}

// getPage sends GET target and decodes a page of T, failing unless the status is 200.
func getPage[T any](t *testing.T, d *dashboard.Dashboard, target string) webapi.Page[T] {
	t.Helper()
	rec := do(t, d, http.MethodGet, target, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", target, rec.Code, rec.Body)
	}
	var p webapi.Page[T]
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	if p.Items == nil {
		t.Fatalf("GET %s: items null: %s", target, rec.Body)
	}
	return p
}

// summaries pages through target with limit, following next to the end, and returns every
// row's summary in order; it fails if a page is over the limit or a next is missing or extra.
func summaries(t *testing.T, d *dashboard.Dashboard, target string, limit int) []string {
	t.Helper()
	var out []string
	next := ""
	for range 100 {
		u, err := url.Parse(target)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set("limit", fmt.Sprint(limit))
		if next != "" {
			q.Set("before", next)
		}
		u.RawQuery = q.Encode()
		p := getPage[dashboard.AuditEntry](t, d, u.String())
		if len(p.Items) > limit || (p.Next != "" && len(p.Items) != limit) {
			t.Fatalf("%s: %d rows, next %q", u, len(p.Items), p.Next)
		}
		for i := range p.Items {
			e := &p.Items[i]
			out = append(out, e.Summary)
		}
		if p.Next == "" {
			return out
		}
		next = p.Next
	}
	t.Fatal("no last page")
	return nil
}

// TestAuditList: the audit trail of the bound server, newest first by id, each filter alone and
// combined, and the keyset across pages: at every page size the pages together are the
// filtered list once, in order, the last with no next.
func TestAuditList(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	day := func(n int) time.Time { return base.Add(time.Duration(n) * 24 * time.Hour) }
	seedAudit(t, pool, []auditSeed{
		{testGuild, 1, "", 303, "a", day(0)},
		{testGuild, 2, "mod", 200, "b", day(1)},
		{testGuild + 1, 1, "mod", 200, "other guild", day(1)},
		{testGuild, 1, "mod", 403, "c", day(2)},
		{testGuild, 2, "settings", 200, "d", day(3)},
		{testGuild, 1, "settings", 500, "e", day(4)},
		{testGuild, 2, "", 303, "f", day(5)},
		{testGuild, 1, "mod", 200, "g", day(6)},
	})
	d, _ := listDashboard(t, pool, webapi.Viewer{UserID: 9, Name: "ann"}, nil)
	from, to := day(2).Format(time.RFC3339), day(5).Format(time.RFC3339)
	tests := []struct {
		query string
		want  []string
	}{
		{"", []string{"g", "f", "e", "d", "c", "b", "a"}},
		{"user=1", []string{"g", "e", "c", "a"}},
		{"section=mod", []string{"g", "c", "b"}},
		{"section=nothing", nil},
		{"failed=true", []string{"e", "c"}},
		{"failed=false", []string{"g", "f", "e", "d", "c", "b", "a"}},
		{"from=" + from, []string{"g", "f", "e", "d", "c"}},
		{"to=" + to, []string{"e", "d", "c", "b", "a"}},
		{"from=" + from + "&to=" + to, []string{"e", "d", "c"}},
		{"from=" + day(7).Format(time.RFC3339), nil},
		{"to=" + base.Format(time.RFC3339), nil},
		{"user=1&failed=true", []string{"e", "c"}},
		{"user=2&section=settings&from=" + from, []string{"d"}},
		{"user=1&from=" + from + "&to=" + to, []string{"e", "c"}},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			t.Parallel()
			for _, limit := range []int{1, 2, 3, 100} {
				got := summaries(t, d, dashboard.PathAudit+"?"+tt.query, limit)
				if !slices.Equal(got, tt.want) {
					t.Errorf("limit %d: %v, want %v", limit, got, tt.want)
				}
			}
		})
	}

	p := getPage[dashboard.AuditEntry](t, d, dashboard.PathAudit+"?limit=2")
	if len(p.Items) != 2 || p.Next == "" {
		t.Fatalf("first page %+v", p)
	}
	g, f := p.Items[0], p.Items[1]
	if g.UserID != 1 || g.Method != http.MethodPost || g.Route != "/api/m/x/y" || g.Section != "mod" ||
		g.Status != 200 || g.Summary != "g" || !g.At.Equal(day(6)) || g.ID <= f.ID || f.Section != "" {
		t.Errorf("rows %+v, %+v", g, f)
	}
	// The people the page names: its rows' members, each once.
	rec := do(t, d, http.MethodGet, dashboard.PathAudit+"?limit=2", nil)
	var audit dashboard.Audit
	if err := json.Unmarshal(rec.Body.Bytes(), &audit); err != nil {
		t.Fatal(err)
	}
	if len(audit.People) != 2 || audit.People[1].ID != 1 || audit.People[2].ID != 2 {
		t.Errorf("people %+v, want users 1 and 2", audit.People)
	}
	var c struct {
		ID int64 `json:"id"`
	}
	if err := webapi.DecodeCursor(p.Next, &c); err != nil || c.ID != f.ID {
		t.Errorf("next %q = %+v (%v), want the last row's id %d", p.Next, c, err, f.ID)
	}
}

// TestAuditListLimitDefault: without ?limit= a page holds 50 rows.
func TestAuditListLimitDefault(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	rows := make([]auditSeed, 51)
	for i := range rows {
		rows[i] = auditSeed{testGuild, 1, "mod", 200, fmt.Sprint(i), time.Date(2026, 12, 1, 0, i, 0, 0, time.UTC)}
	}
	seedAudit(t, pool, rows)
	d, _ := listDashboard(t, pool, webapi.Viewer{UserID: 9}, nil)
	p := getPage[dashboard.AuditEntry](t, d, dashboard.PathAudit)
	if len(p.Items) != webapi.DefaultLimit || p.Next == "" || p.Items[0].Summary != "50" {
		t.Errorf("%d rows, next %q, first %+v", len(p.Items), p.Next, p.Items[0])
	}
	if second := getPage[dashboard.AuditEntry](t, d, dashboard.PathAudit+"?before="+p.Next); len(second.Items) != 1 || second.Next != "" {
		t.Errorf("second page %+v", second)
	}
}

// TestAuditListRefusals: a parameter the list doesn't take, one given twice or a bad value is
// 400 bad_request naming it; a bad cursor is bad_cursor. Nothing is read.
func TestAuditListRefusals(t *testing.T) {
	t.Parallel()
	d, _ := listDashboard(t, nil, webapi.Viewer{UserID: 9}, nil)
	tests := []struct {
		query, code, msg string
	}{
		{"q=x", "bad_request", "Unknown parameter: q."},
		{strings.Repeat("é", 64) + "=x", "bad_request", "Unknown parameter: " + strings.Repeat("é", 64) + "."},
		{strings.Repeat("é", 65) + "=x", "bad_request", "Unknown parameter: " + strings.Repeat("é", 64) + "…."},
		{"user=1&user=2", "bad_request", "Invalid parameter: user."},
		{"user=abc", "bad_request", "Invalid parameter: user."},
		{"user=0", "bad_request", "Invalid parameter: user."},
		{"user=", "bad_request", "Invalid parameter: user."},
		{"section=Mod", "bad_request", "Invalid parameter: section."},
		{"section=" + strings.Repeat("a", 65), "bad_request", "Invalid parameter: section."},
		{"failed=1", "bad_request", "Invalid parameter: failed."},
		{"from=2026-12-01", "bad_request", "Invalid parameter: from."},
		{"to=yesterday", "bad_request", "Invalid parameter: to."},
		{"from=2026-12-02T00:00:00Z&to=2026-12-02T00:00:00Z", "bad_request", "From must be before To."},
		{"from=2026-12-03T00:00:00Z&to=2026-12-02T00:00:00Z", "bad_request", "From must be before To."},
		{"before=xyz", "bad_cursor", "Invalid cursor."},
		{"before=" + webapi.Cursor(struct {
			N int `json:"n"`
		}{1}), "bad_cursor", "Invalid cursor."},
		{"limit=0", "bad_request", "Limit must be 1 to 100."},
		{"limit=101", "bad_request", "Limit must be 1 to 100."},
		{"%zz", "bad_request", "Invalid query."},
	}
	for _, tt := range tests {
		rec := do(t, d, http.MethodGet, dashboard.PathAudit+"?"+tt.query, nil)
		var env webapi.Envelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusBadRequest ||
			env.Error.Code != tt.code || env.Error.Message != tt.msg {
			t.Errorf("%s: %d %s", tt.query, rec.Code, rec.Body)
		}
	}
}

// TestAuditListTooBroad: a read past db.ReadTimeout is 422 too_broad.
func TestAuditListTooBroad(t *testing.T) {
	t.Parallel()
	d, logs := listDashboard(t, nil, webapi.Viewer{UserID: 9}, func(deps *dashboard.Deps) {
		deps.Read = func(context.Context, func(db.DBTX) error) error {
			return fmt.Errorf("read: %w", db.ErrReadTimeout)
		}
	})
	rec := do(t, d, http.MethodGet, dashboard.PathAudit, nil)
	var env webapi.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusUnprocessableEntity ||
		env.Error.Code != "too_broad" {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if recs := logs.Find("api request too broad"); len(recs) != 1 {
		t.Errorf("logged %+v", recs)
	}
}

// memBindingLog is a binding log in memory, in id order: BindingLog returns the given guild's
// rows below before, newest first, as binding.Store.Log does (main's adapter is tested in
// cmd/kei-kun).
type memBindingLog []dashboard.BindingEntry

func (m memBindingLog) BindingLog(_ context.Context, guild snowflake.ID, before int64, limit int) ([]dashboard.BindingEntry, error) {
	var out []dashboard.BindingEntry
	for _, e := range slices.Backward(m) {
		if e.GuildID == guild && (before == 0 || e.ID < before) && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

// TestBindingList: Admins page through the bound server's binding log, newest first; another
// server's rows aren't read. Other staff are refused 403 missing_capability before anything is read.
func TestBindingList(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	entries := memBindingLog{
		{ID: 1, At: at, Action: dashboard.BindingBound, GuildID: testGuild},
		{ID: 2, At: at.Add(time.Hour), Action: dashboard.BindingUnbound, GuildID: testGuild},
		{ID: 3, At: at.Add(2 * time.Hour), Action: dashboard.BindingBound, GuildID: 5},
		{ID: 4, At: at.Add(3 * time.Hour), Action: dashboard.BindingUnbound, GuildID: 5},
		{ID: 5, At: at.Add(4 * time.Hour), Action: dashboard.BindingAdopted, GuildID: testGuild},
	}
	admin, _ := listDashboard(t, nil, webapi.Viewer{UserID: 9, Admin: true}, func(deps *dashboard.Deps) { deps.BindingLog = entries })
	want := []dashboard.BindingEntry{entries[4], entries[1], entries[0]}
	for _, limit := range []int{1, 2, 3} {
		var got []dashboard.BindingEntry
		next := ""
		for range 10 {
			target := fmt.Sprintf("%s?limit=%d", dashboard.PathBinding, limit)
			if next != "" {
				target += "&before=" + next
			}
			p := getPage[dashboard.BindingEntry](t, admin, target)
			if len(p.Items) > limit || (p.Next != "" && len(p.Items) != limit) {
				t.Fatalf("%s: %+v", target, p)
			}
			got = append(got, p.Items...)
			if next = p.Next; next == "" {
				break
			}
		}
		if !slices.EqualFunc(got, want, func(a, b dashboard.BindingEntry) bool {
			return a.ID == b.ID && a.At.Equal(b.At) && a.Action == b.Action && a.GuildID == b.GuildID
		}) {
			t.Errorf("limit %d: %+v, want %+v", limit, got, want)
		}
	}

	staff, _ := listDashboard(t, nil, webapi.Viewer{UserID: 9}, func(deps *dashboard.Deps) {
		deps.BindingLog = failingBindingLog{t}
	})
	rec := do(t, staff, http.MethodGet, dashboard.PathBinding, nil)
	var env webapi.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusForbidden ||
		env.Error.Code != "missing_capability" {
		t.Errorf("staff: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, admin, http.MethodGet, dashboard.PathBinding+"?user=1", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown parameter: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, admin, http.MethodGet, dashboard.PathBinding+"?before=x", nil); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "bad_cursor") {
		t.Errorf("bad cursor: %d %s", rec.Code, rec.Body)
	}
}

// failingBindingLog fails the test if it is read.
type failingBindingLog struct{ t *testing.T }

func (f failingBindingLog) BindingLog(context.Context, snowflake.ID, int64, int) ([]dashboard.BindingEntry, error) {
	f.t.Error("binding log read")
	return nil, nil
}
