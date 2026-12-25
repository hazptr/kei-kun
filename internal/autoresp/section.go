package autoresp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Auto responses section (ADR 0023): the rules, read by every staff member
// (dashboard.use); their changes and the test under autoresp.manage, the import under autoresp.import (io.go). A refused rule is 422
// validation naming its fields; a rule changed since the editor opened it is 409 conflict.

// maxPreview is how many characters of a response a list row carries.
const maxPreview = 200

// pickerCache is what the channel and role pickers read from the gateway caches.
type pickerCache interface {
	pickers.ChannelCache
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
}

var _ webapi.Provider = (*Module)(nil)

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: every staff member may view the section (dashboard.use).
func (*Module) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider: reading under dashboard.use, the changes and the test under
// autoresp.manage, the import under autoresp.import.
func (m *Module) API(r *webapi.Router) {
	all, w, imp := r.Need(webapi.CapUse), r.Need(CapManage), r.Need(CapImport)
	webapi.Get(all, PathRules, m.listRules)
	webapi.Post(w, PathRules, m.createRule)
	webapi.Get(all, PathRule, m.getRule)
	webapi.Patch(w, PathRule, m.editRule)
	webapi.Delete(w, PathRule, m.deleteRule)
	webapi.Patch(w, PathEnabled, m.switchRule)
	webapi.Query(w, PathTest, m.testRule)
	webapi.Raw(w, http.MethodPost, PathTestImage, http.HandlerFunc(m.testImage), webapi.RawOpts{
		BodyLimit: imagetext.MaxBytes + 1<<20, Timeout: imageTestTimeout, Multipart: true, Query: true,
	})
	webapi.Get(all, PathImageReader, m.imageReader)
	webapi.Get(all, PathChannels, m.channels)
	webapi.Get(all, PathRoles, m.roles)
	webapi.Get(all, PathTags, m.pickTags)
	webapi.Raw(imp, http.MethodPost, PathImport, http.HandlerFunc(m.importTriggers),
		webapi.RawOpts{BodyLimit: MaxImportFile + 1<<20, Timeout: importTimeout, Multipart: true})
}

// listRules answers GET /rules: a page in match order.
func (m *Module) listRules(r *http.Request) (Rules, error) {
	if err := webapi.Params(r, "q", "before", "limit"); err != nil {
		return Rules{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return Rules{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	q, _, err := webapi.Text(r, "q")
	if err != nil {
		return Rules{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var after ruleCursor
	if c := r.URL.Query().Get("before"); c != "" {
		if err := webapi.DecodeCursor(c, &after); err != nil {
			return Rules{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
	}
	ctx := r.Context()
	var rows []listRow
	if err := m.reader(ctx, func(dq db.DBTX) error {
		var err error
		rows, err = listRules(ctx, dq, m.guild, after, q, m.tagsNamed(q), limit+1)
		return err
	}); err != nil {
		return Rules{}, fmt.Errorf("auto response list: %w", err)
	}
	page := Rules{Items: make([]RuleRow, 0, min(len(rows), limit))}
	if len(rows) > limit {
		rows = rows[:limit]
		last := &rows[limit-1]
		page.Next = webapi.Cursor(ruleCursor{Type: int64(last.TypeOrder), ID: last.ID})
	}
	for i := range rows {
		row := &rows[i]
		page.Items = append(page.Items, RuleRow{
			ID: row.ID, Name: row.Name, MatchType: Match(row.MatchType), Pattern: row.Pattern,
			Preview: discordfmt.Truncate(strings.Join(strings.Fields(row.Response), " "), maxPreview), Tag: m.tagRef(orZero(row.ResponseTagID)),
			NotForRoles: fromIDs(row.IgnoredRoleIds), ReadsImages: row.ReadsImages, Uses: row.Uses, Enabled: row.Enabled, UpdatedAt: row.UpdatedAt,
		})
	}
	return page, nil
}

// getRule answers GET /rules/{id}.
func (m *Module) getRule(r *http.Request) (Rule, error) {
	id, err := pathID(r)
	if err != nil {
		return Rule{}, err
	}
	return m.ruleView(r.Context(), id)
}

// ruleView reads rule id for an answer; 404 without one.
func (m *Module) ruleView(ctx context.Context, id int64) (Rule, error) {
	var (
		s     stored
		found bool
	)
	if err := m.reader(ctx, func(q db.DBTX) error {
		var err error
		s, found, err = getRule(ctx, q, m.guild, id)
		return err
	}); err != nil {
		return Rule{}, fmt.Errorf("auto response %d: %w", id, err)
	}
	if !found {
		return Rule{}, notFound()
	}
	var ids []snowflake.ID
	for _, by := range []*snowflake.ID{s.CreatedBy, s.UpdatedBy} {
		if by != nil && !slices.Contains(ids, *by) {
			ids = append(ids, *by)
		}
	}
	return Rule{
		ID: s.ID, Name: s.Name, MatchType: s.MatchType, Pattern: s.Pattern, IgnoreCase: s.IgnoreCase, Response: s.Response,
		TagID: s.tag(), Tag: m.tagRef(s.TagID),
		OnlyIn: s.OnlyIn, NotIn: s.NotIn, NotForRoles: s.NotForRoles, Reply: s.Reply, DeleteMessage: s.DeleteMessage, Cooldown: duration.Format(s.Cooldown),
		Enabled: s.Enabled, ImagesIn: s.ImagesIn, ShowExtension: s.ShowExtension, Uses: s.Uses, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt, CreatedBy: s.CreatedBy,
		UpdatedBy: s.UpdatedBy, People: m.people.Resolve(ctx, ids, nil),
	}, nil
}

// createRule answers POST /rules: the new rule.
func (m *Module) createRule(r *http.Request, req RuleInput) (Rule, error) {
	by, err := viewer(r)
	if err != nil {
		return Rule{}, err
	}
	if err = m.checkTag(r, 0, &req); err != nil {
		return Rule{}, m.answer(r, err)
	}
	if err = mayDelete(r, req.DeleteMessage); err != nil {
		return Rule{}, m.answer(r, err)
	}
	id, err := m.create(r.Context(), by, &req)
	if err != nil {
		return Rule{}, m.answer(r, err)
	}
	return m.changed(r, id, msgAuditCreated)
}

// editRule answers PATCH /rules/{id}: the rule with its new fields.
func (m *Module) editRule(r *http.Request, req EditRule) (Rule, error) {
	id, by, err := target(r)
	if err != nil {
		return Rule{}, err
	}
	if err := m.checkTag(r, id, &req.Rule); err != nil {
		return Rule{}, m.answer(r, err)
	}
	if err := mayDelete(r, req.Rule.DeleteMessage); err != nil {
		return Rule{}, m.answer(r, err)
	}
	if err := m.edit(r.Context(), by, id, &req.Rule, req.BaseUpdatedAt); err != nil {
		return Rule{}, m.answer(r, err)
	}
	return m.changed(r, id, msgAuditEdited)
}

// switchRule answers PATCH /rules/{id}/enabled: the rule switched on or off.
func (m *Module) switchRule(r *http.Request, req SetEnabled) (Rule, error) {
	id, by, err := target(r)
	if err != nil {
		return Rule{}, err
	}
	if req.Enabled {
		// A change between this read and the switch makes the switch stale.
		cur, err := m.ruleView(r.Context(), id)
		if err != nil {
			return Rule{}, err
		}
		if err := mayDelete(r, cur.DeleteMessage); err != nil {
			return Rule{}, m.answer(r, err)
		}
	}
	if err := m.setEnabled(r.Context(), by, id, req.Enabled, req.BaseUpdatedAt); err != nil {
		return Rule{}, m.answer(r, err)
	}
	if req.Enabled {
		return m.changed(r, id, msgAuditEnabled)
	}
	return m.changed(r, id, msgAuditDisabled)
}

// deleteRule answers DELETE /rules/{id}.
func (m *Module) deleteRule(r *http.Request) (Deleted, error) {
	id, by, err := target(r)
	if err != nil {
		return Deleted{}, err
	}
	name, err := m.remove(r.Context(), by, id)
	if err != nil {
		return Deleted{}, m.answer(r, err)
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditDeleted(name)))
	return Deleted{ID: id, Name: name}, nil
}

// changed is rule id after a change, with the change's audit summary.
func (m *Module) changed(r *http.Request, id int64, summary func(name string) core.Msg) (Rule, error) {
	out, err := m.ruleView(r.Context(), id)
	if err != nil {
		return Rule{}, err
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(summary(out.Name)))
	return out, nil
}

// testRule answers POST /test: the unsaved rule's matcher and response on the sample message, the
// viewer as its author.
func (m *Module) testRule(r *http.Request, req Test) (Tested, error) {
	mt, bad := cleanPattern(req.MatchType, plain(req.Pattern), req.IgnoreCase)
	a, answerBad := m.testAnswer(r, &req)
	bad = append(bad, answerBad...)
	if utf8.RuneCountInString(req.Message) > MaxSample {
		bad.add(fieldMessage, msgSampleLong(MaxSample))
	}
	if len(bad) > 0 {
		return Tested{}, m.answer(r, bad)
	}
	text := newSubject(req.Message)
	if !mt.match(&text) {
		return noMatch(), nil
	}
	pkg := ""
	if req.ShowExtension {
		pkg = only(m.issues.Current().Find(extmatch.SkipText(req.Message)))
	}
	return m.tested(r, a, mt.captures(&text), pkg), nil
}

// noMatch is a test's result without a match.
func noMatch() Tested { return Tested{Captures: []Capture{}, Lines: []ReadLine{}} }

// tested is the result of a match with the captures c naming the extension pkg ("" for none).
func (m *Module) tested(r *http.Request, a answer, c captures, pkg string) Tested {
	out := noMatch()
	out.Matches = true
	for i := range c.groups() {
		var keys []string
		if i <= maxNumbered {
			keys = append(keys, strconv.Itoa(i))
		}
		if c.names[i] != "" {
			keys = append(keys, c.names[i])
		}
		if keys == nil {
			continue // a response can't use it
		}
		v, took := c.value(i)
		out.Captures = append(out.Captures, Capture{Keys: keys, Value: v, Took: took})
	}
	v := webapi.ViewerOf(r)
	f := filled{user: escapedName(v.Name), name: v.Name, mention: "@" + v.Name, channel: "#channel"}
	if mem, ok := m.caches.Member(m.guild, v.UserID); ok {
		f.avatar = reply.AvatarURL(mem.User, &mem, m.guild)
	}
	sent := m.fill(a, f, c)
	out.Response, out.Embed = sent.text, sent.embed
	if !sent.empty() {
		out.Extension = m.extensionLine(r.Context(), pkg)
	}
	return out
}

// channels answers GET /channels: the cached channels the viewer may see, threads aside, by
// position. For display only: a saved ID is checked like any value.
func (m *Module) channels(r *http.Request) (pickers.Channels, error) {
	return pickers.ChannelsFor(m.caches, m.guild, webapi.ViewerOf(r)), nil
}

// roles answers GET /roles: the cached roles but @everyone, highest first. For display only: a
// saved ID is checked like any value.
func (m *Module) roles(*http.Request) (Roles, error) {
	out := Roles{Roles: []Role{}}
	for r := range m.caches.Roles(m.guild) {
		if r.ID == m.guild {
			continue
		}
		out.Roles = append(out.Roles, Role{ID: r.ID, Name: r.Name, Color: r.Color, Position: r.Position})
	}
	slices.SortFunc(out.Roles, func(x, y Role) int {
		return cmp.Or(cmp.Compare(y.Position, x.Position), cmp.Compare(x.ID, y.ID))
	})
	return out, nil
}

// answer is err as the viewer gets it: refusals 422 validation with their fields, a stale edit 409
// conflict, a rule gone 404, anything else as it is.
func (m *Module) answer(r *http.Request, err error) error {
	if bad, ok := errors.AsType[refusals](err); ok {
		p := m.locales.ForRequest(r)
		e := &webapi.Error{Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation, Msg: bad[0].msg}
		for _, b := range bad {
			e.Fields = append(e.Fields, webapi.FieldError{Field: b.field, Code: string(b.msg.ID), Message: p.Text(b.msg)})
		}
		return e
	}
	switch {
	case errors.Is(err, errGone):
		return notFound()
	case errors.Is(err, errStale):
		return &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Msg: msgEditStale()}
	}
	return err
}

func notFound() error {
	return &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
}

// errNoViewer is a change request without a viewer, which the dashboard's gate never lets
// through.
var errNoViewer = errors.New("no viewer")

// viewer is the request's viewer, whose autoresp.manage the route's Need checked.
func viewer(r *http.Request) (snowflake.ID, error) {
	id := webapi.ViewerOf(r).UserID
	if id == 0 {
		return 0, errNoViewer
	}
	return id, nil
}

// mayDelete refuses the request when it saves or enables a rule that deletes the matched message (deletes)
// for a viewer who couldn't delete it themselves: autoresp.manage is Staff's by default.
func mayDelete(r *http.Request, deletes bool) error {
	mem := webapi.ViewerOf(r).Member
	if !deletes || mem.OwnerOrAdmin() || mem.Permissions.Has(discord.PermissionManageMessages) {
		return nil
	}
	return refusals{{field: fieldDelete, msg: msgDeletePermission(core.PermissionName(discord.PermissionManageMessages))}}
}

// target is the rule a change names and who makes it.
func target(r *http.Request) (id int64, by snowflake.ID, err error) {
	if id, err = pathID(r); err != nil {
		return 0, 0, err
	}
	if by, err = viewer(r); err != nil {
		return 0, 0, err
	}
	return id, by, nil
}

// pathID reads {id}: a positive decimal; anything else is 404.
func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || strings.HasPrefix(r.PathValue("id"), "+") {
		return 0, notFound()
	}
	return id, nil
}

// escapedName is a member's shown name with its markdown escaped.
func escapedName(name string) string { return discordfmt.Escape(name) }
