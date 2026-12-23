package antispam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/antispam/internal/queries"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// hintNames names everyone by their hint.
type hintNames struct{}

func (hintNames) Resolve(_ context.Context, ids []snowflake.ID, hints map[snowflake.ID]people.Person) map[snowflake.ID]people.Person {
	out := map[snowflake.ID]people.Person{}
	for _, id := range ids {
		out[id] = hints[id]
	}
	return out
}

func hitCases(pool *pgxpool.Pool) *cases.Service {
	return cases.NewService(pool, core.Fixed(core.Shared{}), nil, nil, time.Now, slog.New(slog.DiscardHandler))
}

// hitsPage is the section on pool.
func hitsPage(pool *pgxpool.Pool) *Page {
	return NewPage(PageDeps{
		GuildID: guildID, Cases: hitCases(pool), People: hintNames{}, Now: clock,
		Read: func(ctx context.Context, fn func(q db.DBTX) error) error { return db.Read(ctx, pool, fn) },
	})
}

// getHits serves GET /hits?query.
func getHits(t *testing.T, p *Page, query string) (Hits, error) {
	t.Helper()
	s, err := webapi.Collect(p)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(e webapi.Endpoint) bool { return e.Path == PathHits })
	if i < 0 || s.Endpoints[i].Cap != CapHits || s.Endpoints[i].Kind != webapi.KindRead {
		t.Fatalf("endpoints %+v, want %s a read under %s", s.Endpoints, PathHits, CapHits)
	}
	w := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x?"+query, http.NoBody)); err != nil {
		return Hits{}, err
	}
	var out Hits
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

// addHits stores hs, the first the oldest, a day apart up to clock.
func addHits(t *testing.T, pool *pgxpool.Pool, hs ...honeypotHit) {
	t.Helper()
	for i := range hs {
		h := hs[i]
		if h.GuildID == 0 {
			h.GuildID = guildID
		}
		h.ChannelID, h.MessageID = honeypotCh, snowflake.ID(i+1)
		if err := recordHoneypotHit(t.Context(), pool, h); err != nil {
			t.Fatal(err)
		}
		at := clock().AddDate(0, 0, i+1-len(hs))
		if _, err := pool.Exec(t.Context(), `UPDATE honeypot_hits SET created_at = $1 WHERE id = (SELECT max(id) FROM honeypot_hits)`, at); err != nil {
			t.Fatal(err)
		}
	}
}

func contents(h Hits) string {
	out := make([]string, len(h.Items))
	for i := range h.Items {
		out[i] = h.Items[i].Content
	}
	return strings.Join(out, " ")
}

// TestHits: what each outcome says, the files with their links' end, and the member's newest name.
func TestHits(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	c, err := hitCases(pool).Create(t.Context(), pool, cases.New{GuildID: guildID, Action: "ban", TargetID: 5, ModeratorID: 6, Source: "antispam"})
	if err != nil {
		t.Fatal(err)
	}
	ends := clock().Add(time.Hour).Truncate(time.Second).UTC()
	link := fmt.Sprintf("https://cdn.discordapp.com/attachments/1/4/x.png?ex=%x", ends.Unix())
	addHits(t, pool,
		honeypotHit{UserID: 5, UserTag: "old", Content: "shadow", Action: "ban", Shadow: true},
		honeypotHit{
			UserID: 5, UserTag: "new", Content: "<b>buy</b> https://example.com", Action: "ban", CaseID: c.ID,
			Attachments: []hitAttachment{{ID: 4, Filename: "x.png", URL: link, Size: 3, ContentType: "image/png"}},
		},
		honeypotHit{UserID: 7, Content: "failed", Action: "softban", Error: "403 Missing Permissions"},
		honeypotHit{UserID: 7, Content: "stayed", Action: "ban", Error: "lift ban: 500"},
		honeypotHit{UserID: 7, Content: "no case", Action: "softban"},
		honeypotHit{UserID: 7, Content: "app", Action: "ban", App: 8, DeleteError: "delete 6: 403"},
		honeypotHit{UserID: 7, Content: "both", Action: "ban", Error: "403", App: 8, DeleteError: "delete 7: " + strings.Repeat("x", 2000)},
		honeypotHit{GuildID: 9, UserID: 5, Content: "elsewhere", Action: "ban"},
	)
	// Attachments of before their type was kept.
	if _, err = pool.Exec(t.Context(), `UPDATE honeypot_hits SET attachments = '[{"id":"8","filename":"old.txt","url":"","size":1}]' WHERE content = 'shadow'`); err != nil {
		t.Fatal(err)
	}
	got, err := getHits(t, hitsPage(pool), "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range got.Items {
		if h := &got.Items[i]; h.ID == 0 || h.At.IsZero() || h.Files == nil {
			t.Errorf("hit %+v: no ID, time or file list", h)
		}
		got.Items[i].ID, got.Items[i].At = 0, time.Time{}
	}
	none := []HitFile{}
	want := []Hit{
		{
			UserID: 7, Content: "both", Files: none, Action: "ban", Failed: true, AppID: new(snowflake.ID(8)),
			Error: "403\ndelete 7: " + strings.Repeat("x", maxErrorText-len("403\ndelete 7: ")-1) + "…",
		},
		{UserID: 7, Content: "app", Files: none, Action: "ban", AppID: new(snowflake.ID(8)), Error: "delete 6: 403"},
		{UserID: 7, Content: "no case", Files: none, Action: "softban"},
		{UserID: 7, Content: "stayed", Files: none, Action: "ban", Error: "lift ban: 500"},
		{UserID: 7, Content: "failed", Files: none, Action: "softban", Failed: true, Error: "403 Missing Permissions"},
		{
			UserID: 5, Content: "<b>buy</b> https://example.com", Action: "ban", Case: &c.Number,
			Files: []HitFile{{ID: 4, Filename: "x.png", URL: link, Size: 3, ContentType: "image/png", ExpiresAt: &ends}},
		},
		{UserID: 5, Content: "shadow", Files: []HitFile{{ID: 8, Filename: "old.txt", Size: 1}}, Action: "ban", Shadow: true},
	}
	if !reflect.DeepEqual(got.Items, want) {
		t.Errorf("hits %+v\nwant %+v", got.Items, want)
	}
	if got.Next != "" || len(got.People) != 3 || got.People[5].Name != "new" {
		t.Errorf("next %q, people %+v", got.Next, got.People)
	}
}

// TestHitsFilters: each filter, together, and page by page.
func TestHitsFilters(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	var opened [2]cases.Case
	for i, g := range []snowflake.ID{guildID, 9} {
		var err error
		if opened[i], err = hitCases(pool).Create(t.Context(), pool, cases.New{GuildID: g, Action: "ban", TargetID: 5, ModeratorID: 6, Source: "antispam"}); err != nil {
			t.Fatal(err)
		}
	}
	addHits(t, pool, // days 4 to 1 before today, and today
		honeypotHit{UserID: 5, Content: "a", Action: "ban"},
		honeypotHit{UserID: 7, Content: "b", Action: "ban"},
		honeypotHit{UserID: 5, Content: "c", Action: "ban", CaseID: opened[0].ID},
		honeypotHit{UserID: 5, Content: "d", Action: "ban"},
		honeypotHit{UserID: 7, Content: "e", Action: "ban"},
	)
	day := func(ago int) string { return url.QueryEscape(clock().AddDate(0, 0, -ago).Format(time.RFC3339)) }
	p := hitsPage(pool)
	for query, want := range map[string]string{
		"":                "e d c b a",
		"member=5":        "d c a",
		"member=6":        "",
		"case=1":          "c",
		"case=1&member=7": "",
		"case=99":         "",
		"from=" + day(2):  "e d c",
		"to=" + day(2):    "b a",
		"member=5&from=" + day(3) + "&to=" + day(1): "c",
	} {
		got, err := getHits(t, p, query)
		if err != nil || contents(got) != want || got.Items == nil || got.People == nil {
			t.Errorf("%q: %q %v, want %q", query, contents(got), err, want)
		}
	}
	var pages []string
	for next := ""; ; {
		q := "limit=2"
		if next != "" {
			q += "&before=" + next
		}
		got, err := getHits(t, p, q)
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, contents(got))
		if next = got.Next; next == "" {
			break
		}
	}
	if want := []string{"e d", "c b", "a"}; !slices.Equal(pages, want) {
		t.Errorf("pages %q, want %q", pages, want)
	}
}

// TestHitsRefusals: a parameter that doesn't parse is refused before any read, and a failed read is an
// error.
func TestHitsRefusals(t *testing.T) {
	t.Parallel()
	down := errors.New("database down")
	p := NewPage(PageDeps{Read: func(context.Context, func(db.DBTX) error) error { return down }})
	for query, code := range map[string]string{
		"shadow=true":                webapi.CodeBadRequest,
		"member=":                    webapi.CodeBadRequest,
		"member=0":                   webapi.CodeBadRequest,
		"member=x":                   webapi.CodeBadRequest,
		"member=9223372036854775808": webapi.CodeBadRequest,
		"member=5&member=6":          webapi.CodeBadRequest,
		"case=0":                     webapi.CodeBadRequest,
		"case=-1":                    webapi.CodeBadRequest,
		"case=2147483648":            webapi.CodeBadRequest,
		"from=2026-12-01":            webapi.CodeBadRequest,
		"to=x":                       webapi.CodeBadRequest,
		"from=2026-12-02T00:00:00Z&to=2026-12-02T00:00:00Z": webapi.CodeBadRequest,
		"limit=101": webapi.CodeBadRequest,
		"before=x":  webapi.CodeBadCursor,
	} {
		_, err := getHits(t, p, query)
		if we, ok := errors.AsType[*webapi.Error](err); !ok || we.Code != code {
			t.Errorf("%q: %v, want %s", query, err, code)
		}
	}
	if _, err := getHits(t, p, ""); !errors.Is(err, down) {
		t.Errorf("err = %v, want the read's", err)
	}
}

// hitQuery keeps the list's query.
type hitQuery struct {
	db.DBTX
	sql  string
	args []any
}

func (q *hitQuery) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql, q.args = sql, args
	return q.DBTX.Query(ctx, sql, args...)
}

// TestScaleHoneypotHits: a page, a member's hits and the hit of a case read their rows through an
// index, of 100,000 hits (some 130 a day for two years).
func TestScaleHoneypotHits(t *testing.T) {
	testdb.Scale(t)
	t.Parallel()
	const (
		rows  = 100_000
		limit = 51
		old   = 3000 // one member's, before every other hit
	)
	pool := testdb.Pool(t)
	newest := clock()
	c, err := hitCases(pool).Create(t.Context(), pool, cases.New{GuildID: guildID, Action: "ban", TargetID: 5, ModeratorID: 6, Source: "antispam"})
	if err != nil {
		t.Fatal(err)
	}
	cols := []string{"guild_id", "user_id", "channel_id", "message_id", "content", "action", "case_id", "created_at"}
	testdb.Seed(t, pool, "honeypot_hits", cols, rows, func(i int) []any {
		var caseID *int64
		if i == 0 {
			caseID = &c.ID
		}
		user := int64(i%50_000 + 1)
		if i < old {
			user = rows + 1
		}
		return []any{
			int64(guildID), user, int64(honeypotCh), int64(i + 1), "spam", "ban", caseID,
			newest.Add(time.Duration(i-rows) * 11 * time.Minute),
		}
	})
	for _, tt := range []struct {
		name string
		ask  queries.HoneypotHitsParams
		want int
	}{
		{"newest", queries.HoneypotHitsParams{Before: rows + 1}, limit},
		{"deep", queries.HoneypotHitsParams{Before: rows / 2}, limit},
		{"a member", queries.HoneypotHitsParams{Before: rows + 1, UserID: new(int64(old + 1))}, 2},
		{"a member's old hits", queries.HoneypotHitsParams{Before: rows + 1, UserID: new(int64(rows + 1))}, limit},
		{"a member without any", queries.HoneypotHitsParams{Before: rows + 1, UserID: new(int64(rows))}, 0},
		{"a case", queries.HoneypotHitsParams{Before: rows + 1, CaseID: &c.ID}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.ask.GuildID, tt.ask.MaxRows = int64(guildID), limit
			if err := db.Read(t.Context(), pool, func(q db.DBTX) error {
				seen := &hitQuery{DBTX: q}
				got, err := queries.New().HoneypotHits(t.Context(), seen, tt.ask)
				if err != nil {
					return err
				}
				p := testdb.Explain(t, q, seen.sql, seen.args...)
				if read := p.RowsRead("honeypot_hits"); len(got) != tt.want || p.SeqScans("honeypot_hits") != 0 || read > int64(tt.want) {
					t.Errorf("%d rows, want %d; read %d:\n%s", len(got), tt.want, read, p.JSON)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
