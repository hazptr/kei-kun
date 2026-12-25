package tags

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// englishText renders a message in English, as the shipped catalog does.
type englishText struct{}

func (englishText) Text(m core.Msg) string { return m.English() }

// serve sends method path (the endpoint's pattern, with vars filled from path) with body as
// viewer, and returns the recorder: a *webapi.Error written as the dashboard writes it.
func (e *env) serve(method, pattern string, vars map[string]string, query string, body any, viewer snowflake.ID) *httptest.ResponseRecorder {
	e.t.Helper()
	rec, _ := e.serveAudited(method, pattern, vars, query, body, viewer)
	return rec
}

// serveAudited is serve, with the request's audit summary.
func (e *env) serveAudited(method, pattern string, vars map[string]string, query string, body any, viewer snowflake.ID) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	s, err := webapi.Collect(e.m)
	if err != nil {
		e.t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == pattern && ep.Method == method })
	if i < 0 {
		e.t.Fatalf("no endpoint %s %s", method, pattern)
	}
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	r := httptest.NewRequestWithContext(e.t.Context(), method, "/x?"+query, rd)
	r.Header.Set("Content-Type", "application/json")
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), e.viewer(viewer)))
	r = r.WithContext(ctx)
	for k, v := range vars {
		r.SetPathValue(k, v)
	}
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r); err != nil {
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			e.t.Fatalf("%s %s: %v", method, pattern, err)
		}
		var p webapi.Printer = englishText{}
		if e.envelope != nil {
			p = e.envelope
		}
		webapi.WriteError(rec, p, ae, "")
	}
	return rec, summary()
}

// viewer is id as the dashboard's gate sets them: their cached member, tags.manage among their
// capabilities when the access document grants it (a member the cache lacks: neither).
func (e *env) viewer(id snowflake.ID) webapi.Viewer {
	v := webapi.Viewer{UserID: id, Name: "viewer"}
	var member *discord.Member
	if cached, ok := e.client.Caches.Member(discordtest.GuildID, id); ok {
		member = &cached
	}
	mem, err := core.MemberFromCache(e.client.Caches, discordtest.GuildID, id, member)
	if err != nil {
		return v
	}
	v.Member = mem
	if e.m.access.Can(mem, CapManage) {
		v.Caps = []core.CapID{CapManage}
	}
	return v
}

// decode reads rec's body into v, failing unless the status is want.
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

// errorOf is rec's error envelope, failing unless the status and code are these.
func errorOf(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) webapi.ErrorBody {
	t.Helper()
	env := decode[webapi.Envelope](t, rec, status)
	if env.Error.Code != code {
		t.Fatalf("code %q, want %q: %s", env.Error.Code, code, rec.Body)
	}
	return env.Error
}

func idVar(id int64) map[string]string { return map[string]string{"id": fmt.Sprint(id)} }

func TestSectionList(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if got := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, "", nil, staffID), http.StatusOK); len(got.Items) != 0 || got.Next != "" {
		t.Errorf("empty list %+v", got)
	}
	e.create("cf", "Cloudflare\nchallenge\t page", "cloudflare")
	e.create("Rules", strings.Repeat("r", 300))
	e.create("ua", "100%_match")
	page := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, "limit=2", nil, staffID), http.StatusOK)
	if len(page.Items) != 2 || page.Items[0].Name != "cf" || page.Items[1].Name != "Rules" || page.Next == "" {
		t.Fatalf("page 1 %+v", page)
	}
	cf := page.Items[0]
	if cf.Preview != "Cloudflare challenge page" || !slices.Equal(cf.Aliases, []string{"cloudflare"}) || cf.OwnerID != staffID {
		t.Errorf("row %+v", cf)
	}
	if p := page.Items[1].Preview; len([]rune(p)) != maxPreview+1 || !strings.HasSuffix(p, "…") {
		t.Errorf("long preview %d runes", len([]rune(p)))
	}
	if page.People[staffID].Name != "user "+staffID.String() {
		t.Errorf("people %+v", page.People)
	}
	next := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, "limit=2&before="+page.Next, nil, staffID), http.StatusOK)
	if len(next.Items) != 1 || next.Items[0].Name != "ua" || next.Next != "" {
		t.Errorf("page 2 %+v", next)
	}
	for q, want := range map[string][]string{
		"CLOUD":  {"cf"}, // an alias
		"rul":    {"Rules"},
		"page":   {"cf"}, // the body
		"%":      {"ua"}, // a literal %, not a wildcard
		"_m":     {"ua"},
		"absent": {},
	} {
		got := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, "q="+url.QueryEscape(q), nil, staffID), http.StatusOK)
		var names []string
		for _, it := range got.Items {
			names = append(names, it.Name)
		}
		if !slices.Equal(names, want) {
			t.Errorf("q=%s: %q, want %q", q, names, want)
		}
	}
	errorOf(t, e.serve(http.MethodGet, PathTags, nil, "sort=x", nil, staffID), http.StatusBadRequest, webapi.CodeBadRequest)
	errorOf(t, e.serve(http.MethodGet, PathTags, nil, "before=garbage", nil, staffID), http.StatusBadRequest, webapi.CodeBadCursor)
}

func TestSectionChanges(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	created := decode[Tag](t, e.serve(http.MethodPost, PathTags, nil, "", CreateTag{Name: "cf", Content: "Cloudflare"}, staffID), http.StatusOK)
	if created.Name != "cf" || created.Content != "Cloudflare" || created.OwnerID != staffID || created.UpdatedBy != nil ||
		created.Aliases == nil || created.People[staffID].Name == "" {
		t.Fatalf("created %+v", created)
	}
	if hit, ok := e.m.index.get().lookup("cf"); !ok || hit.id != created.ID {
		t.Error("dashboard create not indexed")
	}
	body := errorOf(t, e.serve(http.MethodPost, PathTags, nil, "", CreateTag{Name: "CF", Content: "x"}, staffID), http.StatusUnprocessableEntity, webapi.CodeValidation)
	if body.Message != english(msgNameTaken(core.Quoted("CF"))) {
		t.Errorf("refusal message %q", body.Message)
	}
	errorOf(t, e.serve(http.MethodPost, PathTags, nil, "", CreateTag{Name: "new", Content: " "}, staffID), http.StatusUnprocessableEntity, webapi.CodeValidation)

	got := decode[Tag](t, e.serve(http.MethodGet, PathTag, idVar(created.ID), "", nil, memberID), http.StatusOK)
	if got.ID != created.ID {
		t.Errorf("get %+v", got)
	}
	errorOf(t, e.serve(http.MethodGet, PathTag, idVar(999999), "", nil, staffID), http.StatusNotFound, webapi.CodeNotFound)
	for _, bad := range []string{"0", "-1", "+1", "x", "99999999999999999999"} {
		errorOf(t, e.serve(http.MethodGet, PathTag, map[string]string{"id": bad}, "", nil, staffID), http.StatusNotFound, webapi.CodeNotFound)
	}

	edited := decode[Tag](t, e.serve(http.MethodPatch, PathTag, idVar(created.ID), "", EditTag{BaseUpdatedAt: created.UpdatedAt, Content: "New"}, modID), http.StatusOK)
	if edited.Content != "New" || edited.UpdatedBy == nil || *edited.UpdatedBy != modID || edited.People[modID].Name == "" {
		t.Errorf("edited %+v", edited)
	}
	// Another editor's save, still on the first version, is refused, as is one without a base.
	for _, stale := range []EditTag{{BaseUpdatedAt: created.UpdatedAt, Content: "Other"}, {Content: "Other"}} {
		body := errorOf(t, e.serve(http.MethodPatch, PathTag, idVar(created.ID), "", stale, staffID), http.StatusConflict, webapi.CodeConflict)
		if body.Message != english(msgEditStale()) {
			t.Errorf("stale edit %q", body.Message)
		}
	}
	if got := decode[Tag](t, e.serve(http.MethodGet, PathTag, idVar(created.ID), "", nil, staffID), http.StatusOK); got.Content != "New" {
		t.Errorf("after a stale edit %+v", got)
	}
	withAlias := decode[Tag](t, e.serve(http.MethodPost, PathAliases, idVar(created.ID), "", AddAlias{Alias: "cloudflare"}, staffID), http.StatusOK)
	if !slices.Equal(withAlias.Aliases, []string{"cloudflare"}) {
		t.Errorf("aliases %q", withAlias.Aliases)
	}
	errorOf(t, e.serve(http.MethodPost, PathAliases, idVar(created.ID), "", AddAlias{Alias: "CF"}, staffID), http.StatusUnprocessableEntity, webapi.CodeValidation)
	vars := map[string]string{"id": fmt.Sprint(created.ID), "name": "CloudFlare"}
	if got := decode[Tag](t, e.serve(http.MethodDelete, PathAlias, vars, "", nil, staffID), http.StatusOK); len(got.Aliases) != 0 {
		t.Errorf("after unalias %q", got.Aliases)
	}
	errorOf(t, e.serve(http.MethodDelete, PathAlias, vars, "", nil, staffID), http.StatusUnprocessableEntity, webapi.CodeValidation)

	del := decode[Deleted](t, e.serve(http.MethodDelete, PathTag, idVar(created.ID), "", nil, staffID), http.StatusOK)
	if del.ID != created.ID || del.Name != "cf" {
		t.Errorf("deleted %+v", del)
	}
	errorOf(t, e.serve(http.MethodDelete, PathTag, idVar(created.ID), "", nil, staffID), http.StatusNotFound, webapi.CodeNotFound)
	errorOf(t, e.serve(http.MethodPatch, PathTag, idVar(created.ID), "", EditTag{Content: "x"}, staffID), http.StatusNotFound, webapi.CodeNotFound)
	if _, ok := e.m.index.get().lookup("cf"); ok {
		t.Error("deleted tag still indexed")
	}
}

// TestSectionCaps: the section is every staff member's (dashboard.use) to read; each change is
// tags.manage. The dashboard enforces both (ADR 0018 §8).
func TestSectionCaps(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s, err := webapi.Collect(e.m)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(s.Endpoints))
	for _, ep := range s.Endpoints {
		got = append(got, ep.Method+" "+ep.Path+" "+string(ep.Cap))
	}
	want := []string{
		"POST /tags/import tags.import", "GET /tags/export tags.manage", "GET /tags dashboard.use", "POST /tags tags.manage", "GET /tags/{id} dashboard.use", "PATCH /tags/{id} tags.manage",
		"DELETE /tags/{id} tags.manage", "POST /tags/{id}/aliases tags.manage", "DELETE /tags/{id}/aliases/{name} tags.manage",
		"GET /roles dashboard.use",
	}
	if s.Cap != webapi.CapUse || !slices.Equal(got, want) {
		t.Errorf("section %s, endpoints %q, want %q", s.Cap, got, want)
	}
}

// TestDeclarations pins the module's capability and gates: grants are stored by ID.
func TestDeclarations(t *testing.T) {
	t.Parallel()
	c := Capabilities()
	if len(c) != 2 || c[0].ID != "tags.manage" || fmt.Sprint(c[0].Default) != "{[staff] [] true}" ||
		c[0].Permission != discord.PermissionManageMessages || c[0].Required || c[0].Dangerous || c[0].Sensitive ||
		c[1].ID != "tags.import" || fmt.Sprint(c[1].Default) != "{[] [] false}" || c[1].Permission != 0 ||
		!c[1].Dangerous || c[1].Sensitive {
		t.Errorf("capabilities %+v", c)
	}
	e := newEnv(t)
	caps := map[string]core.CapID{}
	for _, cmd := range e.m.Commands() {
		maps.Copy(caps, cmd.Caps)
	}
	if got := fmt.Sprint(caps); got != "map[/tag:public /tags/alias:tags.manage /tags/create:tags.manage "+
		"/tags/delete:tags.manage /tags/edit:tags.manage /tags/export:tags.manage /tags/info:public /tags/list:public]" {
		t.Errorf("Caps %s", got)
	}
	if got := fmt.Sprint(e.m.ComponentCaps()); got != "map[/create:tags.manage /edit/{id}/{since}:tags.manage "+
		"/post-list/{caller}/{embeds}:public /post-tag/{caller}/{embeds}/{about}:public /post/{caller}/{embeds}/{about}:public]" {
		t.Errorf("ComponentCaps %s", got)
	}
}

func TestSectionWithoutPeoplePanics(t *testing.T) {
	t.Parallel()
	if _, err := webapi.Collect(&Module{}); err == nil {
		t.Error("collected a section without People")
	}
}

func TestPreview(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"a\n\n b\t\tc":                     "a b c",
		strings.Repeat("é", maxPreview+1): strings.Repeat("é", maxPreview) + "…",
		strings.Repeat("x", maxPreview):    strings.Repeat("x", maxPreview),
	} {
		if got := preview(in); got != want {
			t.Errorf("preview(%q) = %q", in[:min(len(in), 20)], got)
		}
	}
	if likeEscape(`a%b_c\`) != `a\%b\_c\\` {
		t.Error("likeEscape")
	}
}

// TestSectionOff: with tags Off (ADR 0032 §7) the section reads and changes the tags with no job started
// and nothing kept in memory or written to Discord; the next run answers with them.
func TestSectionOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{noLoad: true})
	e.m.EnterOff(t.Context())
	made := decode[Tag](t, e.serve(http.MethodPost, PathTags, nil, "", CreateTag{Name: "cf", Content: "x"}, staffID), http.StatusOK)
	decode[Tag](t, e.serve(http.MethodPost, PathAliases, idVar(made.ID), "", AddAlias{Alias: "cloudflare"}, staffID), http.StatusOK)
	got := decode[Tag](t, e.serve(http.MethodGet, PathTag, idVar(made.ID), "", nil, staffID), http.StatusOK)
	decode[Tag](t, e.serve(http.MethodPatch, PathTag, idVar(made.ID), "", EditTag{BaseUpdatedAt: got.UpdatedAt, Content: "Cloudflare"}, staffID), http.StatusOK)
	if rep := decode[ImportReport](t, e.upload([2]string{ImportFile, carlBody}, [2]string{ImportDryRun, "false"}), http.StatusOK); rep.Created != 2 {
		t.Errorf("import %+v", rep)
	}
	gone := decode[Tag](t, e.serve(http.MethodPost, PathTags, nil, "", CreateTag{Name: "gone", Content: "x"}, staffID), http.StatusOK)
	decode[Deleted](t, e.serve(http.MethodDelete, PathTag, idVar(gone.ID), "", nil, staffID), http.StatusOK)
	if l := decode[Tags](t, e.serve(http.MethodGet, PathTags, nil, "", nil, staffID), http.StatusOK); len(l.Items) != 3 {
		t.Errorf("list %+v", l)
	}
	decode[pickers.Roles](t, e.serve(http.MethodGet, PathRoles, nil, "", nil, staffID), http.StatusOK)
	if rec := e.serve(http.MethodGet, PathExport, nil, "", nil, staffID); rec.Code != http.StatusOK {
		t.Errorf("export %d", rec.Code)
	}
	if _, ok := e.m.index.get().lookup("cf"); ok {
		t.Error("the tags are kept in memory")
	}
	if calls := e.rest.Calls(); len(calls) != 0 {
		t.Errorf("Discord calls %+v", calls)
	}

	e.load() // as the next run's job does
	if hit, ok := e.m.index.get().lookup("cloudflare"); !ok || hit.id != made.ID {
		t.Error("the next run doesn't know the tag")
	}
}

// onLog calls fn at the first record with message msg.
type onLog struct {
	slog.Handler
	msg string
	fn  func()
}

func (onLog) Enabled(context.Context, slog.Level) bool { return true }

func (h onLog) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == h.msg {
		h.fn()
	}
	return h.Handler.Handle(ctx, r)
}

// TestSectionPageClosed: a page closed once its change is stored doesn't keep the change from the
// commands: !tag answers the new text at once, not after the job's next look.
func TestSectionPageClosed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create("rules", "Old.")
	before, _ := e.tag(id)
	ctx, closePage := context.WithCancel(t.Context())
	defer closePage()
	e.m.log = slog.New(onLog{Handler: slog.DiscardHandler, msg: "tag changed", fn: closePage})
	r := httptest.NewRequestWithContext(webapi.WithViewer(ctx, e.viewer(staffID)), http.MethodPatch, "/x", nil)
	r.SetPathValue("id", fmt.Sprint(id))
	// The answer is lost with the page.
	_, _ = e.m.editTag(r, EditTag{Content: "New.", BaseUpdatedAt: before.UpdatedAt})
	if ctx.Err() == nil {
		t.Fatal("the change was never stored")
	}
	if got, ok := e.m.index.get().lookup("rules"); !ok || got.content != "New." {
		t.Errorf("the commands have %+v, want the new text", got)
	}
}

// TestRefusedFields: a refused change answers 422 with every refused field and its message; the first
// one is the answer's own.
func TestRefusedFields(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create("cf", "x", "cloudflare")
	was, _ := e.tag(id)
	long, bad := strings.Repeat("x", MaxContent+1), &Embed{Title: "t", Color: -1}
	everyone := []snowflake.ID{discordtest.GuildID}
	for _, tt := range []struct {
		name, method, pattern string
		vars                  map[string]string
		body                  any
		want                  []webapi.FieldError
	}{
		{"new, all", http.MethodPost, PathTags, nil, CreateTag{Name: "a b", Content: long, Embed: bad, AllowedRoles: everyone}, []webapi.FieldError{
			{Field: "name", Message: english(msgNameChars())},
			{Field: "embed", Message: "Embed color invalid."},
			{Field: "content", Message: english(msgContentLong(MaxContent))},
			{Field: "allowedRoles", Message: english(msgRolesEveryone())},
		}},
		{
			"new, taken", http.MethodPost, PathTags, nil,
			CreateTag{Name: "Cloudflare", Content: "x"},
			[]webapi.FieldError{{Field: "name", Message: english(msgNameTaken(core.Quoted("Cloudflare")))}},
		},
		{"edit", http.MethodPatch, PathTag, idVar(id), EditTag{BaseUpdatedAt: was.UpdatedAt, AllowedRoles: everyone}, []webapi.FieldError{
			{Field: "content", Message: english(msgContentEmpty())}, {Field: "allowedRoles", Message: english(msgRolesEveryone())},
		}},
		{"alias", http.MethodPost, PathAliases, idVar(id), AddAlias{Alias: "a b"}, []webapi.FieldError{{Field: "alias", Message: english(msgNameChars())}}},
		{
			"alias, taken", http.MethodPost, PathAliases, idVar(id),
			AddAlias{Alias: "CF"},
			[]webapi.FieldError{{Field: "alias", Message: english(msgNameTaken(core.Quoted("CF")))}},
		},
		{
			"unalias", http.MethodDelete, PathAlias,
			map[string]string{"id": fmt.Sprint(id), "name": "cf"},
			nil,
			[]webapi.FieldError{{Message: english(msgNotAlias(core.Quoted("cf")))}},
		},
	} {
		got := errorOf(t, e.serve(tt.method, tt.pattern, tt.vars, "", tt.body, staffID), http.StatusUnprocessableEntity, webapi.CodeValidation)
		for i := range got.Fields {
			got.Fields[i].Code = ""
		}
		if got.Message != tt.want[0].Message || !slices.Equal(got.Fields, tt.want) {
			t.Errorf("%s: %q, fields %+v, want %+v", tt.name, got.Message, got.Fields, tt.want)
		}
	}
}

// TestLimitRefusals: a limit reached is refused with its message alone, naming no field.
func TestLimitRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create("cf", "x")
	for i := range MaxAliases {
		e.must(e.m.alias(t.Context(), e.actor(staffID), id, "a"+string(rune('a'+i))))
	}
	e.bulk(MaxTags - 1)
	for _, tt := range []struct {
		pattern string
		vars    map[string]string
		body    any
		want    string
	}{
		{PathTags, nil, CreateTag{Name: "over", Content: "x"}, english(msgTagsFull(MaxTags))},
		{PathAliases, idVar(id), AddAlias{Alias: "over"}, english(msgAliasesFull(MaxAliases))},
	} {
		got := errorOf(t, e.serve(http.MethodPost, tt.pattern, tt.vars, "", tt.body, staffID), http.StatusUnprocessableEntity, webapi.CodeValidation)
		if got.Message != tt.want || len(got.Fields) != 1 || got.Fields[0].Field != "" || got.Fields[0].Message != tt.want {
			t.Errorf("%s: %q, fields %+v, want %q alone", tt.pattern, got.Message, got.Fields, tt.want)
		}
	}
}

// TestFailedSaveReloads: a save the database failed reloads the index all the same, since a lost answer
// doesn't say whether the change was stored.
func TestFailedSaveReloads(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.create("rules", "old")
	was, _ := e.tag(id)
	if _, err := e.pool.Exec(t.Context(), `ALTER TABLE tags ADD CONSTRAINT broken CHECK (content <> 'broken')`); err != nil {
		t.Fatal(err)
	}
	// Stored, but not in the index yet.
	saved := e.must(e.m.create(t.Context(), e.actor(staffID), "stored", Body{Content: "x"}, Options{}))
	r := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), e.viewer(staffID)), http.MethodPatch, "/x", nil)
	r.SetPathValue("id", fmt.Sprint(id))
	_, err := e.m.editTag(r, EditTag{Content: "broken", BaseUpdatedAt: was.UpdatedAt})
	if _, ok := refusal(err); err == nil || ok {
		t.Fatalf("editTag = %v, want the database's error", err)
	}
	if hit, ok := e.m.index.get().lookup("stored"); !ok || hit.id != saved.ID {
		t.Error("the index wasn't reloaded")
	}
}

// serverIn is testLocales with another language for the server than for the viewer.
type serverIn struct {
	testLocales
	server *i18n.Printer
}

func (l serverIn) ForServer() *i18n.Printer { return l.server }

// TestAuditLanguage: the audit trail has a change in the server's language, whatever the viewer's, and
// nothing for a refused one.
func TestAuditLanguage(t *testing.T) {
	t.Parallel()
	german := i18ntest.Translated(t, "de", map[string]string{
		"tags.audit_created": "Tag {name}: neu", "tags.audit_edited": "Tag {name}: bearbeitet", "tags.audit_deleted": "Tag {name}: gelöscht",
		"tags.audit_alias": "Tag {name}: Alias {alias}", "tags.audit_unalias": "Tag {name}: ohne {alias}",
	}).Printer(language.German)
	english := i18ntest.Catalog(t).Printer()
	for _, tt := range []struct {
		name   string
		server *i18n.Printer
		want   []string
	}{
		{"English", english, []string{"tag CF: create", "tag CF: edit", "tag CF: alias Cloud", "tag CF: unalias Cloud", "", "tag CF: delete"}},
		{"German", german, []string{"Tag CF: neu", "Tag CF: bearbeitet", "Tag CF: Alias Cloud", "Tag CF: ohne Cloud", "", "Tag CF: gelöscht"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.m.locales = serverIn{testLocales{i18ntest.Fixed{Printer: english}}, tt.server}
			rec, summary := e.serveAudited(http.MethodPost, PathTags, nil, "", CreateTag{Name: "CF", Content: "x"}, staffID)
			made, got := decode[Tag](t, rec, http.StatusOK), append(make([]string, 0, len(tt.want)), summary)
			for _, c := range []struct {
				method, pattern, alias string
				body                   any
			}{
				{http.MethodPatch, PathTag, "", EditTag{BaseUpdatedAt: made.UpdatedAt, Content: "y"}},
				{http.MethodPost, PathAliases, "", AddAlias{Alias: "Cloud"}},
				{http.MethodDelete, PathAlias, "cloud", nil},
				{http.MethodPost, PathAliases, "", AddAlias{Alias: "cf"}},
				{http.MethodDelete, PathTag, "", nil},
			} {
				vars := idVar(made.ID)
				vars["name"] = c.alias
				_, summary := e.serveAudited(c.method, c.pattern, vars, "", c.body, staffID)
				got = append(got, summary)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("summaries %q, want %q", got, tt.want)
			}
		})
	}
}
