package tags

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Tags section (ADR 0016, ADR 0013 §13): the list and a tag, read inside
// db.Read; create, edit, delete and aliases through the commands' cores, with the viewer as the
// actor (Via dashboard), their roles read from the member cache at the request.

// maxPreview is how many characters of a body a list row carries.
const maxPreview = 200

var _ webapi.Provider = (*Module)(nil)

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// API implements webapi.Provider: the list and a tag for all staff, and the changes, which the
// cores check. A module built without People can't name owners: listing it is a wiring bug,
// which fails the dashboard's start (webapi.Collect turns the panic into an error).
func (m *Module) API(r *webapi.Router) {
	if m.people == nil {
		panic("tags: listed as a dashboard section without People") //nolint:forbidigo // a wiring bug, see above
	}
	webapi.Get(r, PathTags, m.listTags)
	webapi.Post(r, PathTags, m.createTag)
	webapi.Get(r, PathTag, m.getTag)
	webapi.Patch(r, PathTag, m.editTag)
	webapi.Delete(r, PathTag, m.deleteTag)
	webapi.Post(r, PathAliases, m.addAlias)
	webapi.Delete(r, PathAlias, m.removeAlias)
}

// tagCursor is the list's position: the last row's primary name.
type tagCursor struct {
	Name string `json:"name"`
}

// listTags answers GET /tags: a page by primary name, q matching a name or the body.
func (m *Module) listTags(r *http.Request) (Tags, error) {
	if err := webapi.Params(r, "q", "before", "limit"); err != nil {
		return Tags{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return Tags{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	q, _, err := webapi.Text(r, "q")
	if err != nil {
		return Tags{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var after tagCursor
	if c := r.URL.Query().Get("before"); c != "" {
		if err := webapi.DecodeCursor(c, &after); err != nil {
			return Tags{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
	}
	ctx := r.Context()
	var rows []listRow
	if err := m.read(ctx, func(dq db.DBTX) error {
		var err error
		rows, err = listTags(ctx, dq, m.guild, after.Name, likeEscape(q), limit+1)
		return err
	}); err != nil {
		return Tags{}, fmt.Errorf("tag list: %w", err)
	}
	page := Tags{Items: make([]TagRow, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		page.Next = webapi.Cursor(tagCursor{Name: rows[limit-1].Name})
	}
	ids := make([]snowflake.ID, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		page.Items = append(page.Items, TagRow{
			ID: row.ID, Name: row.Name, Aliases: row.Aliases, Preview: preview(row.Content), OwnerID: db.FromDB(row.OwnerID),
			Uses: row.Uses, UpdatedAt: row.UpdatedAt, Review: row.Review,
		})
		ids = append(ids, db.FromDB(row.OwnerID))
	}
	page.People = m.names(ctx, ids)
	return page, nil
}

// getTag answers GET /tags/{id}: the tag in full; 404 without one.
func (m *Module) getTag(r *http.Request) (Tag, error) {
	id, err := pathID(r)
	if err != nil {
		return Tag{}, err
	}
	return m.tagView(r.Context(), id)
}

// tagView reads tag id for an answer: 404 without one.
func (m *Module) tagView(ctx context.Context, id int64) (Tag, error) {
	var (
		t     stored
		found bool
	)
	if err := m.read(ctx, func(q db.DBTX) error {
		var err error
		t, found, err = getTag(ctx, q, m.guild, id)
		return err
	}); err != nil {
		return Tag{}, fmt.Errorf("tag %d: %w", id, err)
	}
	if !found {
		return Tag{}, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	out := Tag{
		ID: t.ID, Name: t.Name, Aliases: t.Aliases, Content: t.Content, OwnerID: t.OwnerID, Uses: t.Uses,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, UpdatedBy: t.UpdatedBy, Review: t.Review,
	}
	if out.Aliases == nil {
		out.Aliases = []string{}
	}
	ids := []snowflake.ID{t.OwnerID}
	if t.UpdatedBy != nil {
		ids = append(ids, *t.UpdatedBy)
	}
	out.People = m.names(ctx, ids)
	return out, nil
}

// createTag answers POST /tags: the new tag.
func (m *Module) createTag(r *http.Request, req CreateTag) (Tag, error) {
	a, err := m.viewer(r)
	if err != nil {
		return Tag{}, err
	}
	prep, refusal, err := m.PrepareCreate(r.Context(), a, req.Name, req.Content)
	out, err := m.run(r, prep, refusal, err, "create tag")
	if err != nil {
		return Tag{}, err
	}
	webapi.SetAuditSummary(r, "tag "+out.Name+": create")
	return m.tagView(r.Context(), out.ID)
}

// editTag answers PATCH /tags/{id}: the tag with its new body.
func (m *Module) editTag(r *http.Request, req EditTag) (Tag, error) {
	id, err := pathID(r)
	if err != nil {
		return Tag{}, err
	}
	a, err := m.viewer(r)
	if err != nil {
		return Tag{}, err
	}
	prep, refusal, err := m.PrepareEdit(r.Context(), a, id, req.Content, time.Time{})
	out, err := m.run(r, prep, refusal, err, "edit tag")
	if err != nil {
		return Tag{}, err
	}
	webapi.SetAuditSummary(r, "tag "+out.Name+": edit")
	return m.tagView(r.Context(), out.ID)
}

// deleteTag answers DELETE /tags/{id}.
func (m *Module) deleteTag(r *http.Request) (Deleted, error) {
	id, err := pathID(r)
	if err != nil {
		return Deleted{}, err
	}
	a, err := m.viewer(r)
	if err != nil {
		return Deleted{}, err
	}
	prep, refusal, err := m.PrepareDelete(r.Context(), a, id)
	out, err := m.run(r, prep, refusal, err, "delete tag")
	if err != nil {
		return Deleted{}, err
	}
	webapi.SetAuditSummary(r, "tag "+out.Name+": delete")
	return Deleted{ID: out.ID, Name: out.Name}, nil
}

// addAlias answers POST /tags/{id}/aliases: the tag with the new alias.
func (m *Module) addAlias(r *http.Request, req AddAlias) (Tag, error) {
	id, err := pathID(r)
	if err != nil {
		return Tag{}, err
	}
	a, err := m.viewer(r)
	if err != nil {
		return Tag{}, err
	}
	prep, refusal, err := m.PrepareAlias(r.Context(), a, id, req.Alias)
	out, err := m.run(r, prep, refusal, err, "add tag alias")
	if err != nil {
		return Tag{}, err
	}
	webapi.SetAuditSummary(r, "tag "+out.Name+": alias "+out.Alias)
	return m.tagView(r.Context(), out.ID)
}

// removeAlias answers DELETE /tags/{id}/aliases/{name}: the tag without the alias.
func (m *Module) removeAlias(r *http.Request) (Tag, error) {
	id, err := pathID(r)
	if err != nil {
		return Tag{}, err
	}
	a, err := m.viewer(r)
	if err != nil {
		return Tag{}, err
	}
	prep, refusal, err := m.PrepareUnalias(r.Context(), a, id, r.PathValue("name"))
	out, err := m.run(r, prep, refusal, err, "remove tag alias")
	if err != nil {
		return Tag{}, err
	}
	webapi.SetAuditSummary(r, "tag "+out.Name+": unalias "+out.Alias)
	return m.tagView(r.Context(), out.ID)
}

// run carries out a prepared change for the dashboard, then reloads the index (a page has no
// 3 s deadline, so before answering): the manager rule's refusal is 403
// forbidden, any other refusal 409 refused, both with the refusal as the message.
func (m *Module) run(r *http.Request, prep Prepared, refusal core.Msg, err error, what string) (Outcome, error) {
	if err == nil && !refused(refusal) {
		var out Outcome
		out, refusal, err = prep.Run(r.Context())
		if err == nil && !refused(refusal) {
			m.Reload(r.Context())
			return out, nil
		}
	}
	switch {
	case err != nil:
		return Outcome{}, fmt.Errorf("%s: %w", what, err)
	case refusal.ID == msgNotManager().ID:
		return Outcome{}, &webapi.Error{Status: http.StatusForbidden, Code: webapi.CodeForbidden, Msg: refusal}
	}
	return Outcome{}, &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: refusal}
}

// errNoViewer is a change request without a viewer, which the dashboard's gate never lets
// through.
var errNoViewer = errors.New("no viewer")

// viewer is the request's viewer as the cores' actor: their roles and server-wide permissions
// from the member cache now (ADR 0013 §11). A viewer the cache doesn't hold is 503
// member_unknown.
func (m *Module) viewer(r *http.Request) (Actor, error) {
	v := webapi.ViewerOf(r)
	if v.UserID == 0 {
		return Actor{}, errNoViewer
	}
	cached, err := core.CachedMember(m.caches, m.guild, v.UserID)
	if err != nil {
		return Actor{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: CodeMemberUnknown, Msg: msgMemberUnknown()}
	}
	mem, err := core.MemberFromCache(m.caches, m.guild, v.UserID, &cached)
	if err != nil {
		return Actor{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: CodeMemberUnknown, Msg: msgMemberUnknown()}
	}
	return Actor{ID: v.UserID, Member: mem, Via: ViaDashboard}, nil
}

// pathID reads {id}: a positive decimal; anything else is 404.
func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || strings.HasPrefix(r.PathValue("id"), "+") {
		return 0, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	return id, nil
}

// names resolves ids, each once.
func (m *Module) names(ctx context.Context, ids []snowflake.ID) map[snowflake.ID]people.Person {
	slices.Sort(ids)
	return m.people.Resolve(ctx, slices.Compact(ids), nil)
}

// likeEscape escapes ILIKE's wildcards and its escape character.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// preview is a body as a list row shows it: each run of white space as one space, the
// first maxPreview characters (a character and its marks never split), "…" after a cut.
func preview(content string) string {
	content = strings.Join(strings.Fields(content), " ")
	end, n := 0, 0
	for end < len(content) {
		if n == maxPreview {
			return strings.TrimRightFunc(content[:end], unicode.IsSpace) + "…"
		}
		end += norm.NFC.NextBoundaryInString(content[end:], true)
		n++
	}
	return content
}
