package autoresp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// englishText renders a message in English, as the shipped catalog does.
type englishText struct{}

func (englishText) Text(m core.Msg) string { return m.English() }

// request is one request of the section: rule id (0: none) in the path, body as JSON.
type request struct {
	method, pattern string
	id              int64
	query           string
	body            any
	viewer          snowflake.ID // 0: staffID
}

// serve answers q as the dashboard does past its gate, and returns the answer and the audit
// summary: a *webapi.Error written as the dashboard writes it.
func (e *env) serve(q request) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	s, err := webapi.Collect(e.m)
	if err != nil {
		e.t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == q.pattern && ep.Method == q.method })
	if i < 0 {
		e.t.Fatalf("no endpoint %s %s", q.method, q.pattern)
	}
	var body []byte
	if q.body != nil {
		if body, err = json.Marshal(q.body); err != nil {
			e.t.Fatal(err)
		}
	}
	r := httptest.NewRequestWithContext(e.t.Context(), q.method, "/x?"+q.query, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if q.viewer == 0 {
		q.viewer = staffID
	}
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), e.viewer(q.viewer)))
	r = r.WithContext(ctx)
	r.SetPathValue("id", fmt.Sprint(q.id))
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r); err != nil {
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			e.t.Fatalf("%s %s: %v", q.method, q.pattern, err)
		}
		var p webapi.Printer = englishText{}
		if e.envelope != nil {
			p = e.envelope
		}
		webapi.WriteError(rec, p, ae, "")
	}
	return rec, summary()
}

// viewer is id as the dashboard's gate sets them.
func (e *env) viewer(id snowflake.ID) webapi.Viewer {
	e.t.Helper()
	cached, _ := e.client.Caches.Member(discordtest.GuildID, id)
	mem, err := core.MemberFromCache(e.client.Caches, discordtest.GuildID, id, &cached)
	if err != nil {
		e.t.Fatal(err)
	}
	return webapi.Viewer{UserID: id, Name: "view_er", Member: mem}
}

// get is q's answer read into a T, failing unless it is 200, and its audit summary.
func get[T any](e *env, q request) (T, string) {
	e.t.Helper()
	rec, summary := e.serve(q)
	return decode[T](e.t, rec, http.StatusOK), summary
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder, want int) T {
	t.Helper()
	var v T
	if rec.Code != want {
		t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return v
}

// errorOf is q's error envelope, failing unless the status and code are these.
func errorOf(e *env, q request, status int, code string) webapi.ErrorBody {
	e.t.Helper()
	rec, summary := e.serve(q)
	body := decode[webapi.Envelope](e.t, rec, status).Error
	if body.Code != code || summary != "" {
		e.t.Fatalf("code %q, summary %q; want %q: %s", body.Code, summary, code, rec.Body)
	}
	return body
}

// TestSectionRoutes: every staff member reads the section (dashboard.use); each change and the
// test need autoresp.manage, the import autoresp.import. The kinds are what the dashboard checks CSRF and audits by: a change
// both, the test CSRF only (ADR 0018 §8).
func TestSectionRoutes(t *testing.T) {
	t.Parallel()
	s, err := webapi.Collect(newEnv(t).m)
	if err != nil {
		t.Fatal(err)
	}
	type route struct {
		at   string
		cap  core.CapID
		kind webapi.Kind
	}
	got := make([]route, 0, len(s.Endpoints))
	for _, ep := range s.Endpoints {
		got = append(got, route{ep.Method + " " + ep.Path, ep.Cap, ep.Kind})
	}
	want := []route{
		{"GET /rules", webapi.CapUse, webapi.KindRead},
		{"POST /rules", CapManage, webapi.KindChange},
		{"GET /rules/{id}", webapi.CapUse, webapi.KindRead},
		{"PATCH /rules/{id}", CapManage, webapi.KindChange},
		{"DELETE /rules/{id}", CapManage, webapi.KindChange},
		{"PATCH /rules/{id}/enabled", CapManage, webapi.KindChange},
		{"POST /test", CapManage, webapi.KindQuery},
		{"POST /test-image", CapManage, webapi.KindQuery},
		{"GET /image-reader", webapi.CapUse, webapi.KindRead},
		{"GET /channels", webapi.CapUse, webapi.KindRead},
		{"GET /roles", webapi.CapUse, webapi.KindRead},
		{"GET /tags", webapi.CapUse, webapi.KindRead},
		{"POST /import", CapImport, webapi.KindChange},
	}
	if s.Cap != webapi.CapUse || !slices.Equal(got, want) {
		t.Errorf("section %s, routes %+v, want %+v", s.Cap, got, want)
	}
	if _, err := webapi.Collect(&Module{}); err != nil {
		t.Errorf("collecting reads the dependencies: %v", err)
	}
}

// TestDeclarations pins what the module declares: grants and scopes are stored by ID, and the
// invite and the permission check read the permissions.
func TestDeclarations(t *testing.T) {
	t.Parallel()
	c := Capabilities()
	if len(c) != 2 || c[0].ID != "autoresp.manage" || fmt.Sprint(c[0].Default) != "{[staff] [] true}" ||
		c[0].Permission != discord.PermissionManageMessages || c[0].Required || c[0].Dangerous || c[0].Sensitive {
		t.Errorf("capabilities %+v", c)
	}
	if imp := c[1]; imp.ID != "autoresp.import" || fmt.Sprint(imp.Default) != "{[] [] false}" || imp.Permission != 0 ||
		!imp.Dangerous || imp.Required || imp.Sensitive {
		t.Errorf("import capability %+v", imp)
	}
	s := Scopes()
	if len(s) != 1 || s[0].ID != "autoresp.exempt" || len(s[0].Default) != 0 || s[0].Editor != "access.manage" {
		t.Errorf("scopes %+v", s)
	}
	want := discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionSendMessagesInThreads | discord.PermissionEmbedLinks |
		discord.PermissionReadMessageHistory | discord.PermissionManageMessages
	if m := (&Module{}); m.Permissions() != want || m.Name() != "autoresp" {
		t.Errorf("Permissions = %v, want %v", m.Permissions(), want)
	}
}

func TestSectionList(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if got, _ := get[Rules](e, request{method: http.MethodGet, pattern: PathRules}); got.Items == nil || len(got.Items) != 0 || got.Next != "" {
		t.Errorf("empty list %+v", got)
	}
	e.add(input("contains", "alpha", "One\n two\t three"))
	regex := input("regex", "100%", strings.Repeat("é", 300))
	regex.MatchType, regex.Enabled = MatchRegex, false
	e.add(regex)
	exact := input("exact", "beta_x", "x")
	exact.MatchType = MatchExact
	e.add(exact)

	page, _ := get[Rules](e, request{method: http.MethodGet, pattern: PathRules, query: "limit=2", viewer: modID})
	if len(page.Items) != 2 || page.Items[0].Name != "exact" || page.Items[1].Name != "contains" || page.Next == "" {
		t.Fatalf("page 1 %+v", page)
	}
	if r := page.Items[1]; r.Preview != "One two three" || r.Pattern != "alpha" || !r.Enabled || r.MatchType != MatchContains {
		t.Errorf("row %+v", r)
	}
	next, _ := get[Rules](e, request{method: http.MethodGet, pattern: PathRules, query: "limit=2&before=" + page.Next})
	if len(next.Items) != 1 || next.Items[0].Enabled || next.Next != "" || next.Items[0].Preview != strings.Repeat("é", maxPreview-1)+"…" {
		t.Errorf("page 2 %+v", next)
	}
	for q, want := range map[string][]string{
		"REG": {"regex"}, "%": {"regex"}, "_": {"exact"}, "two": {"contains"}, "absent": nil,
	} {
		got, _ := get[Rules](e, request{method: http.MethodGet, pattern: PathRules, query: "q=" + url.QueryEscape(q)})
		var names []string
		for _, r := range got.Items {
			names = append(names, r.Name)
		}
		if !slices.Equal(names, want) {
			t.Errorf("q=%s: %q, want %q", q, names, want)
		}
	}
	errorOf(e, request{method: http.MethodGet, pattern: PathRules, query: "sort=x"}, http.StatusBadRequest, webapi.CodeBadRequest)
	errorOf(e, request{method: http.MethodGet, pattern: PathRules, query: "before=garbage"}, http.StatusBadRequest, webapi.CodeBadCursor)
}

func TestSectionChanges(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("help", "help", "Hi")
	in.OnlyIn, in.Cooldown = []snowflake.ID{chanA}, "90s"
	made, summary := get[Rule](e, request{method: http.MethodPost, pattern: PathRules, body: in})
	if made.Name != "help" || made.Cooldown != "1m30s" || !slices.Equal(made.OnlyIn, []snowflake.ID{chanA}) || made.NotIn == nil ||
		*made.CreatedBy != staffID || made.UpdatedBy != nil || made.People[staffID].Name == "" || summary != "auto response help: create" {
		t.Fatalf("created %+v, summary %q", made, summary)
	}
	e.wantActive("after POST", "help")

	in.Response = "Hello"
	edited, summary := get[Rule](e, request{
		method: http.MethodPatch, pattern: PathRule, id: made.ID, viewer: modID, body: EditRule{Rule: in, BaseUpdatedAt: made.UpdatedAt},
	})
	if edited.Response != "Hello" || *edited.UpdatedBy != modID || edited.People[modID].Name == "" || summary != "auto response help: edit" {
		t.Errorf("edited %+v, summary %q", edited, summary)
	}
	body := errorOf(e, request{
		method: http.MethodPatch, pattern: PathRule, id: made.ID, body: EditRule{Rule: in, BaseUpdatedAt: made.UpdatedAt},
	}, http.StatusConflict, webapi.CodeConflict)
	if body.Message != msgEditStale().English() {
		t.Errorf("conflict %+v", body)
	}
	errorOf(e, request{
		method: http.MethodPatch, pattern: PathEnabled, id: made.ID, body: SetEnabled{BaseUpdatedAt: made.UpdatedAt},
	}, http.StatusConflict, webapi.CodeConflict)
	errorOf(e, request{ // no base
		method: http.MethodPatch, pattern: PathRule, id: made.ID, body: EditRule{Rule: in},
	}, http.StatusConflict, webapi.CodeConflict)

	off, summary := get[Rule](e, request{
		method: http.MethodPatch, pattern: PathEnabled, id: made.ID, body: SetEnabled{BaseUpdatedAt: edited.UpdatedAt},
	})
	if off.Enabled || summary != "auto response help: disable" {
		t.Errorf("switched off %+v, summary %q", off, summary)
	}
	e.wantActive("switched off")
	on, summary := get[Rule](e, request{
		method: http.MethodPatch, pattern: PathEnabled, id: made.ID, body: SetEnabled{Enabled: true, BaseUpdatedAt: off.UpdatedAt},
	})
	if !on.Enabled || summary != "auto response help: enable" {
		t.Errorf("switched on %+v, summary %q", on, summary)
	}
	if got, _ := get[Rule](e, request{method: http.MethodGet, pattern: PathRule, id: made.ID}); !got.UpdatedAt.Equal(on.UpdatedAt) || got.ID != made.ID {
		t.Errorf("read %+v", got)
	}

	del, summary := get[Deleted](e, request{method: http.MethodDelete, pattern: PathRule, id: made.ID})
	if del != (Deleted{ID: made.ID, Name: "help"}) || summary != "auto response help: delete" {
		t.Errorf("deleted %+v, summary %q", del, summary)
	}
	for _, q := range []request{
		{method: http.MethodGet, pattern: PathRule, id: made.ID},
		{method: http.MethodDelete, pattern: PathRule, id: made.ID},
		{method: http.MethodPatch, pattern: PathRule, id: made.ID, body: EditRule{Rule: in, BaseUpdatedAt: time.Now()}},
		{method: http.MethodPatch, pattern: PathEnabled, id: made.ID, body: SetEnabled{}},
		{method: http.MethodGet, pattern: PathRule, id: 0},
		{method: http.MethodGet, pattern: PathRule, id: -1},
	} {
		errorOf(e, q, http.StatusNotFound, webapi.CodeNotFound)
	}
}

// TestDeletingRuleNeedsManageMessages: a rule that deletes the matched message is saved, switched on and
// imported only by a viewer who may delete messages themselves; without it Staff keep every change, and may
// switch such a rule off.
func TestDeletingRuleNeedsManageMessages(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	refused := func(what string, q request) {
		t.Helper()
		body := errorOf(e, q, http.StatusUnprocessableEntity, webapi.CodeValidation)
		if len(body.Fields) != 1 || body.Fields[0].Field != "deleteMessage" || body.Fields[0].Message != "Delete the message: needs Manage Messages." {
			t.Errorf("%s: fields %+v", what, body.Fields)
		}
	}
	in := input("all", ".", "x")
	in.DeleteMessage = true
	refused("create", request{method: http.MethodPost, pattern: PathRules, body: in})
	made, _ := get[Rule](e, request{method: http.MethodPost, pattern: PathRules, body: in, viewer: modID})
	refused("edit", request{method: http.MethodPatch, pattern: PathRule, id: made.ID, body: EditRule{Rule: in, BaseUpdatedAt: made.UpdatedAt}})
	off, _ := get[Rule](e, request{method: http.MethodPatch, pattern: PathEnabled, id: made.ID, body: SetEnabled{BaseUpdatedAt: made.UpdatedAt}})
	on := request{method: http.MethodPatch, pattern: PathEnabled, id: made.ID, body: SetEnabled{Enabled: true, BaseUpdatedAt: off.UpdatedAt}}
	refused("enable", on)
	on.viewer = ownerID
	get[Rule](e, on)

	file := string(carlFile(t, carlTrig(1, "gone", "{delete}x", nil)))
	rec, _ := e.uploadBy(staffID, [2]string{ImportFile, file})
	if body := decode[webapi.Envelope](t, rec, http.StatusUnprocessableEntity).Error; len(body.Fields) != 1 || body.Fields[0].Field != "deleteMessage" {
		t.Errorf("import: %+v", body)
	}
}

// TestSectionRefusals: a refused rule is 422, each reason at its field in the viewer's language.
func TestSectionRefusals(t *testing.T) {
	t.Parallel()
	in := input("", "a(?=b)", "x")
	in.MatchType = MatchRegex
	q := request{method: http.MethodPost, pattern: PathRules, body: in}
	e := newEnv(t)
	body := errorOf(e, q, http.StatusUnprocessableEntity, webapi.CodeValidation)
	got := map[string]string{}
	for _, f := range body.Fields {
		got[f.Field] = f.Message
	}
	if len(got) != 2 || got["name"] != "Name empty." || got["pattern"] != "Pattern invalid: invalid or unsupported Perl syntax: (?=" {
		t.Errorf("fields %+v", body.Fields)
	}
	if n := len(e.active()); n != 0 {
		t.Errorf("%d rules saved", n)
	}

	pseudo := newEnvWith(t, i18ntest.Pseudo(t))
	pseudo.envelope = i18ntest.Pseudo(t)
	q.body = RuleInput{Cooldown: "x"}
	body = errorOf(pseudo, q, http.StatusUnprocessableEntity, webapi.CodeValidation)
	texts := append(make([]string, 0, 5), body.Message)
	for _, f := range body.Fields {
		texts = append(texts, strings.ReplaceAll(f.Message, "1d", "")) // a duration, as typed
	}
	if len(texts) != 5 {
		t.Errorf("texts %q", texts)
	}
	i18ntest.NoEnglish(t, texts...)
	id := pseudo.add(input("a", "a", "a"))
	body = errorOf(pseudo, request{method: http.MethodPatch, pattern: PathEnabled, id: id, body: SetEnabled{}}, http.StatusConflict, webapi.CodeConflict)
	i18ntest.NoEnglish(t, body.Message)
	_, summary := get[Deleted](pseudo, request{method: http.MethodDelete, pattern: PathRule, id: id})
	i18ntest.NoEnglish(t, summary)
}

func TestSectionTest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ask := func(in Test) Tested {
		t.Helper()
		out, summary := get[Tested](e, request{method: http.MethodPost, pattern: PathTest, body: in})
		if summary != "" || out.Captures == nil {
			t.Errorf("summary %q, captures %v", summary, out.Captures)
		}
		return out
	}
	regex := Test{MatchType: MatchRegex, Pattern: `(?P<what>\w+) v(\d+)(-beta)?`, Response: "{user} {mention} {channel} {what} {2}{3}", Message: "kei v3"}
	got := ask(regex)
	want := Tested{Matches: true, Response: `view\_er @view_er #channel kei 3`, Captures: []Capture{
		{Keys: []string{"0"}, Value: "kei v3", Took: true},
		{Keys: []string{"1", "what"}, Value: "kei", Took: true},
		{Keys: []string{"2"}, Value: "3", Took: true},
		{Keys: []string{"3"}},
	}}
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Errorf("tested %+v, want %+v", got, want)
	}
	regex.Message = "KEI V3"
	if got := ask(regex); got.Matches || got.Response != "" || len(got.Captures) != 0 {
		t.Errorf("without a match %+v", got)
	}
	regex.IgnoreCase = true
	if got := ask(regex); !got.Matches {
		t.Error("ignore case isn't used")
	}
	if got := ask(Test{MatchType: MatchWord, Pattern: "cat", Message: "a cat"}); !got.Matches || got.Response != "" || len(got.Captures) != 0 {
		t.Errorf("a word, no response yet: %+v", got)
	}
	many := ask(Test{MatchType: MatchRegex, Pattern: strings.Repeat("(a)", 10) + "(?P<last>b)(c)", Message: strings.Repeat("a", 10) + "bc"})
	if n := len(many.Captures); n != 11 || !slices.Equal(many.Captures[10].Keys, []string{"last"}) {
		t.Errorf("captures past {9} %+v", many.Captures)
	}

	regex.Pattern, regex.Response, regex.Message = "(?=a)", strings.Repeat("x", MaxResponse+1), strings.Repeat("é", MaxSample+1)
	body := errorOf(e, request{method: http.MethodPost, pattern: PathTest, body: regex}, http.StatusUnprocessableEntity, webapi.CodeValidation)
	fields := make([]string, 0, len(body.Fields))
	for _, f := range body.Fields {
		fields = append(fields, f.Field)
	}
	if !slices.Equal(fields, []string{"pattern", "response", "message"}) {
		t.Errorf("refused %q", fields)
	}
	if n := len(e.active()); n != 0 {
		t.Errorf("a test saved %d rules", n)
	}
}

// TestSectionRoles: the picker's roles leave @everyone out, highest first; a rule keeps its roles
// through the API, one the server no longer has included, and a refusal is at its field.
func TestSectionRoles(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	out, _ := get[pickers.Roles](e, request{method: http.MethodGet, pattern: PathRoles})
	ids := make([]snowflake.ID, 0, len(out.Roles))
	for _, r := range out.Roles {
		ids = append(ids, r.ID)
	}
	if want := []snowflake.ID{staffRole, modRole, exemptRole}; !slices.Equal(ids, want) || out.Roles[0].Position != 5 {
		t.Errorf("roles %+v, want %v", out.Roles, want)
	}

	const deleted = snowflake.ID(1215000000000000039)
	want := []snowflake.ID{modRole, deleted}
	in := input("a", "a", "a")
	in.NotForRoles = []snowflake.ID{deleted, modRole}
	made, _ := get[Rule](e, request{method: http.MethodPost, pattern: PathRules, body: in})
	in.NotForRoles, in.Response = made.NotForRoles, "b"
	saved, _ := get[Rule](e, request{method: http.MethodPatch, pattern: PathRule, id: made.ID, body: EditRule{Rule: in, BaseUpdatedAt: made.UpdatedAt}})
	list, _ := get[Rules](e, request{method: http.MethodGet, pattern: PathRules})
	if !slices.Equal(made.NotForRoles, want) || !slices.Equal(saved.NotForRoles, want) || len(list.Items) != 1 ||
		!slices.Equal(list.Items[0].NotForRoles, want) {
		t.Errorf("created %v, saved %v, list %+v; want %v", made.NotForRoles, saved.NotForRoles, list.Items, want)
	}

	in.Name, in.NotForRoles = "b", []snowflake.ID{discordtest.GuildID}
	body := errorOf(e, request{method: http.MethodPost, pattern: PathRules, body: in}, http.StatusUnprocessableEntity, webapi.CodeValidation)
	if len(body.Fields) != 1 || body.Fields[0].Field != fieldNotFor || body.Fields[0].Message != "Roles can't include @everyone." {
		t.Errorf("fields %+v", body.Fields)
	}
}

func TestSectionChannels(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for viewer, want := range map[snowflake.ID][]snowflake.ID{
		staffID: {category, chanB, chanA},
		ownerID: {category, chanB, chanA, hidden},
	} {
		out, _ := get[pickers.Channels](e, request{method: http.MethodGet, pattern: PathChannels, viewer: viewer})
		var ids []snowflake.ID
		for _, c := range out.Channels {
			ids = append(ids, c.ID)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("viewer %d: %v, want %v", viewer, ids, want)
			continue
		}
		if a := out.Channels[2]; a.Name != "c50" || a.ParentID == nil || *a.ParentID != category || out.Channels[1].ParentID != nil {
			t.Errorf("channels %+v", out.Channels)
		}
	}
}

// TestSectionOff: with auto responses Off (ADR 0032 §7) the section reads, changes, tests and imports rules
// with no job started and none kept in memory, and writes nothing to Discord; the next run answers
// with them.
func TestSectionOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.rules.Store(nil) // as built, before any job
	e.m.EnterOff(t.Context())
	in := input("help", "help", "Hi")
	made, _ := get[Rule](e, request{method: http.MethodPost, pattern: PathRules, body: in})
	in.Response = "Hello"
	edited, _ := get[Rule](e, request{method: http.MethodPatch, pattern: PathRule, id: made.ID, body: EditRule{Rule: in, BaseUpdatedAt: made.UpdatedAt}})
	off, _ := get[Rule](e, request{method: http.MethodPatch, pattern: PathEnabled, id: made.ID, body: SetEnabled{BaseUpdatedAt: edited.UpdatedAt}})
	get[Rule](e, request{method: http.MethodPatch, pattern: PathEnabled, id: made.ID, body: SetEnabled{Enabled: true, BaseUpdatedAt: off.UpdatedAt}})
	gone, _ := get[Rule](e, request{method: http.MethodPost, pattern: PathRules, body: input("gone", "gone", "x")})
	get[Deleted](e, request{method: http.MethodDelete, pattern: PathRule, id: gone.ID})
	rec, _ := e.upload([2]string{ImportFile, string(carlFile(t, carlTrig(1, "guide", "x", nil)))}, [2]string{ImportDryRun, "false"}, [2]string{ImportReplace, "false"})
	decode[ImportReport](t, rec, http.StatusOK)
	if l, _ := get[Rules](e, request{method: http.MethodGet, pattern: PathRules}); len(l.Items) != 2 {
		t.Errorf("list %+v", l)
	}
	for _, p := range []string{PathImageReader, PathChannels, PathRoles, PathTags} {
		if rec, _ := e.serve(request{method: http.MethodGet, pattern: p}); rec.Code != http.StatusOK {
			t.Errorf("GET %s: %d %s", p, rec.Code, rec.Body)
		}
	}
	if set := e.m.rules.Load(); set != nil {
		t.Errorf("%d rules kept in memory", len(set.rules))
	}
	if calls := e.rest.Calls(); len(calls) != 0 {
		t.Errorf("Discord calls %+v", calls)
	}

	if err := e.m.refresh(t.Context()); err != nil { // as the next run's job does
		t.Fatal(err)
	}
	e.wantActive("the next run", "help", "guide")
}
