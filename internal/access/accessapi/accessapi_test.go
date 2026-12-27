package accessapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/access/accessapi"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people/peopletest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

const (
	guild     = discordtest.GuildID // @everyone's role ID
	staffRole = snowflake.ID(21)
	modRole   = snowflake.ID(22)
	helpRole  = snowflake.ID(23)
	plainRole = snowflake.ID(24)
	modLog    = snowflake.ID(77)
	adminID   = snowflake.ID(501)
	editorID  = snowflake.ID(502)
	staffID   = snowflake.ID(503)
	memberID  = snowflake.ID(504)
	leftID    = snowflake.ID(505)
	brokenID  = snowflake.ID(506)
)

// The test catalog's capabilities and scope.
const (
	capView   core.CapID   = "test.view"   // Staff
	capBan    core.CapID   = "test.ban"    // Moderators + hand, Ban Members required, dangerous
	capStatus core.CapID   = "test.status" // Staff, everyone OK
	capRead   core.CapID   = "test.read"   // Staff, sensitive
	capEdit   core.CapID   = "settings.test"
	scopeExem core.ScopeID = "test.exempt" // Staff, its editor settings.test
)

func msg(s string) core.Msg {
	return core.Msg{ID: core.MsgID("test." + strings.ToLower(s)), Pattern: s}
}

func testCatalog(tb testing.TB) *access.Catalog {
	tb.Helper()
	staff, mods := []core.GroupID{core.GroupStaff}, []core.GroupID{core.GroupModerators}
	c, err := access.NewCatalog(
		access.Declarer{Name: "test", Caps: []core.Capability{
			{ID: capView, Label: msg("View"), Help: msg("v"), Default: core.Grant{Groups: staff}},
			{
				ID: capBan, Label: msg("Ban"), Help: msg("b"), Default: core.Grant{Groups: mods, Hand: true},
				Permission: discord.PermissionBanMembers, Required: true, Dangerous: true,
			},
			{ID: capStatus, Label: msg("Status"), Help: msg("s"), Default: core.Grant{Groups: staff}, EveryoneOK: true},
			{ID: capRead, Label: msg("Read"), Help: msg("r"), Default: core.Grant{Groups: staff}, Sensitive: true},
		}, Scopes: []core.Scope{{ID: scopeExem, Label: msg("Exempt"), Help: msg("e"), Search: msg("other words"), Default: staff}}},
		access.Declarer{Name: "settings", Caps: []core.Capability{{ID: capEdit, Label: msg("Edit test"), Help: msg("e"), Default: core.Grant{Groups: mods}}}},
		access.Declarer{Name: "dashboard", Caps: []core.Capability{{ID: webapi.CapUse, Label: msg("Use"), Help: msg("u"), Default: core.Grant{Groups: staff}, Sensitive: true}}},
		access.Declarer{Name: access.Name, Caps: access.Capabilities()},
		access.Declarer{Name: "shadowlog", Caps: []core.Capability{{ID: "shadowlog.view", Label: msg("View"), Help: msg("v"), Default: core.Grant{Groups: staff}, Sensitive: true}}},
	)
	if err != nil {
		tb.Fatal(err)
	}
	return c
}

// roleCache is the server's roles: @everyone, Staff, Mods, Helpers, Plain.
func roleCache(tb testing.TB) cache.Caches {
	tb.Helper()
	c := discordtest.Caches()
	c.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guild, OwnerID: 900}})
	for i, r := range []*discord.Role{
		{ID: guild, Name: "@everyone"},
		{ID: staffRole, Name: "Staff"},
		{ID: modRole, Name: "Mods"},
		{ID: helpRole, Name: "Helpers"},
		{ID: plainRole, Name: "Plain"},
	} {
		r.GuildID, r.Position = guild, 10-i
		c.AddRole(*r)
	}
	return c
}

// members answers the member check: memberID holds Helpers and Ban Members, leftID isn't a
// member, brokenID fails.
type members struct{}

func (members) Member(_ context.Context, user snowflake.ID) (core.Member, error) {
	switch user {
	case memberID:
		return core.Member{UserID: user, GuildOwnerID: 900, RoleIDs: []snowflake.ID{helpRole}, Permissions: discord.PermissionBanMembers}, nil
	case leftID:
		return core.Member{}, accessapi.ErrNotMember
	}
	return core.Member{}, errors.New("discord down")
}

// posts records the posts.
type posts struct {
	mu  sync.Mutex
	all []logpost.Post
	to  []snowflake.ID
}

func (p *posts) Enqueue(_ context.Context, ch snowflake.ID, post logpost.Post) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.all, p.to = append(p.all, post), append(p.to, ch)
}

func (p *posts) taken() []logpost.Post {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.all
	p.all, p.to = nil, nil
	return out
}

// env is the API over a registered access group in a fresh schema.
type env struct {
	api   *accessapi.API
	group *settings.Group
	svc   *access.Service
	posts *posts
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvOn(t, roleCache(t))
}

func newEnvOn(t *testing.T, roles cache.Caches) *env {
	t.Helper()
	return newEnvWith(t, roles, nil)
}

// newEnvWith is newEnvOn with pre run on the database before the group is registered.
func newEnvWith(t *testing.T, roles cache.Caches, pre func(pool *pgxpool.Pool)) *env {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	pool := testdb.Pool(t)
	if pre != nil {
		pre(pool)
	}
	def := access.SettingsSpec(guild).Default()
	def.StaffRoles, def.ModeratorRoles = []snowflake.ID{staffRole}, []snowflake.ID{modRole}
	doc, err := settings.Encode(access.SettingsSpec(guild), def)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(t.Context(), `WITH g AS (INSERT INTO guild_settings (guild_id, grp, value, version)
			VALUES ($1, $2, $3, 1) ON CONFLICT DO NOTHING RETURNING guild_id, grp, value)
		INSERT INTO guild_settings_audit (guild_id, grp, version, value, via) SELECT guild_id, grp, 1, value, 'seed' FROM g`,
		int64(guild), access.Name, doc); err != nil {
		t.Fatal(err)
	}
	reg := settings.NewRegistry(pool, guild, i18ntest.English(t), log)
	live, rep, err := settings.Register(t.Context(), reg, access.SettingsSpec(guild))
	if err != nil {
		t.Fatal(err)
	}
	var src core.Source[access.Settings]
	if live != nil {
		src = live
	}
	g, ok := reg.Group(access.Name)
	if !ok {
		t.Fatal("no access group")
	}
	svc := access.New(testCatalog(t), src, rep.Problems, log)
	p := &posts{}
	api, err := accessapi.New(accessapi.Deps{
		Service: svc, Group: g, GuildID: guild, Roles: roles, Members: members{}, People: &peopletest.Names{},
		Posts: p, Shared: core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}}),
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer(language.English)},
		Picker: func() map[core.CapID][]discord.Permissions {
			return map[core.CapID][]discord.Permissions{capBan: {discord.PermissionBanMembers}, capStatus: {discord.PermissionManageMessages, discord.PermissionAdministrator}}
		},
		Home: func(c core.CapID) (string, bool) {
			home, ok := map[core.CapID]string{capEdit: "test", capStatus: "nothing"}[c]
			return home, ok
		},
		Log: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &env{api: api, group: g, svc: svc, posts: p}
}

// The viewers, as the seeded document makes them: admin (Administrator) holds everything,
// editor (Mods: Moderators, so Staff) dashboard.use and settings.test, staff (Staff) dashboard.use
// alone. Caps is what the session was checked with; the API judges the member itself.
func admin() webapi.Viewer {
	return viewer(adminID, nil, discord.PermissionAdministrator, webapi.CapUse, capEdit, access.CapManage, capView)
}

func editor() webapi.Viewer {
	return viewer(editorID, []snowflake.ID{modRole}, 0, webapi.CapUse, capEdit)
}
func staff() webapi.Viewer { return viewer(staffID, []snowflake.ID{staffRole}, 0, webapi.CapUse) }

func viewer(id snowflake.ID, roles []snowflake.ID, perms discord.Permissions, caps ...core.CapID) webapi.Viewer {
	slices.Sort(caps)
	return webapi.Viewer{UserID: id, Name: "v", Caps: caps, Member: core.Member{UserID: id, RoleIDs: roles, Permissions: perms}}
}

// call serves one request as v; user fills {user}. It returns the response and the audit
// summary.
func (e *env) call(t *testing.T, v webapi.Viewer, method, path, user, body string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var ep webapi.Endpoint
	for _, x := range e.api.Endpoints() {
		if x.Method == method && x.Path == path {
			ep = x
		}
	}
	if ep.Serve == nil {
		t.Fatalf("no endpoint %s %s", method, path)
	}
	if ep.Cap != webapi.CapUse {
		t.Errorf("%s %s: cap %s, want dashboard.use", method, path, ep.Cap)
	}
	target := "/x"
	if i := strings.IndexByte(body, '?'); method == http.MethodGet && i == 0 {
		target, body = "/x"+body, ""
	}
	r := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	if user != "" {
		r.SetPathValue("user", user)
	}
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), v))
	r = r.WithContext(ctx)
	rec := httptest.NewRecorder()
	if err := ep.Serve(rec, r); err != nil {
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		webapi.WriteError(rec, englishText{}, ae, "")
	}
	return rec, summary()
}

type englishText struct{}

func (englishText) Text(m core.Msg) string { return m.English() }

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return v
}

type errorBody struct {
	Error struct {
		Code    string              `json:"code"`
		Message string              `json:"message"`
		Fields  []webapi.FieldError `json:"fields"`
		Data    *accessapi.Access   `json:"data"`
	} `json:"error"`
}

// patch sends p (its base revision filled with the current one unless set) as v.
func (e *env) patch(t *testing.T, v webapi.Viewer, p accessapi.Patch) (*httptest.ResponseRecorder, string) {
	t.Helper()
	if p.BaseRevision == 0 {
		p.BaseRevision = e.group.Snapshot().Version
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return e.call(t, v, http.MethodPatch, accessapi.PathAccess, "", string(b))
}

// store writes doc's keys straight through the group, as the CLI would: declaration rules
// aren't checked.
func (e *env) store(t *testing.T, values map[string]any) {
	t.Helper()
	p := settings.Patch{BaseVersion: e.group.Snapshot().Version, Values: map[string]json.RawMessage{}}
	for k, v := range values {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		p.Values[k] = b
	}
	if _, err := e.group.Set(t.Context(), settings.Actor{Via: settings.ViaCLI}, p); err != nil {
		t.Fatal(err)
	}
}

func ids(v ...snowflake.ID) *[]snowflake.ID {
	out := append([]snowflake.ID{}, v...)
	return &out
}

// wantStatus fails unless rec has status want (and, for an error, code).
func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, want int, code string) errorBody {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status %d, want %d: %s", rec.Code, want, rec.Body)
	}
	if code == "" {
		return errorBody{}
	}
	b := decode[errorBody](t, rec)
	if b.Error.Code != code {
		t.Fatalf("code %q, want %q: %s", b.Error.Code, code, rec.Body)
	}
	return b
}

// TestGet: the page as each viewer sees it: the built-in groups, the catalog with its flags and
// picker note, the scope editable by its editor only, manage for access.manage only.
func TestGet(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rec, _ := e.call(t, staff(), http.MethodGet, accessapi.PathAccess, "", "")
	wantStatus(t, rec, http.StatusOK, "")
	got := decode[accessapi.Access](t, rec)
	if got.Manage || got.Revision != 1 || got.Everyone != guild || !got.RolesKnown || len(got.Roles) != 5 {
		t.Errorf("page = manage %v revision %d everyone %s roles %v", got.Manage, got.Revision, got.Everyone, got.Roles)
	}
	if len(got.Groups) != 2 || got.Groups[0].ID != "staff" || !slices.Equal(got.Groups[0].Roles, []snowflake.ID{staffRole}) {
		t.Errorf("groups = %+v", got.Groups)
	}
	caps := map[string]accessapi.Capability{}
	var scope accessapi.Scope
	for _, d := range got.Declarers {
		if d.Name == "shadowlog" && d.Title != "Shadow log" {
			t.Errorf("shadowlog title = %q", d.Title)
		}
		for _, c := range d.Caps {
			caps[c.ID] = c
		}
		for _, s := range d.Scopes {
			scope = s
		}
	}
	// settings.test stands with the test feature, after its own; a home that isn't there moves nothing.
	if d := got.Declarers[0]; d.Name != "test" || len(d.Caps) != 5 || d.Caps[4].ID != string(capEdit) || d.Caps[2].ID != string(capStatus) {
		t.Errorf("test's permissions = %+v", d.Caps)
	}
	if slices.ContainsFunc(got.Declarers, func(d accessapi.Declarer) bool { return d.Name == "settings" }) {
		t.Error("a feature without a permission left is shown")
	}
	if c := caps[string(capBan)]; !c.Dangerous || !c.Required || !slices.Equal(c.Picker, []string{"Ban Members"}) || c.Permission == "" || c.Changed {
		t.Errorf("test.ban = %+v", c)
	}
	if c := caps[string(access.CapManage)]; !c.Locked || c.Picker == nil || len(c.Picker) != 0 {
		t.Errorf("access.manage = %+v", c)
	}
	if c := caps[string(capStatus)]; !c.EveryoneOK || !slices.Equal(c.Picker, []string{"Manage Messages", "Administrator"}) {
		t.Errorf("test.status = %+v", c)
	}
	want := accessapi.Members{Groups: []string{"staff"}, Roles: []snowflake.ID{}}
	if scope.ID != string(scopeExem) || scope.Search != "other words" || scope.Editable || scope.Editor != string(capEdit) || !reflect.DeepEqual(scope.Members, want) || !reflect.DeepEqual(scope.Default, want) {
		t.Errorf("scope for staff = %+v", scope)
	}

	rec, _ = e.call(t, editor(), http.MethodGet, accessapi.PathAccess, "", "")
	for _, d := range decode[accessapi.Access](t, rec).Declarers {
		for _, s := range d.Scopes {
			if !s.Editable {
				t.Errorf("scope for its editor = %+v", s)
			}
		}
	}
	rec, _ = e.call(t, admin(), http.MethodGet, accessapi.PathAccess, "", "")
	if !decode[accessapi.Access](t, rec).Manage {
		t.Error("admin can't manage")
	}
}

// scopeOf is the one scope of the page in rec.
func scopeOf(t *testing.T, rec *httptest.ResponseRecorder) accessapi.Scope {
	t.Helper()
	for _, d := range decode[accessapi.Access](t, rec).Declarers {
		if len(d.Scopes) > 0 {
			return d.Scopes[0]
		}
	}
	t.Fatal("no scope")
	return accessapi.Scope{}
}

// TestPatchAuthorised: every difference outside scopes needs access.manage; a scope record,
// added or removed, its editor; a refusal stores nothing and names the capability.
func TestPatchAuthorised(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, tt := range []struct {
		name string
		v    webapi.Viewer
		p    accessapi.Patch
		want core.CapID
	}{
		{"staff roles", editor(), accessapi.Patch{StaffRoles: ids(staffRole, plainRole)}, access.CapManage},
		{"moderator roles", editor(), accessapi.Patch{ModeratorRoles: ids()}, access.CapManage},
		{"group", editor(), accessapi.Patch{Groups: []accessapi.GroupRecord{{ID: "helpers", Name: "Helpers", Roles: []snowflake.ID{helpRole}}}}, access.CapManage},
		{"grant", editor(), accessapi.Patch{Grants: []accessapi.GrantRecord{{Capability: string(capView), Groups: []string{"moderators"}}}}, access.CapManage},
		{"reset key", editor(), accessapi.Patch{ResetKeys: []string{"scopes"}}, access.CapManage},
		{"scope by staff", staff(), accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"moderators"}}}}, capEdit},
		{"scope roles by staff", staff(), accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"staff"}, Roles: []snowflake.ID{plainRole}}}}, capEdit},
		{"scope with a grant", editor(), accessapi.Patch{
			Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"moderators"}}},
			Grants: []accessapi.GrantRecord{{Capability: string(capView), Groups: []string{"moderators"}}},
		}, access.CapManage},
	} {
		rec, summary := e.patch(t, tt.v, tt.p)
		b := wantStatus(t, rec, http.StatusForbidden, webapi.CodeMissingCapability)
		if !strings.Contains(rec.Body.String(), string(tt.want)) {
			t.Errorf("%s: %s, want it to name %s", tt.name, rec.Body, tt.want)
		}
		if !strings.HasPrefix(summary, "access change: ") {
			t.Errorf("%s: summary %q", tt.name, summary)
		}
		_ = b
	}
	if v := e.group.Snapshot().Version; v != 1 {
		t.Fatalf("revision %d after refusals, want 1", v)
	}
	if p := e.posts.taken(); len(p) != 0 {
		t.Errorf("posts after refusals: %+v", p)
	}

	// The editor adds and removes the scope record; staff can't remove it either.
	rec, summary := e.patch(t, editor(), accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"moderators"}}}})
	wantStatus(t, rec, http.StatusOK, "")
	if !strings.HasPrefix(summary, "access saved: revision 2: ") {
		t.Errorf("summary %q", summary)
	}
	rec, _ = e.patch(t, staff(), accessapi.Patch{ResetScopes: []string{string(scopeExem)}})
	wantStatus(t, rec, http.StatusForbidden, webapi.CodeMissingCapability)
	rec, _ = e.patch(t, editor(), accessapi.Patch{ResetScopes: []string{string(scopeExem)}})
	wantStatus(t, rec, http.StatusOK, "")
	if v := e.group.Snapshot().Version; v != 3 {
		t.Errorf("revision %d, want 3", v)
	}

	// So a role alone, which is in force at once and leaves the groups as sent.
	rec, _ = e.patch(t, editor(), accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"staff"}, Roles: []snowflake.ID{plainRole}}}})
	wantStatus(t, rec, http.StatusOK, "")
	if sc := scopeOf(t, rec); !sc.Changed || !reflect.DeepEqual(sc.Members, accessapi.Members{Groups: []string{"staff"}, Roles: []snowflake.ID{plainRole}}) {
		t.Errorf("scope after a role was added: %+v", sc)
	}
	if !e.svc.In(core.Member{UserID: memberID, RoleIDs: []snowflake.ID{plainRole}}, scopeExem) {
		t.Error("the saved role isn't in the scope")
	}
	rec, _ = e.patch(t, editor(), accessapi.Patch{ResetScopes: []string{string(scopeExem)}})
	wantStatus(t, rec, http.StatusOK, "")

	// The admin changes the rest; the revision is the dashboard's, by the admin.
	rec, _ = e.patch(t, admin(), accessapi.Patch{
		StaffRoles: ids(staffRole, plainRole),
		Groups:     []accessapi.GroupRecord{{ID: "helpers", Name: "Helpers", Roles: []snowflake.ID{helpRole}}},
		Grants:     []accessapi.GrantRecord{{Capability: string(capView), Groups: []string{"helpers"}}},
	})
	wantStatus(t, rec, http.StatusOK, "")
	got := decode[accessapi.Access](t, rec)
	if got.Revision != 6 || got.UpdatedBy != adminID.String() || got.Via != settings.ViaDashboard {
		t.Errorf("after save: revision %d by %s via %s", got.Revision, got.UpdatedBy, got.Via)
	}
	if ok, _ := e.svc.Check(core.Member{UserID: memberID, RoleIDs: []snowflake.ID{helpRole}}, capView); !ok {
		t.Error("the saved grant doesn't apply without a restart")
	}
	h, err := e.group.History(t.Context(), 0, 1)
	if err != nil || len(h) != 1 || h[0].ActorID != adminID || h[0].Via != settings.ViaDashboard {
		t.Errorf("history = %+v, %v", h, err)
	}
}

// TestPatchNoOp: a pure reorder, or the document sent back as it is, saves nothing, posts
// nothing and answers the page.
func TestPatchNoOp(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.store(t, map[string]any{
		"staff_roles": []string{staffRole.String(), plainRole.String()},
		"groups":      []map[string]any{{"id": "a", "name": "A", "roles": []string{}}, {"id": "b", "name": "B", "roles": []string{}}},
		"grants":      []map[string]any{{"capability": string(capView), "groups": []string{"a", "b"}, "roles": []string{}, "hand": false}},
	})
	rec, summary := e.patch(t, staff(), accessapi.Patch{
		StaffRoles: ids(plainRole, staffRole),
		Grants:     []accessapi.GrantRecord{{Capability: string(capView), Groups: []string{"b", "a"}}},
		Groups:     []accessapi.GroupRecord{{ID: "b", Name: "B"}},
	})
	wantStatus(t, rec, http.StatusOK, "")
	if summary != "access: no change" {
		t.Errorf("summary %q", summary)
	}
	if v := e.group.Snapshot().Version; v != 2 {
		t.Errorf("revision %d, want 2", v)
	}
	if p := e.posts.taken(); len(p) != 0 {
		t.Errorf("posts: %+v", p)
	}
}

// TestPatchConflict: a stale base revision is 409 with the page as it is now.
func TestPatchConflict(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.store(t, map[string]any{"moderator_roles": []string{}})
	rec, _ := e.patch(t, admin(), accessapi.Patch{BaseRevision: 1, StaffRoles: ids(plainRole)})
	b := wantStatus(t, rec, http.StatusConflict, webapi.CodeConflict)
	if b.Error.Data == nil || b.Error.Data.Revision != 2 {
		t.Errorf("conflict data = %+v", b.Error.Data)
	}
	rec, _ = e.call(t, admin(), http.MethodPatch, accessapi.PathAccess, "", `{"staffRoles":["24"]}`) // no base
	wantStatus(t, rec, http.StatusConflict, webapi.CodeConflict)
	if v := e.group.Snapshot().Version; v != 2 {
		t.Errorf("revision %d, want 2", v)
	}
}

// TestPatchRefused: a result the running code wouldn't apply in full is refused by record.
func TestPatchRefused(t *testing.T) {
	t.Parallel()
	helpers := accessapi.GroupRecord{ID: "helpers", Name: "Helpers", Roles: []snowflake.ID{helpRole}}
	for _, tt := range []struct {
		name  string
		setup map[string]any
		p     accessapi.Patch
		code  string
		field string
		text  string
	}{
		{
			name: "@everyone directly", p: accessapi.Patch{Grants: []accessapi.GrantRecord{{Capability: string(capView), Roles: []snowflake.ID{guild}}}},
			code: accessapi.CodeRefused, field: "grants.test.view", text: "View: would include @everyone",
		},
		{name: "@everyone through a group", p: accessapi.Patch{
			Groups: []accessapi.GroupRecord{{ID: "all", Name: "All", Roles: []snowflake.ID{guild}}},
			Grants: []accessapi.GrantRecord{{Capability: string(capView), Groups: []string{"all"}}},
		}, code: accessapi.CodeRefused, field: "grants.test.view", text: "All"},
		{
			name: "@everyone joins a granted group", setup: map[string]any{
				"groups": []map[string]any{{"id": "helpers", "name": "Helpers", "roles": []string{helpRole.String()}}},
				"grants": []map[string]any{{"capability": string(capRead), "groups": []string{"helpers"}, "roles": []string{}, "hand": false}},
			}, p: accessapi.Patch{Groups: []accessapi.GroupRecord{{ID: "helpers", Name: "Helpers", Roles: []snowflake.ID{helpRole, guild}}}},
			code: accessapi.CodeRefused, field: "grants.test.read",
		},
		{name: "scope with @everyone", p: accessapi.Patch{
			Groups: []accessapi.GroupRecord{{ID: "all", Name: "All", Roles: []snowflake.ID{guild}}},
			Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"all"}}},
		}, code: accessapi.CodeRefused, field: "scopes.test.exempt"},
		{
			name: "scope with @everyone directly", p: accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Roles: []snowflake.ID{plainRole, guild}}}},
			code: accessapi.CodeRefused, field: "scopes.test.exempt", text: "Exempt: would include @everyone",
		},
		{
			name: "unknown role in a scope", p: accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Roles: []snowflake.ID{999}}}},
			code: webapi.CodeValidation, field: "scopes.test.exempt",
		},
		{
			name: "locked", p: accessapi.Patch{Grants: []accessapi.GrantRecord{{Capability: string(access.CapManage), Roles: []snowflake.ID{plainRole}}}},
			code: accessapi.CodeRefused, field: "grants.access.manage",
		},
		{
			name: "hand without a permission", p: accessapi.Patch{Grants: []accessapi.GrantRecord{{Capability: string(capView), Hand: true}}},
			code: accessapi.CodeRefused, field: "grants.test.view",
		},
		{
			name: "unknown capability", p: accessapi.Patch{Grants: []accessapi.GrantRecord{{Capability: "test.nothing", Roles: []snowflake.ID{plainRole}}}},
			code: accessapi.CodeRefused, field: "grants.test.nothing",
		},
		{
			name: "unknown scope", p: accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: "test.nowhere"}}},
			code: accessapi.CodeRefused, field: "scopes.test.nowhere",
		},
		{
			name: "unknown role", p: accessapi.Patch{Groups: []accessapi.GroupRecord{{ID: "helpers", Name: "Helpers", Roles: []snowflake.ID{999}}}},
			code: webapi.CodeValidation, field: "groups.helpers",
		},
		{
			name: "unknown group", p: accessapi.Patch{Grants: []accessapi.GrantRecord{{Capability: string(capView), Groups: []string{"nobody"}}}},
			code: webapi.CodeValidation, field: "grants.test.view",
		},
		{
			name: "bad group ID", p: accessapi.Patch{Groups: []accessapi.GroupRecord{{ID: "Bad ID", Name: "x"}}},
			code: webapi.CodeValidation, field: "groups.Bad ID",
		},
		{name: "everyone OK is fine", p: accessapi.Patch{Grants: []accessapi.GrantRecord{{Capability: string(capStatus), Roles: []snowflake.ID{guild}}}}},
		{name: "hand where there's a permission", p: accessapi.Patch{
			Groups: []accessapi.GroupRecord{helpers},
			Grants: []accessapi.GrantRecord{{Capability: string(capBan), Groups: []string{"helpers"}, Hand: true}},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			if tt.setup != nil {
				e.store(t, tt.setup)
			}
			before := e.group.Snapshot().Version
			rec, _ := e.patch(t, admin(), tt.p)
			if tt.code == "" {
				wantStatus(t, rec, http.StatusOK, "")
				return
			}
			b := wantStatus(t, rec, http.StatusUnprocessableEntity, tt.code)
			if !slices.ContainsFunc(b.Error.Fields, func(f webapi.FieldError) bool {
				return f.Field == tt.field && strings.Contains(f.Message, tt.text)
			}) {
				t.Errorf("fields = %+v, want %s with %q", b.Error.Fields, tt.field, tt.text)
			}
			if v := e.group.Snapshot().Version; v != before {
				t.Errorf("revision %d after a refusal, want %d", v, before)
			}
		})
	}
}

// TestPatchSkippedRecords: a stale or ignored record is carried over by a save that doesn't
// touch it, and only access.manage removes it.
func TestPatchSkippedRecords(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.store(t, map[string]any{
		"groups": []map[string]any{{"id": "all", "name": "All", "roles": []string{guild.String()}}},
		"grants": []map[string]any{{"capability": "gone.cap", "groups": []string{}, "roles": []string{plainRole.String()}, "hand": false}},
		"scopes": []map[string]any{{"scope": string(scopeExem), "groups": []string{"all"}}},
	})
	rec, _ := e.call(t, staff(), http.MethodGet, accessapi.PathAccess, "", "")
	if got := decode[accessapi.Access](t, rec).Skipped; len(got) != 2 {
		t.Fatalf("skipped = %+v", got)
	}
	// An unrelated change carries both.
	rec, _ = e.patch(t, admin(), accessapi.Patch{StaffRoles: ids(staffRole, plainRole)})
	wantStatus(t, rec, http.StatusOK, "")
	// The scope's editor can't remove the ignored scope record, nor anyone without
	// access.manage the stale grant.
	rec, _ = e.patch(t, editor(), accessapi.Patch{ResetScopes: []string{string(scopeExem)}})
	wantStatus(t, rec, http.StatusForbidden, webapi.CodeMissingCapability)
	rec, _ = e.patch(t, editor(), accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"moderators"}}}})
	wantStatus(t, rec, http.StatusForbidden, webapi.CodeMissingCapability)
	rec, _ = e.patch(t, admin(), accessapi.Patch{ResetScopes: []string{string(scopeExem)}, ResetGrants: []string{"gone.cap"}})
	wantStatus(t, rec, http.StatusOK, "")
	if got := decode[accessapi.Access](t, rec).Skipped; len(got) != 0 {
		t.Errorf("skipped after Remove = %+v", got)
	}
}

// TestPatchShape: a request no change means is 400.
func TestPatchShape(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, tt := range []struct {
		name string
		body string
	}{
		{"not JSON", `{`},
		{"unknown field", `{"baseRevision":1,"nope":1}`},
		{"unknown reset key", `{"baseRevision":1,"resetKeys":["nope"]}`},
		{"reset twice", `{"baseRevision":1,"resetKeys":["grants","grants"]}`},
		{"set and reset", `{"baseRevision":1,"staffRoles":[],"resetKeys":["staff_roles"]}`},
		{"group twice", `{"baseRevision":1,"groups":[{"id":"a","name":"A","roles":[]},{"id":"a","name":"B","roles":[]}]}`},
		{"set and removed", `{"baseRevision":1,"groups":[{"id":"a","name":"A","roles":[]}],"removeGroups":["a"]}`},
		{"remove what isn't there", `{"baseRevision":1,"resetGrants":["test.view"]}`},
	} {
		rec, _ := e.call(t, admin(), http.MethodPatch, accessapi.PathAccess, "", tt.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", tt.name, rec.Code, rec.Body)
		}
	}
}

// TestPatchRolesUncached: adding a role while the server's roles aren't cached is 503; removing
// one isn't.
func TestPatchRolesUncached(t *testing.T) {
	t.Parallel()
	e := newEnvOn(t, discordtest.Caches())
	rec, _ := e.patch(t, admin(), accessapi.Patch{StaffRoles: ids(staffRole, plainRole)})
	wantStatus(t, rec, http.StatusServiceUnavailable, webapi.CodeDiscordUnavailable)
	rec, _ = e.patch(t, admin(), accessapi.Patch{StaffRoles: ids()})
	wantStatus(t, rec, http.StatusOK, "")
}

// TestModLogPost: every saved change posts one line per change to the mod log, roles as
// mentions that ping nobody; a refusal or a no-op posts nothing.
func TestModLogPost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, tt := range []struct {
		name string
		p    accessapi.Patch
		want []string
	}{
		{"staff", accessapi.Patch{StaffRoles: ids(staffRole, plainRole)}, []string{"Staff", "<@&24>"}},
		{"moderators", accessapi.Patch{ModeratorRoles: ids()}, []string{"Moderators", "<@&22>"}},
		{"group added", accessapi.Patch{Groups: []accessapi.GroupRecord{{ID: "helpers", Name: "Help*ers*", Roles: []snowflake.ID{helpRole}}}}, []string{"Help", "<@&23>"}},
		{"grant", accessapi.Patch{Grants: []accessapi.GrantRecord{{Capability: string(capBan), Groups: []string{"helpers"}, Hand: false}}}, []string{"Ban", "Help"}},
		{"scope", accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"helpers"}}}}, []string{"Exempt"}},
		{"scope role", accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"helpers"}, Roles: []snowflake.ID{plainRole}}}}, []string{"Exempt", "<@&24>"}},
		{"group removed", accessapi.Patch{ResetGrants: []string{string(capBan)}, ResetScopes: []string{string(scopeExem)}, RemoveGroups: []string{"helpers"}}, []string{"Ban", "Exempt"}},
		{"reset", accessapi.Patch{ResetKeys: []string{"staff_roles"}}, []string{"Staff", "<@&21>"}},
		{"renamed", accessapi.Patch{Groups: []accessapi.GroupRecord{{ID: "other", Name: "x"}}}, []string{"x"}},
		{"renamed to markdown", accessapi.Patch{Groups: []accessapi.GroupRecord{{ID: "other", Name: "[a](https://e.example)"}}}, []string{`\[a\]`}},
	} {
		rec, _ := e.patch(t, admin(), tt.p)
		wantStatus(t, rec, http.StatusOK, "")
		got := e.posts.taken()
		if len(got) != 1 {
			t.Fatalf("%s: %d posts", tt.name, len(got))
		}
		if got[0].AllowedMentions != nil {
			t.Errorf("%s: mentions allowed: %+v", tt.name, got[0].AllowedMentions)
		}
		if strings.Contains(got[0].Content, "[a](") {
			t.Errorf("%s: a group name's markdown in the post: %q", tt.name, got[0].Content)
		}
		for _, w := range append(tt.want, "<@"+adminID.String()+">") {
			if !strings.Contains(got[0].Content, w) {
				t.Errorf("%s: post %q, want %q", tt.name, got[0].Content, w)
			}
		}
	}
}

// TestCheck: what a member holds and why; 404 for a non-member or a bad ID, 503 when Discord
// fails.
func TestCheck(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rec, _ := e.patch(t, admin(), accessapi.Patch{
		Groups: []accessapi.GroupRecord{{ID: "helpers", Name: "Helpers", Roles: []snowflake.ID{helpRole}}},
		Grants: []accessapi.GrantRecord{{Capability: string(capView), Groups: []string{"helpers"}}},
	})
	wantStatus(t, rec, http.StatusOK, "")
	rec, _ = e.call(t, staff(), http.MethodGet, accessapi.PathCheck, memberID.String(), "")
	wantStatus(t, rec, http.StatusOK, "")
	got := decode[accessapi.Check](t, rec)
	if got.Person.Name != "user "+memberID.String() || !slices.Equal(got.Groups, []string{"helpers"}) {
		t.Errorf("check = %+v", got)
	}
	caps := map[string]accessapi.CapCheck{}
	for _, c := range got.Caps {
		caps[c.ID] = c
	}
	if c := caps[string(capView)]; !c.OK || !slices.Equal(c.Groups, []string{"helpers"}) {
		t.Errorf("test.view = %+v", c)
	}
	if c := caps[string(capBan)]; !c.OK || !c.Hand {
		t.Errorf("test.ban = %+v", c)
	}
	if c := caps[string(capStatus)]; c.OK {
		t.Errorf("test.status = %+v", c)
	}
	for user, want := range map[string]int{
		leftID.String(): http.StatusNotFound, "0": http.StatusNotFound, "abc": http.StatusNotFound,
		"9223372036854775808": http.StatusNotFound, // above what the database holds
		brokenID.String():     http.StatusServiceUnavailable,
	} {
		rec, _ := e.call(t, staff(), http.MethodGet, accessapi.PathCheck, user, "")
		if rec.Code != want {
			t.Errorf("check %s: %d, want %d", user, rec.Code, want)
		}
	}
}

// TestHistory: the access group's revisions newest first, each change described, paged.
func TestHistory(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rec, _ := e.patch(t, admin(), accessapi.Patch{StaffRoles: ids(staffRole, plainRole)})
	wantStatus(t, rec, http.StatusOK, "")
	rec, _ = e.patch(t, editor(), accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"moderators"}}}})
	wantStatus(t, rec, http.StatusOK, "")

	rec, _ = e.call(t, staff(), http.MethodGet, accessapi.PathHistory, "", "?limit=2")
	wantStatus(t, rec, http.StatusOK, "")
	got := decode[accessapi.History](t, rec)
	if len(got.Items) != 2 || got.Items[0].Revision != 3 || got.Items[0].By != editorID.String() || got.Next == "" {
		t.Fatalf("history = %+v", got)
	}
	if len(got.Items[0].Changes) != 1 || !strings.Contains(got.Items[0].Changes[0], "Exempt") {
		t.Errorf("revision 3 changes = %q", got.Items[0].Changes)
	}
	if len(got.Items[1].Changes) != 1 || !strings.Contains(got.Items[1].Changes[0], "@Plain") {
		t.Errorf("revision 2 changes = %q", got.Items[1].Changes)
	}
	if _, ok := got.People[editorID]; !ok {
		t.Errorf("people = %+v", got.People)
	}
	rec, _ = e.call(t, staff(), http.MethodGet, accessapi.PathHistory, "", "?limit=2&before="+got.Next)
	wantStatus(t, rec, http.StatusOK, "")
	last := decode[accessapi.History](t, rec)
	if len(last.Items) != 1 || last.Items[0].Revision != 1 || len(last.Items[0].Changes) != 0 || last.Next != "" {
		t.Errorf("last page = %+v", last)
	}
}

// TestInvalidDocument: a stored document that fails the document rules is shown with its
// problems and the restart banner; only access.manage resets its keys, and nothing else is
// taken.
func TestInvalidDocument(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, roleCache(t), func(pool *pgxpool.Pool) {
		if _, err := pool.Exec(t.Context(), `INSERT INTO guild_settings (guild_id, grp, value, version) VALUES ($1, 'access', $2::jsonb, 1)`,
			int64(guild), `{"staff_roles": ["`+guild.String()+`"]}`); err != nil {
			t.Fatal(err)
		}
	})
	rec, _ := e.call(t, staff(), http.MethodGet, accessapi.PathAccess, "", "")
	got := decode[accessapi.Access](t, rec)
	if !got.Restart || len(got.Problems) == 0 {
		t.Fatalf("invalid document: restart %v problems %+v", got.Restart, got.Problems)
	}
	rec, _ = e.patch(t, admin(), accessapi.Patch{StaffRoles: ids(staffRole)})
	wantStatus(t, rec, http.StatusBadRequest, webapi.CodeBadRequest)
	rec, _ = e.patch(t, editor(), accessapi.Patch{ResetKeys: []string{"staff_roles"}})
	wantStatus(t, rec, http.StatusForbidden, webapi.CodeMissingCapability)
	rec, _ = e.patch(t, admin(), accessapi.Patch{ResetKeys: []string{"staff_roles"}})
	wantStatus(t, rec, http.StatusOK, "")
	if got := decode[accessapi.Access](t, rec); len(got.Problems) != 0 || got.Revision != 2 || !got.Restart {
		t.Errorf("after reset: problems %+v revision %d restart %v", got.Problems, got.Revision, got.Restart)
	}
}

// TestPatchRevoked: a viewer whose session was checked before a save that revoked what they hold
// is refused at the new revision: the API judges the member against the document it writes to,
// not the session's capabilities.
func TestPatchRevoked(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	stale := editor() // checked while Mods were Moderators
	rec, _ := e.patch(t, admin(), accessapi.Patch{ModeratorRoles: ids()})
	wantStatus(t, rec, http.StatusOK, "")
	rec, _ = e.patch(t, stale, accessapi.Patch{Scopes: []accessapi.ScopeRecord{{Scope: string(scopeExem), Groups: []string{"moderators"}}}})
	wantStatus(t, rec, http.StatusForbidden, webapi.CodeMissingCapability)
	if v := e.group.Snapshot().Version; v != 2 {
		t.Errorf("revision %d after the refusal, want 2", v)
	}
	rec, _ = e.call(t, stale, http.MethodGet, accessapi.PathAccess, "", "")
	for _, d := range decode[accessapi.Access](t, rec).Declarers {
		for _, sc := range d.Scopes {
			if sc.Editable {
				t.Errorf("scope %s editable for a revoked viewer", sc.ID)
			}
		}
	}
}
