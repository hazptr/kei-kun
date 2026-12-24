package dashboard_test

import (
	"encoding/json"
	"errors"
	"net/http"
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

// fakeModes is main's modules view: antispam running in Shadow and saved On with a note under
// Off, github On, levels Off, mod Off without a group, modlog On posting two categories, and one
// unknown key.
type fakeModes struct{}

func (fakeModes) Modules() ([]dashboard.ModuleMode, []core.FieldError) {
	since := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	three := []core.Mode{core.ModeOff, core.ModeShadow, core.ModeOn}
	two := []core.Mode{core.ModeOff, core.ModeOn}
	return []dashboard.ModuleMode{
		{
			Name: "antispam", Label: core.Literal("Anti-spam"), Modes: three, Running: core.ModeShadow, Stored: core.ModeOn, Since: since, Group: "antispam",
			OffNote: core.Literal("Off leaves the honeypot notice posted."),
		},
		{Name: "github", Label: core.Literal("GitHub"), Modes: two, Running: core.ModeOn, Stored: core.ModeOn, Group: "github", OnNote: core.Literal("Answers right away.")},
		{Name: "levels", Label: core.Literal("Levels"), Modes: two, Running: core.ModeOff, Stored: core.ModeOff, Group: "levels"},
		{Name: "mod", Label: core.Literal("Moderation"), Modes: two, Running: core.ModeOff, Stored: core.ModeOff},
		{Name: "modlog", Label: core.Literal("Mod log"), Modes: two, Running: core.ModeOn, Stored: core.ModeOn, Posting: []core.Msg{core.Literal("Messages"), core.Literal("Moderation")}},
	}, []core.FieldError{core.ErrUnknownSetting("bogus")}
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

// TestModulesRoute: /api/modules lists each feature module with its modes, the running and the
// stored one, since when it runs so (null when not recorded), its health row's state, problems and
// silent switches (a module the host has no row for is OK), its group and its Off note ("" none); the modules group's
// problems rendered; the other rows as core services; and the restart's availability and the
// process's start.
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
	const want = `{"features":[` +
		`{"name":"antispam","label":"Anti-spam","modes":["off","shadow","on"],"running":"shadow","stored":"on",` +
		`"since":"2026-12-20T10:00:00Z","state":"ok","problems":[],"silent":[],"posting":null,"group":"antispam",` +
		`"offNote":"Off leaves the honeypot notice posted.","onNote":""},` +
		`{"name":"github","label":"GitHub","modes":["off","on"],"running":"on","stored":"on","since":null,"state":"ok",` +
		`"problems":[],"silent":[{"key":"github.hints","label":"Issue hints: Shadow"}],"posting":null,"group":"github","offNote":"","onNote":"Answers right away."},` +
		`{"name":"levels","label":"Levels","modes":["off","on"],"running":"off","stored":"off","since":null,"state":"ok",` +
		`"problems":[],"silent":[],"posting":null,"group":"levels","offNote":"","onNote":""},` +
		`{"name":"mod","label":"Moderation","modes":["off","on"],"running":"off","stored":"off","since":null,"state":"ok",` +
		`"problems":[],"silent":[],"posting":null,"group":"","offNote":"","onNote":""},` +
		`{"name":"modlog","label":"Mod log","modes":["off","on"],"running":"on","stored":"on","since":null,"state":"ok",` +
		`"problems":[],"silent":[],"posting":["Messages","Moderation"],"group":"","offNote":"","onNote":""}],` +
		`"problems":["bogus: is not a setting"],` +
		`"services":[{"name":"dashboard","label":"Dashboard","state":"degraded","problems":[{"state":"degraded","subject":null,"text":"Not reachable","retry":null,"fix":null,"part":""}]}],` +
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
// without dashboard.setup.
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
			"no dashboard.setup", &fakeRestarter{available: true}, time.Hour,
			webapi.Viewer{UserID: 2, Name: "bob", Caps: []core.CapID{dashboard.CapUse, "settings.view"}},
			http.StatusForbidden, webapi.CodeMissingCapability, 0,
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

// code is an error envelope's code; "" for another body.
func code(tb testing.TB, body []byte) string {
	tb.Helper()
	var env webapi.Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return ""
	}
	return env.Error.Code
}
