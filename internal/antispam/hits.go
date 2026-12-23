package antispam

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/antispam/internal/queries"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The honeypot's hits on the dashboard (ADR 0013 §12).

// hitFilter is what GET /hits asks for.
type hitFilter struct {
	member   *int64
	number   int // the case's; 0 for any
	from, to *time.Time
	before   int64
	limit    int
}

// hits answers GET /hits: a page of the bound server's hits, newest first.
func (p *Page) hits(r *http.Request) (Hits, error) {
	f, err := parseHits(r)
	if err != nil {
		return Hits{}, err
	}
	ctx := r.Context()
	var (
		rows   []queries.HoneypotHitsRow
		opened map[int64]cases.Case
	)
	if err := p.d.Read(ctx, func(q db.DBTX) (err error) {
		rows, opened, err = p.readHits(ctx, q, f)
		return err
	}); err != nil {
		return Hits{}, fmt.Errorf("honeypot hits: %w", err)
	}
	out := Hits{Items: make([]Hit, 0, len(rows))}
	if len(rows) > f.limit {
		rows = rows[:f.limit]
		out.Next = webapi.Cursor(rows[f.limit-1].ID)
	}
	ids := make([]snowflake.ID, 0, 2*len(rows)) // the members, then the apps
	var apps []snowflake.ID
	hints := make(map[snowflake.ID]people.Person, len(rows))
	for i := range rows {
		hit, err := wireHit(&rows[i], opened, p.d.Now())
		if err != nil {
			return Hits{}, err
		}
		out.Items = append(out.Items, hit)
		ids = append(ids, hit.UserID)
		if _, newer := hints[hit.UserID]; !newer {
			hints[hit.UserID] = people.Person{ID: hit.UserID, Name: rows[i].UserTag}
		}
		if hit.AppID != nil {
			apps = append(apps, *hit.AppID)
		}
	}
	out.People = p.d.People.Resolve(ctx, append(ids, apps...), hints)
	return out, nil
}

// readHits reads f's rows, one more than its limit when another page follows, and the cases they opened,
// by database ID.
func (p *Page) readHits(ctx context.Context, q db.DBTX, f hitFilter) ([]queries.HoneypotHitsRow, map[int64]cases.Case, error) {
	ask := queries.HoneypotHitsParams{
		GuildID: db.ID64(p.d.GuildID), Before: f.before, UserID: f.member, FromAt: f.from, ToAt: f.to,
		MaxRows: int32(f.limit) + 1, //nolint:gosec // at most webapi.MaxLimit
	}
	if f.number != 0 {
		c, ok, err := p.d.Cases.Get(ctx, q, p.d.GuildID, f.number)
		if err != nil {
			return nil, nil, fmt.Errorf("case: %w", err)
		}
		if !ok {
			return nil, nil, nil
		}
		ask.CaseID = &c.ID
	}
	rows, err := queries.New().HoneypotHits(ctx, q, ask)
	if err != nil {
		return nil, nil, fmt.Errorf("list: %w", err)
	}
	var ids []int64
	for i := range rows {
		if id := rows[i].CaseID; id != nil {
			ids = append(ids, *id)
		}
	}
	if len(ids) == 0 {
		return rows, nil, nil
	}
	opened, err := p.d.Cases.ByIDs(ctx, q, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("cases: %w", err)
	}
	return rows, opened, nil
}

// wireHit is row for the dashboard; now dates its files' links.
func wireHit(row *queries.HoneypotHitsRow, opened map[int64]cases.Case, now time.Time) (Hit, error) {
	var atts []hitAttachment
	if err := json.Unmarshal(row.Attachments, &atts); err != nil {
		return Hit{}, fmt.Errorf("honeypot hit %d: attachments: %w", row.ID, err)
	}
	out := Hit{
		ID: row.ID, UserID: db.FromDB(row.UserID), At: row.CreatedAt, Content: row.Content,
		Files: make([]HitFile, len(atts)), Action: row.Action, Shadow: row.Shadow,
	}
	for i, a := range atts {
		out.Files[i] = HitFile{
			ID: a.ID, Filename: a.Filename, URL: a.URL, Size: a.Size, ContentType: a.ContentType,
			ExpiresAt: cdnfetch.LinkExpiry(a.URL, now),
		}
	}
	if row.CaseID != nil {
		if c, ok := opened[*row.CaseID]; ok {
			out.Case = &c.Number
		}
	}
	if row.AppID != nil {
		out.AppID = new(db.FromDB(*row.AppID))
	}
	acted := deref(row.Error)
	out.Failed = acted != "" && row.CaseID == nil && !strings.HasPrefix(acted, liftFailed)
	out.Error = discordfmt.Truncate(joinErrors(acted, deref(row.DeleteError)), maxErrorText)
	return out, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// parseHits reads GET /hits's parameters: an unknown one, one given twice or a value that doesn't parse
// is 400 bad_request, a bad cursor 400 bad_cursor.
func parseHits(r *http.Request) (hitFilter, error) {
	f := hitFilter{before: math.MaxInt64}
	if err := webapi.Params(r, "member", "case", "from", "to", "before", "limit"); err != nil {
		return f, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	q := r.URL.Query()
	for name, vals := range q {
		if len(vals) > 1 {
			return f, badParam(name)
		}
	}
	if q.Has("member") {
		id, err := snowflake.Parse(q.Get("member"))
		if err != nil || id == 0 || id > math.MaxInt64 {
			return f, badParam("member")
		}
		f.member = new(db.ID64(id))
	}
	if q.Has("case") {
		n, err := strconv.ParseInt(q.Get("case"), 10, 32)
		if err != nil || n < 1 {
			return f, badParam("case")
		}
		f.number = int(n)
	}
	if err := parseHitRange(q, &f); err != nil {
		return f, err
	}
	if q.Has("before") {
		if err := webapi.DecodeCursor(q.Get("before"), &f.before); err != nil {
			return f, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
	}
	var err error
	f.limit, err = webapi.Limit(r)
	return f, err //nolint:wrapcheck // a *webapi.Error for the viewer
}

// parseHitRange reads from and to into f; from must be before to.
func parseHitRange(q url.Values, f *hitFilter) error {
	for _, p := range []struct {
		name string
		to   **time.Time
	}{{"from", &f.from}, {"to", &f.to}} {
		if !q.Has(p.name) {
			continue
		}
		t, err := time.Parse(time.RFC3339, q.Get(p.name))
		if err != nil {
			return badParam(p.name)
		}
		*p.to = &t
	}
	if f.from != nil && f.to != nil && !f.from.Before(*f.to) {
		return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadRange()}
	}
	return nil
}

// badParam is 400 bad_request naming the parameter.
func badParam(name string) error {
	return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadParam(name)}
}
