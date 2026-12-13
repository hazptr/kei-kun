package dashboard

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The audit page's lists (ADR 0013 §10): the dashboard's audit trail for staff and the
// binding's log for Admins, keyset pages on their ids.

// idCursor is the position of a list ordered by id: the last row's.
type idCursor struct {
	ID int64 `json:"id"`
}

// maxSectionParam bounds ?section=: a section's name is far shorter.
const maxSectionParam = 64

// maxParamName bounds an unknown parameter's name echoed back in the error: the rest is cut.
const maxParamName = 64

// auditList answers GET /api/audit: a page of the audit trail, newest first.
func (d *Dashboard) auditList(w http.ResponseWriter, r *http.Request) error {
	f, err := parseAuditFilter(r)
	if err != nil {
		return err
	}
	limit := f.limit
	f.limit++ // one more tells whether a next page exists
	ctx := r.Context()
	var rows []auditRow
	if err := d.read(ctx, func(q db.DBTX) error {
		var readErr error
		rows, readErr = d.store.listAudit(ctx, q, f)
		return readErr
	}); err != nil {
		return fmt.Errorf("audit list: %w", err)
	}
	page := Audit{Items: make([]AuditEntry, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		page.Next = webapi.Cursor(idCursor{ID: rows[limit-1].id})
	}
	var ids []snowflake.ID
	for _, row := range rows {
		page.Items = append(page.Items, AuditEntry{
			ID: row.id, UserID: row.userID, Method: row.method, Route: row.route, Section: row.section,
			Status: row.status, Summary: row.summary, At: row.at,
		})
		if row.userID != 0 && !slices.Contains(ids, row.userID) {
			ids = append(ids, row.userID)
		}
	}
	page.People = d.people.Resolve(ctx, ids, nil)
	return writeJSON(w, page)
}

// bindingList answers GET /api/binding: a page of the bound server's binding log, newest first.
func (d *Dashboard) bindingList(w http.ResponseWriter, r *http.Request) error {
	q, err := params(r, "before", "limit")
	if err != nil {
		return err
	}
	before, err := cursorParam(q)
	if err != nil {
		return err
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	rows, err := d.binding.BindingLog(r.Context(), d.store.guildID, before, limit+1)
	if err != nil {
		return fmt.Errorf("binding list: %w", err)
	}
	page := webapi.Page[BindingEntry]{Items: rows}
	if len(rows) > limit {
		page.Items = rows[:limit]
		page.Next = webapi.Cursor(idCursor{ID: rows[limit-1].ID})
	}
	if page.Items == nil {
		page.Items = []BindingEntry{}
	}
	return writeJSON(w, page)
}

// parseAuditFilter reads GET /api/audit's parameters.
func parseAuditFilter(r *http.Request) (auditFilter, error) {
	q, err := params(r, "user", "section", "failed", "from", "to", "before", "limit")
	if err != nil {
		return auditFilter{}, err
	}
	var f auditFilter
	for _, parse := range []func(url.Values, *auditFilter) error{parseWho, parseRange} {
		if parseErr := parse(q, &f); parseErr != nil {
			return auditFilter{}, parseErr
		}
	}
	if f.before, err = cursorParam(q); err != nil {
		return auditFilter{}, err
	}
	if f.limit, err = webapi.Limit(r); err != nil {
		return auditFilter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return f, nil
}

// parseWho reads user, section and failed into f.
func parseWho(q url.Values, f *auditFilter) error {
	if v, ok := q["user"]; ok {
		id, err := snowflake.Parse(v[0])
		if err != nil || id == 0 {
			return badParam("user")
		}
		f.userID = id
	}
	if v, ok := q["section"]; ok {
		if !sectionParam(v[0]) {
			return badParam("section")
		}
		f.section = v[0]
	}
	if v, ok := q["failed"]; ok {
		switch v[0] {
		case "true":
			f.failed = true
		case "false":
		default:
			return badParam("failed")
		}
	}
	return nil
}

// parseRange reads from and to, RFC 3339 times, into f; from must be before to.
func parseRange(q url.Values, f *auditFilter) error {
	for _, p := range []struct {
		name string
		to   **time.Time
	}{{"from", &f.from}, {"to", &f.to}} {
		v, ok := q[p.name]
		if !ok {
			continue
		}
		t, err := time.Parse(time.RFC3339, v[0])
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

// params parses the request's query: a parameter not in allowed, one given twice, or a query
// that doesn't parse is 400 bad_request.
func params(r *http.Request, allowed ...string) (url.Values, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: msgBadQuery()}
	}
	for _, k := range slices.Sorted(maps.Keys(q)) {
		if !slices.Contains(allowed, k) {
			return nil, &webapi.Error{
				Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgUnknownParam(capName(k)),
			}
		}
		if len(q[k]) != 1 {
			return nil, badParam(k)
		}
	}
	return q, nil
}

// capName is name cut to maxParamName characters, with "…" if anything was cut.
func capName(name string) string {
	if utf8.RuneCountInString(name) <= maxParamName {
		return name
	}
	return string([]rune(name)[:maxParamName]) + "…"
}

// sectionParam reports whether s may be a section's name: [a-z0-9-], at most maxSectionParam
// bytes.
func sectionParam(s string) bool {
	return s != "" && len(s) <= maxSectionParam && !strings.ContainsFunc(s, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-'
	})
}

// cursorParam reads ?before=, an idCursor; 0 when absent.
func cursorParam(q url.Values) (int64, error) {
	v, ok := q["before"]
	if !ok {
		return 0, nil
	}
	var c idCursor
	if err := webapi.DecodeCursor(v[0], &c); err != nil {
		return 0, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return c.ID, nil
}

// badParam is 400 bad_request naming the parameter.
func badParam(name string) error {
	return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: webapi.MsgBadParam(name)}
}
