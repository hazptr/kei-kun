package dashboard

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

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
	for i := range rows {
		row := &rows[i]
		page.Items = append(page.Items, AuditEntry{
			ID: row.id, UserID: row.userID, Via: row.via, Method: row.method, Route: row.route,
			Section: row.section, Status: row.status, Summary: row.summary, At: row.at,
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
	if err := listParams(r, "before", "limit"); err != nil {
		return err
	}
	before, err := cursorParam(r.URL.Query())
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
	err := listParams(r, "user", "section", "failed", "from", "to", "before", "limit")
	if err != nil {
		return auditFilter{}, err
	}
	q := r.URL.Query()
	var f auditFilter
	if f.userID, err = webapi.ID(r, "user"); err != nil {
		return auditFilter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	err = parseWhat(q, &f)
	if err != nil {
		return auditFilter{}, err
	}
	if f.from, f.to, err = webapi.Range(r); err != nil {
		return auditFilter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	if f.before, err = cursorParam(q); err != nil {
		return auditFilter{}, err
	}
	if f.limit, err = webapi.Limit(r); err != nil {
		return auditFilter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return f, nil
}

// parseWhat reads section and failed into f.
func parseWhat(q url.Values, f *auditFilter) error {
	if v, ok := q["section"]; ok {
		if !sectionParam(v[0]) {
			return webapi.BadParam("section")
		}
		f.section = v[0]
	}
	if v, ok := q["failed"]; ok {
		switch v[0] {
		case "true":
			f.failed = true
		case "false":
		default:
			return webapi.BadParam("failed")
		}
	}
	return nil
}

// listParams refuses a query with anything but names, each at most once.
func listParams(r *http.Request, names ...string) error {
	if err := webapi.Params(r, names...); err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return webapi.Once(r, names...) //nolint:wrapcheck // a *webapi.Error for the viewer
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
