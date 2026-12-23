package dashboard_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
	"github.com/hazptr/kei-kun/locales"
)

// The settings section mounted in the dashboard, on a test database: every rule the gate
// applies (sign-in, CSRF, rechecks, admin-only fields, audit) and every write path of the store
// (history, conflict, live install).

// section is a settings group of the tests: a count above 0, an optional channel and records.
type section struct {
	Count int
	Room  snowflake.ID
	Steps []step
}

type step struct{ Action string }

func (s section) Validate() error {
	if s.Count <= 0 {
		return core.ErrAboveZero("count")
	}
	return nil
}

func sectionSpec() settings.Spec[section] {
	return settings.Spec[section]{
		Name: "things", Module: "things",
		Default: func() section { return section{Count: 3} },
		Fields: []settings.Field[section]{
			settings.Int("count", func(s *section) *int { return &s.Count }, settings.Opts{Section: "limits"}),
			settings.Channel("room", func(s *section) *snowflake.ID { return &s.Room }, settings.Opts{Section: "limits"}),
			settings.Records("steps", func(s *section) *[]step { return &s.Steps }, []settings.Field[step]{
				settings.Enum("action", func(s *step) *string { return &s.Action },
					[]settings.Choice{{Value: "warn"}}, settings.Opts{}),
			}, settings.Opts{Section: "limits", MaxItems: 2}),
		},
	}
}

// settingsHarness is a dashboard with the settings section over registered groups.
type settingsHarness struct {
	*harness
	live *settings.Live[section]
}

// newSettingsHarness mounts the section with the catalogs in catalogs.
func newSettingsHarness(t *testing.T, catalogs fs.FS) *settingsHarness {
	t.Helper()
	pool := testdb.Pool(t)
	reg := settings.NewRegistry(pool, testGuild, settingstest.English(t, nil), slog.New(slog.DiscardHandler))
	live, _, err := settings.Register(t.Context(), reg, sectionSpec(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = settings.Register(t.Context(), reg, settings.SharedSpec(i18ntest.ShippedLocales[settings.LiteralChoice](t)), nil); err != nil {
		t.Fatal(err)
	}
	catalog, err := i18n.Load(catalogs)
	if err != nil {
		t.Fatal(err)
	}
	groups := reg.Groups()
	eds := make([]settingsapi.Editor, len(groups))
	for i, g := range groups {
		eds[i] = g
	}
	api, err := settingsapi.New(settingsapi.Deps{
		Groups: eds, Cache: discordtest.Caches(), GuildID: testGuild,
		Scopes:    noScopes{},
		Revisions: reg, People: newPeople(slog.New(slog.DiscardHandler), memberCache{}, fakeUsers{}),
		Locales:     i18n.NewLocales(catalog, core.Fixed(settings.DefaultShared())),
		Description: func(context.Context) (string, error) { return "", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, logs: &logs{}, pool: pool, clock: newClock(), access: &fakeAccess{}, doc: staffDoc(), host: testHost}
	deps := testDeps(t, slog.New(logHandler{l: h.logs}), pool, h.access)
	deps.Now = h.clock.Now
	deps.Caps = testCaps(t, h.doc, accesstest.Declaring("settings", settingsapi.Capabilities(eds), nil))
	if h.d, err = dashboard.New(cfg, deps, api); err != nil {
		t.Fatal(err)
	}
	return &settingsHarness{harness: h, live: live}
}

// history is the group's versions in guild_settings_audit: "version actor via".
func (h *settingsHarness) history(group string) []string {
	h.t.Helper()
	rows, err := h.pool.Query(h.t.Context(), `SELECT version, coalesce(actor_id, 0), via FROM guild_settings_audit
		WHERE guild_id = $1 AND grp = $2 ORDER BY version`, int64(testGuild), group)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v, actor int64
		var via string
		if err := rows.Scan(&v, &actor, &via); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, strings.Join([]string{snowflake.ID(v).String(), snowflake.ID(actor).String(), via}, " "))
	}
	if err := rows.Err(); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// field is the field key of the group named group in a response.
func field(t *testing.T, g settingsapi.Group, key string) settingsapi.Field {
	t.Helper()
	for _, s := range g.Sections {
		for i := range s.Fields {
			if s.Fields[i].Key == key {
				return s.Fields[i]
			}
		}
	}
	t.Fatalf("no field %s", key)
	return settingsapi.Field{}
}

func decodeAs[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return v
}

type envelope struct {
	Error struct {
		Code    string              `json:"code"`
		Message string              `json:"message"`
		Fields  []webapi.FieldError `json:"fields"`
		Data    *settingsapi.Group  `json:"data"`
	} `json:"error"`
}

const (
	groupsPath = "/api/m/settings/groups"
	thingsPath = "/api/m/settings/groups/things"
	sharedPath = "/api/m/settings/groups/shared"
)

func TestSettingsSection(t *testing.T) {
	t.Parallel()
	h := newSettingsHarness(t, locales.FS)
	const user, adminUser snowflake.ID = 601, 602
	ck := h.signIn(user, false)
	adminCk := h.signIn(adminUser, true)
	patch := func(name, path, body string, status int, code string) []byte {
		t.Helper()
		rec := h.do(req{method: http.MethodPatch, path: path, ck: ck, body: body})
		expect(t, name, rec, status, code)
		return rec.Body.Bytes()
	}

	expect(t, "signed out", h.do(req{method: http.MethodGet, path: groupsPath}), 401, webapi.CodeUnauthenticated)
	expect(t, "signed out patch", h.do(req{method: http.MethodPatch, path: thingsPath, body: `{"baseVersion":1}`}),
		401, webapi.CodeUnauthenticated)

	rec := h.do(req{method: http.MethodGet, path: groupsPath, ck: ck})
	expect(t, "index", rec, 200, "")
	idx := decodeAs[settingsapi.Index](t, rec.Body.Bytes())
	if len(idx.Groups) != 2 || idx.Groups[0].Name != "things" || idx.Groups[0].Version != 1 || idx.Groups[1].Name != "shared" ||
		idx.Groups[0].Via != "seed" {
		t.Fatalf("index = %+v", idx)
	}
	for _, key := range []string{"log_members", "log_mod"} {
		if f := field(t, idx.Groups[1], key); !f.Protected || !f.ReadOnly {
			t.Errorf("%s for staff = %+v, want read-only", key, f)
		}
	}

	// A change: stored with the member as author, installed for the running bot, audited.
	g := decodeAs[settingsapi.Group](t, patch("save", thingsPath, `{"baseVersion":1,"values":{"count":7}}`, 200, ""))
	if g.Version != 2 || g.UpdatedBy != user.String() || g.Via != "dashboard" || string(field(t, g, "count").Value) != "7" {
		t.Errorf("saved = %+v", g)
	}
	if got := h.live.Current().Count; got != 7 {
		t.Errorf("live count = %d, want 7 (installed by the save)", got)
	}
	if want := []string{"1 0 seed", "2 601 dashboard"}; !slices.Equal(h.history("things"), want) {
		t.Errorf("history = %v, want %v", h.history("things"), want)
	}

	// The same value again: no version, no history row; the request is still audited.
	g = decodeAs[settingsapi.Group](t, patch("same value", thingsPath, `{"baseVersion":2,"values":{"count":7}}`, 200, ""))
	if g.Version != 2 || len(h.history("things")) != 2 {
		t.Errorf("same value wrote: version %d, history %v", g.Version, h.history("things"))
	}

	// A stale base: 409 with the group as it is.
	body := patch("stale", thingsPath, `{"baseVersion":1,"values":{"count":8}}`, 409, webapi.CodeConflict)
	if env := decodeAs[envelope](t, body); env.Error.Message != "Conflict." || env.Error.Data == nil ||
		env.Error.Data.Version != 2 || string(field(t, *env.Error.Data, "count").Value) != "7" {
		t.Errorf("conflict = %s", body)
	}

	// Invalid: 422 with every problem rendered; nothing written. null is no reset for an int.
	body = patch("invalid", thingsPath, `{"baseVersion":2,"values":{"count":0}}`, 422, webapi.CodeValidation)
	if env := decodeAs[envelope](t, body); len(env.Error.Fields) != 1 || env.Error.Fields[0].Code != "core.above_zero" || env.Error.Fields[0].Message != "Count must be above 0." {
		t.Errorf("invalid = %s", body)
	}
	body = patch("null int", thingsPath, `{"baseVersion":2,"values":{"count":null}}`, 422, webapi.CodeValidation)
	if env := decodeAs[envelope](t, body); len(env.Error.Fields) != 1 || env.Error.Fields[0].Code != "core.not_int" {
		t.Errorf("null int = %s", body)
	}
	// Records: null is refused ([] is none); an item's problem names its path.
	body = patch("null records", thingsPath, `{"baseVersion":2,"values":{"steps":null}}`, 422, webapi.CodeValidation)
	if env := decodeAs[envelope](t, body); len(env.Error.Fields) != 1 || env.Error.Fields[0].Field != "steps" ||
		env.Error.Fields[0].Code != "core.not_records" {
		t.Errorf("null records = %s", body)
	}
	body = patch("bad item", thingsPath, `{"baseVersion":2,"values":{"steps":[{"action":"warn"},{"action":"ban"}]}}`,
		422, webapi.CodeValidation)
	if env := decodeAs[envelope](t, body); len(env.Error.Fields) != 1 || env.Error.Fields[0].Field != "steps.2.action" ||
		!strings.HasPrefix(env.Error.Fields[0].Message, "Steps 2: Action ") {
		t.Errorf("bad item = %s", body)
	}
	if h.live.Current().Count != 7 || len(h.history("things")) != 2 {
		t.Error("a refused patch changed something")
	}

	// null clears an ID; reset brings a default back and stops storing the key.
	g = decodeAs[settingsapi.Group](t, patch("set room", thingsPath, `{"baseVersion":2,"values":{"room":"5"}}`, 200, ""))
	g = decodeAs[settingsapi.Group](t, patch("clear room", thingsPath,
		`{"baseVersion":`+snowflake.ID(g.Version).String()+`,"values":{"room":null}}`, 200, ""))
	if f := field(t, g, "room"); string(f.Value) != "null" || !f.Stored || !f.IsDefault {
		t.Errorf("cleared room = %+v", f)
	}
	g = decodeAs[settingsapi.Group](t, patch("reset", thingsPath,
		`{"baseVersion":`+snowflake.ID(g.Version).String()+`,"reset":["count","room"]}`, 200, ""))
	if f := field(t, g, "count"); string(f.Value) != "3" || f.Stored || !f.IsDefault {
		t.Errorf("reset count = %+v", f)
	}
	if got := h.live.Current().Count; got != 3 {
		t.Errorf("live count after reset = %d, want 3", got)
	}

	// CSRF: refused before anything else, nothing written, no audit row.
	audited := len(h.audit())
	expect(t, "no csrf token", h.do(req{
		method: http.MethodPatch, path: thingsPath, ck: ck,
		body: `{"baseVersion":5,"values":{"count":9}}`, header: map[string]string{dashboard.CSRFHeader: ""},
	}), 403, webapi.CodeCSRF)
	if h.live.Current().Count != 3 || len(h.audit()) != audited {
		t.Error("a forged patch changed or audited something")
	}

	// A CLI write since the dashboard read the group: the next attempt conflicts and puts the
	// CLI's version in use, and its audit row says so.
	cli, err := settings.Describe(settings.NewRegistry(h.pool, testGuild, settingstest.English(t, nil), slog.New(slog.DiscardHandler)), sectionSpec())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cli.Write(t.Context(), settings.Actor{Via: settings.ViaCLI},
		settings.Patch{BaseVersion: 5, Values: map[string]json.RawMessage{"count": json.RawMessage("4")}}); err != nil {
		t.Fatal(err)
	}
	body = patch("after cli", thingsPath, `{"baseVersion":5,"values":{"count":9}}`, 409, webapi.CodeConflict)
	if env := decodeAs[envelope](t, body); env.Error.Data == nil || env.Error.Data.Version != 6 || env.Error.Data.Via != "cli" {
		t.Errorf("after cli = %s", body)
	}
	if got := h.live.Current().Count; got != 4 {
		t.Errorf("live count after the attempt = %d, want the CLI's 4", got)
	}

	// Shared fields: protected. Staff are refused (audited with what they tried); an Admin saves.
	patch("staff moves members", sharedPath, `{"baseVersion":1,"values":{"log_members":"9"}}`, 403, webapi.CodeMissingCapability)
	patch("staff moves a log", sharedPath, `{"baseVersion":1,"values":{"log_mod":"9"}}`, 403, webapi.CodeMissingCapability)
	rec = h.do(req{method: http.MethodPatch, path: sharedPath, ck: adminCk, body: `{"baseVersion":1,"values":{"log_members":"9"}}`})
	expect(t, "admin moves members", rec, 200, "")
	if want := []string{"1 0 seed", "2 602 dashboard"}; !slices.Equal(h.history("shared"), want) {
		t.Errorf("shared history = %v, want %v", h.history("shared"), want)
	}

	// No longer an Admin: once the change's recheck (older than 30 s) says so, refused.
	h.access.set(func(f *fakeAccess) { f.admin = map[snowflake.ID]bool{} })
	h.clock.advance(31 * time.Second)
	rec = h.do(req{method: http.MethodPatch, path: sharedPath, ck: adminCk, body: `{"baseVersion":2,"values":{"log_members":"10"}}`})
	expect(t, "demoted admin", rec, 403, webapi.CodeMissingCapability)
	if len(h.history("shared")) != 2 {
		t.Error("a demoted Admin's patch was saved")
	}

	// No longer staff: the change's recheck (older than 30 s) revokes the session.
	h.access.set(func(f *fakeAccess) { f.refuse = map[snowflake.ID]bool{user: true} })
	h.clock.advance(31 * time.Second)
	patch("revoked", thingsPath, `{"baseVersion":5,"values":{"count":9}}`, 401, webapi.CodeRevoked)
	if h.live.Current().Count != 4 {
		t.Error("a revoked member's patch was saved")
	}

	want := []string{
		"601 PATCH /api/m/settings/groups/{group} settings 200 settings things: revision 2: count",
		"601 PATCH /api/m/settings/groups/{group} settings 200 settings things: no change",
		"601 PATCH /api/m/settings/groups/{group} settings 409 settings things: count",
		"601 PATCH /api/m/settings/groups/{group} settings 422 settings things: count",
		"601 PATCH /api/m/settings/groups/{group} settings 422 settings things: count",
		"601 PATCH /api/m/settings/groups/{group} settings 422 settings things: steps",
		"601 PATCH /api/m/settings/groups/{group} settings 422 settings things: steps",
		"601 PATCH /api/m/settings/groups/{group} settings 200 settings things: revision 3: room",
		"601 PATCH /api/m/settings/groups/{group} settings 200 settings things: revision 4: room",
		"601 PATCH /api/m/settings/groups/{group} settings 200 settings things: revision 5: count, room",
		"601 PATCH /api/m/settings/groups/{group} settings 409 settings things: count; installed revision 6 (cli)",
		"601 PATCH /api/m/settings/groups/{group} settings 403 settings shared: log_members",
		"601 PATCH /api/m/settings/groups/{group} settings 403 settings shared: log_mod",
		"602 PATCH /api/m/settings/groups/{group} settings 200 settings shared: revision 2: log_members",
		"602 PATCH /api/m/settings/groups/{group} settings 403 settings shared: log_members",
		"601 PATCH /api/m/settings/groups/{group} settings 401 Access revoked",
	}
	var got []string
	for _, row := range h.audit() {
		if strings.Contains(row, "/settings/") {
			got = append(got, row)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("audit rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// germanCatalogs is the shipped catalogs plus a German locale with the one message the tests
// meet and its sentence end.
func germanCatalogs(t *testing.T) fs.FS {
	t.Helper()
	cat := fstest.MapFS{}
	err := fs.WalkDir(locales.FS, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(locales.FS, name)
		cat[name] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	cat["locales.json"] = &fstest.MapFile{Data: []byte(`[{"tag": "en", "name": "English"}, {"tag": "de", "name": "Deutsch"}]`)}
	cat["de/core.json"] = &fstest.MapFile{Data: []byte(`{"above_zero": "{field} muss größer als 0 sein"}`)}
	cat["de/common.json"] = &fstest.MapFile{Data: []byte(`{"sentence": "{text}!"}`)}
	return cat
}

// TestSettingsSectionLocaleNotShipped: an Admin can't set shared.locale to a tag the manifest
// doesn't list (a stored one reads as English, but a write names a shipped locale).
func TestSettingsSectionLocaleNotShipped(t *testing.T) {
	t.Parallel()
	h := newSettingsHarness(t, locales.FS)
	rec := h.do(req{method: http.MethodPatch, path: sharedPath, ck: h.signIn(602, true), body: `{"baseVersion":1,"values":{"locale":"de"}}`})
	expect(t, "locale de", rec, 422, webapi.CodeValidation)
	env := decodeAs[envelope](t, rec.Body.Bytes())
	if len(env.Error.Fields) != 1 || env.Error.Fields[0].Field != "locale" || env.Error.Fields[0].Code != "core.not_choice" {
		t.Errorf("locale de: %s", rec.Body)
	}
	if want := []string{"1 0 seed"}; !slices.Equal(h.history("shared"), want) {
		t.Errorf("shared history = %v, want %v", h.history("shared"), want)
	}
}

// TestSettingsSectionLocale: field errors follow the request's Accept-Language (message and
// sentence end), English when no shipped locale matches; the code stays the message ID.
func TestSettingsSectionLocale(t *testing.T) {
	t.Parallel()
	h := newSettingsHarness(t, germanCatalogs(t))
	ck := h.signIn(701, false)
	for _, tt := range []struct{ lang, want string }{
		{"", "Count must be above 0."},
		{"en-GB", "Count must be above 0."},
		{"xx-YY", "Count must be above 0."},
		{"de-AT, en;q=0.5", "Count muss größer als 0 sein!"},
		{"fr, de;q=0.8", "Count muss größer als 0 sein!"},
	} {
		rec := h.do(req{
			method: http.MethodPatch, path: thingsPath, ck: ck, body: `{"baseVersion":1,"values":{"count":-1}}`,
			header: map[string]string{"Accept-Language": tt.lang},
		})
		expect(t, tt.lang, rec, 422, webapi.CodeValidation)
		env := decodeAs[envelope](t, rec.Body.Bytes())
		if len(env.Error.Fields) != 1 || env.Error.Fields[0].Message != tt.want || env.Error.Fields[0].Code != "core.above_zero" {
			t.Errorf("%q: %s, want %q", tt.lang, rec.Body, tt.want)
		}
	}
}

// noScopes knows no scope: the groups' scope lines show nothing.
type noScopes struct{}

func (noScopes) Assignment(core.ScopeID) (core.ScopeAssignment, bool) {
	return core.ScopeAssignment{}, false
}

// TestSettingsHistory: a save shows in the history with its author, and an earlier revision's
// values saved again are the next revision; a stale one is refused as any change.
func TestSettingsHistory(t *testing.T) {
	t.Parallel()
	h := newSettingsHarness(t, locales.FS)
	const user snowflake.ID = 601
	ck := h.signIn(user, false)
	const historyPath = "/api/m/settings/history"
	expect(t, "signed out", h.do(req{method: http.MethodGet, path: historyPath}), 401, webapi.CodeUnauthenticated)
	save := func(body string, status int, code string) {
		t.Helper()
		expect(t, body, h.do(req{method: http.MethodPatch, path: thingsPath, ck: ck, body: body}), status, code)
	}
	save(`{"baseVersion":1,"values":{"count":7,"steps":[{"action":"warn"}]}}`, 200, "")
	save(`{"baseVersion":2,"values":{"count":8}}`, 200, "")

	rec := h.do(req{method: http.MethodGet, path: thingsPath + "/revisions/2", ck: ck})
	expect(t, "revision", rec, 200, "")
	old := decodeAs[settingsapi.Revision](t, rec.Body.Bytes())
	if string(old.Values["count"]) != "7" || len(old.Lost) != 0 {
		t.Fatalf("revision 2 = %+v", old)
	}
	save(`{"baseVersion":2,"values":{"count":7}}`, 409, webapi.CodeConflict)
	save(`{"baseVersion":3,"values":{"count":7}}`, 200, "")

	rec = h.do(req{method: http.MethodGet, path: historyPath + "?group=things&user=601&limit=1", ck: ck})
	expect(t, "history", rec, 200, "")
	page := decodeAs[settingsapi.History](t, rec.Body.Bytes())
	if len(page.Items) != 1 || page.Next == "" || page.Items[0].Revision != 4 || page.Items[0].By != "601" ||
		len(page.Items[0].Changes) != 1 || page.Items[0].Changes[0].Before.Text[0] != "8" || page.Items[0].Changes[0].After.Text[0] != "7" {
		t.Errorf("history = %s", rec.Body)
	}
	rec = h.do(req{method: http.MethodGet, path: historyPath + "?group=things&before=" + page.Next, ck: ck})
	if page = decodeAs[settingsapi.History](t, rec.Body.Bytes()); len(page.Items) != 3 || page.Items[2].Via != "seed" {
		t.Errorf("next page = %s", rec.Body)
	}
}
