package dashboard_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// withModes gives deps the modules view and the settings section's capabilities (settings.view,
// which /api/modules is under).
func withModes(tb testing.TB, deps *dashboard.Deps) {
	tb.Helper()
	deps.Modules = fakeModes{}
	deps.Caps = testCaps(tb, staffDoc(), accesstest.Declaring("settings", settingsapi.Capabilities([]*settings.Group(nil)), nil))
}

// fakeModes is main's modules view at version 7: antispam running in Shadow and saved On with a
// note under Off, github On, levels Off with an unreadable value, mod Off without a group, and one
// unknown key.
type fakeModes struct{}

func (fakeModes) Modules() dashboard.ModuleModes {
	three := []core.Mode{core.ModeOff, core.ModeShadow, core.ModeOn}
	two := []core.Mode{core.ModeOff, core.ModeOn}
	return dashboard.ModuleModes{
		Version: 7,
		Features: []dashboard.ModuleMode{
			{
				Name: "antispam", Label: core.Literal("Anti-spam"), Modes: three, Running: core.ModeShadow, Stored: core.ModeOn, Group: "antispam",
				OffNote: core.Literal("Off leaves the honeypot notice posted."),
			},
			{Name: "github", Label: core.Literal("GitHub"), Search: core.Literal("issues, bugs"), Modes: two, Running: core.ModeOn, Stored: core.ModeOn, Group: "github", OnNote: core.Literal("Answers right away.")},
			{Name: "levels", Label: core.Literal("Levels"), Modes: two, Running: core.ModeOff, Stored: core.ModeOff, Group: "levels"},
			{Name: "mod", Label: core.Literal("Moderation"), Modes: two, Running: core.ModeOff, Stored: core.ModeOff},
		},
		Problems: []core.FieldError{core.ErrNotString("levels"), core.ErrUnknownSetting("bogus")},
	}
}

// fakeRestarter is main's restarter: available or not, and failing with err; it counts restarts.
type fakeRestarter struct {
	available bool
	err       error
	calls     atomic.Int32
}

func (r *fakeRestarter) Available() bool { return r.available }

func (r *fakeRestarter) Restart() error {
	r.calls.Add(1)
	return r.err
}

// TestModulesRoute: /api/modules has the modules group's version, each feature module with its
// modes, the running and the stored one, its health row's problems and silent switches (none for a
// module the host has no row for) and its notes ("" none); the group's problems, each on the module a
// reset helps ("" for an unknown key); and the restart's availability and the process's start.
func TestModulesRoute(t *testing.T) {
	t.Parallel()
	restart := &fakeRestarter{available: true}
	d, _ := newDashboard(t, options{over: func(deps *dashboard.Deps) {
		withModes(t, deps)
		deps.Restart = restart
	}})
	dashboard.SetGate(d, allow(webapi.Viewer{
		UserID: 1, Name: "ann", Admin: true, Caps: []core.CapID{dashboard.CapSetup, dashboard.CapUse, "settings.view"}, // sorted, as sessions hold them
	}))
	rec := do(t, d, http.MethodGet, dashboard.PathModules, nil)
	const want = `{"version":7,"features":[` +
		`{"name":"antispam","label":"Anti-spam","modes":["off","shadow","on"],"running":"shadow","stored":"on",` +
		`"problems":[],"silent":[],"offNote":"Off leaves the honeypot notice posted.","onNote":""},` +
		`{"name":"github","label":"GitHub","modes":["off","on"],"running":"on","stored":"on",` +
		`"problems":[],"silent":[{"key":"github.hints","name":"Issue hints","label":"Issue hints: Shadow"}],"offNote":"","onNote":"Answers right away."},` +
		`{"name":"levels","label":"Levels","modes":["off","on"],"running":"off","stored":"off",` +
		`"problems":[],"silent":[],"offNote":"","onNote":""},` +
		`{"name":"mod","label":"Moderation","modes":["off","on"],"running":"off","stored":"off",` +
		`"problems":[],"silent":[],"offNote":"","onNote":""}],` +
		`"problems":[{"key":"levels","text":"Levels: must be a string."},{"key":"","text":"bogus: is not a setting."}],` +
		`"restart":{"available":true,"startedAt":"2023-11-14T22:13:20Z"}}`
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("%d %s\nwant %s", rec.Code, rec.Body, want)
	}

	// Without a modules view (a bot without the settings section) the route isn't served.
	none, _ := newDashboard(t, options{})
	dashboard.SetGate(none, allow(webapi.Viewer{UserID: 1, Name: "ann", Admin: true}))
	if rec = do(t, none, http.MethodGet, dashboard.PathModules, nil); rec.Code != http.StatusNotFound {
		t.Errorf("no view: %d %s", rec.Code, rec.Body)
	}
}

// TestModulesRouteRefused: /api/modules needs settings.view.
func TestModulesRouteRefused(t *testing.T) {
	t.Parallel()
	d, _ := newDashboard(t, options{over: func(deps *dashboard.Deps) { withModes(t, deps) }})
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 1, Name: "ann", Caps: []core.CapID{dashboard.CapUse}}))
	if rec := do(t, d, http.MethodGet, dashboard.PathModules, nil); rec.Code != http.StatusForbidden ||
		code(t, rec.Body.Bytes()) != webapi.CodeMissingCapability {
		t.Errorf("without settings.view: %d %s", rec.Code, rec.Body)
	}
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 1, Name: "ann", Caps: []core.CapID{dashboard.CapUse, "settings.view"}}))
	if rec := do(t, d, http.MethodGet, dashboard.PathModules, nil); rec.Code != http.StatusOK {
		t.Errorf("with settings.view: %d %s", rec.Code, rec.Body)
	}
}

// TestRestartRoute: POST /api/restart answers 202 and begins the restart once the bot has run a
// minute; it refuses with 409 restart_refused before that, without a restart policy that starts
// the bot again (or no restarter), and once the bot is shutting down; and with 403 for a viewer
// without dashboard.features (dashboard.setup isn't enough).
func TestRestartRoute(t *testing.T) {
	t.Parallel()
	admin := webapi.Viewer{UserID: 1, Name: "ann", Admin: true}
	for _, tt := range []struct {
		name      string
		restart   *fakeRestarter
		started   time.Duration // ago
		viewer    webapi.Viewer
		wantCode  int
		wantErr   string
		wantCalls int32
	}{
		{"accepted", &fakeRestarter{available: true}, time.Hour, admin, http.StatusAccepted, "", 1},
		{"too early", &fakeRestarter{available: true}, 30 * time.Second, admin, http.StatusConflict, "restart_refused", 0},
		{"no policy", &fakeRestarter{}, time.Hour, admin, http.StatusConflict, "restart_refused", 0},
		{"no restarter", nil, time.Hour, admin, http.StatusConflict, "restart_refused", 0},
		{
			"shutting down", &fakeRestarter{available: true, err: dashboard.ErrShuttingDown}, time.Hour, admin,
			http.StatusConflict, "restart_refused", 1,
		},
		{
			"failed", &fakeRestarter{available: true, err: errors.New("boom")}, time.Hour, admin,
			http.StatusInternalServerError, "internal", 1,
		},
		{
			"no dashboard.features", &fakeRestarter{available: true}, time.Hour,
			webapi.Viewer{UserID: 2, Name: "bob", Caps: []core.CapID{dashboard.CapSetup, dashboard.CapUse, "settings.view"}},
			http.StatusForbidden, webapi.CodeMissingCapability, 0,
		},
		{
			"with dashboard.features", &fakeRestarter{available: true}, time.Hour,
			webapi.Viewer{UserID: 2, Name: "bob", Caps: []core.CapID{dashboard.CapFeatures, dashboard.CapUse}},
			http.StatusAccepted, "", 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, _ := newDashboard(t, options{over: func(deps *dashboard.Deps) {
				now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
				deps.Now, deps.Started = func() time.Time { return now }, now.Add(-tt.started)
				if tt.restart != nil {
					deps.Restart = tt.restart
				}
			}})
			dashboard.SetGate(d, allow(tt.viewer))
			rec := do(t, d, http.MethodPost, dashboard.PathRestart, strings.NewReader(`{}`))
			if rec.Code != tt.wantCode {
				t.Errorf("status %d %s, want %d", rec.Code, rec.Body, tt.wantCode)
			}
			if tt.wantErr != "" && code(t, rec.Body.Bytes()) != tt.wantErr {
				t.Errorf("code %s, want %s", rec.Body, tt.wantErr)
			}
			if tt.restart != nil && tt.restart.calls.Load() != tt.wantCalls {
				t.Errorf("%d restarts, want %d", tt.restart.calls.Load(), tt.wantCalls)
			}
		})
	}
}

// TestMeFeatures: /api/me lists the feature modules the viewer can open something of, each with the
// mode it runs in and its group: the ones with a section they may view, or with settings.view all of
// them; [] without either.
func TestMeFeatures(t *testing.T) {
	t.Parallel()
	const capHits = dashboard.CapAudit // stands for the section's own
	none := func(*webapi.Router) {}
	d, _ := newDashboard(t, options{over: func(deps *dashboard.Deps) { withModes(t, deps) }},
		provider{name: "antispam", title: "Anti-spam", cap: capHits, api: none},
		provider{name: "shadowlog", title: "Shadow log", cap: capHits, api: none},
	)
	for _, tt := range []struct {
		name string
		caps []core.CapID
		want []dashboard.Feature
	}{
		{"nothing", []core.CapID{dashboard.CapUse}, []dashboard.Feature{}},
		{"a section", []core.CapID{capHits, dashboard.CapUse}, []dashboard.Feature{{Name: "antispam", Title: "Anti-spam", Mode: "shadow", Group: "antispam"}}},
		{"settings.view", []core.CapID{dashboard.CapUse, "settings.view"}, []dashboard.Feature{
			{Name: "antispam", Title: "Anti-spam", Mode: "shadow", Group: "antispam"},
			{Name: "github", Title: "GitHub", Mode: "on", Group: "github", Search: "issues, bugs"},
			{Name: "levels", Title: "Levels", Mode: "off", Group: "levels"},
			{Name: "mod", Title: "Moderation", Mode: "off"},
		}},
	} {
		dashboard.SetGate(d, allow(webapi.Viewer{UserID: 1, Name: "ann", Caps: tt.caps}))
		rec := do(t, d, http.MethodGet, dashboard.PathMe, nil)
		var me dashboard.Me
		if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
			t.Fatalf("%s: %d %s", tt.name, rec.Code, rec.Body)
		}
		if me.Features == nil || !slices.Equal(me.Features, tt.want) {
			t.Errorf("%s: %+v, want %+v", tt.name, me.Features, tt.want)
		}
	}
}

// code is an error envelope's code; "" for another body.
func code(tb testing.TB, body []byte) string {
	tb.Helper()
	var env webapi.Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return ""
	}
	return env.Error.Code
}
