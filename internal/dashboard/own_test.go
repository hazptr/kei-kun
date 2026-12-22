package dashboard_test

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestStatusRoute: /api/status carries the host's rows (a feature module's mode and its silent
// inner switches, none for a core service), the gateway and
// the permissions report, as /status shows them; staff who aren't Administrators get the
// dashboard's own row without its listen address, web directory or listen error.
func TestStatusRoute(t *testing.T) {
	t.Parallel()
	const zero = `"host":{"handled":0,"errors":0,"panics":0,"queued":0,"queuedBytes":0,"dropped":0,"droppedProtected":0,"discarded":0,"jobRestarts":0}`
	const head = `{"version":"test","startedAt":"2023-11-14T22:13:20Z","gateway":{"state":"Ready","latencyMs":42},` +
		`"modules":[{"module":"antispam","mode":"shadow","state":"ok","detail":"","silent":[],"fields":[{"name":"Mode","value":"live"}],` +
		`"host":{"handled":3,"errors":0,"panics":0,"queued":0,"queuedBytes":2048,"dropped":0,"droppedProtected":1,"discarded":0,"jobRestarts":0}},` +
		`{"module":"tags","mode":"on","state":"ok","detail":"","silent":[{"key":"tags.shadow","label":"Prefix: silent"}],"fields":[],` + zero + `},` +
		`{"module":"levels","mode":"off","state":"ok","detail":"","silent":[],"fields":[],` + zero + `},`
	const noStats = zero + `}],` +
		`"permissions":{"inServer":true,"checked":true,"missing":["Kick Members"],"inviteUrl":"https://discord.com/oauth2/authorize?x","channels":[]},` +
		`"commands":{"pending":false,"refused":false}}`
	for _, tt := range []struct {
		admin bool
		want  string
	}{
		{true, head + `{"module":"dashboard","mode":"","state":"degraded","detail":"not serving: listen tcp :1: in use","silent":[],` +
			`"fields":[{"name":"Listen","value":"127.0.0.1:0"},{"name":"Web directory","value":"/srv/web"}],` + noStats},
		{false, head + `{"module":"dashboard","mode":"","state":"degraded","detail":"not serving; not built","silent":[],` +
			`"fields":[{"name":"Sessions","value":"unknown"}],` + noStats},
	} {
		d, _ := newDashboard(t, options{webDir: "/nonexistent-web"})
		dashboard.SetGate(d, allow(webapi.Viewer{UserID: 1, Name: "ann", Admin: tt.admin}))
		rec := do(t, d, "GET", dashboard.PathStatus, nil)
		if rec.Code != http.StatusOK || rec.Body.String() != tt.want {
			t.Errorf("admin %v: %d %s", tt.admin, rec.Code, rec.Body)
		}
	}
}

// TestMeSections: /api/me lists the viewer's capabilities and the sections whose capability they
// hold, in order, each with its capability, and the viewer's admin flag.
func TestMeSections(t *testing.T) {
	t.Parallel()
	empty := provider{name: "empty", title: "Empty", api: func(*webapi.Router) {}}
	setup := provider{name: "rules", title: "Rules", cap: dashboard.CapSetup, api: func(r *webapi.Router) {
		webapi.Get(r, "/rules", func(*http.Request) (int, error) { return 0, nil })
	}}
	d, _ := newDashboard(t, options{}, setup, things(), empty)
	for _, tt := range []struct {
		admin bool
		want  string
	}{
		{true, `{"user":{"id":"4","name":"root","avatar":"","admin":true},` +
			`"caps":["dashboard.audit","dashboard.health","dashboard.setup","dashboard.use"],"csrfToken":"","sections":[` +
			`{"name":"rules","title":"Rules","cap":"dashboard.setup"},{"name":"things","title":"Things","cap":"dashboard.use"},` +
			`{"name":"empty","title":"Empty","cap":"dashboard.use"}],"app":"2397318d356b5996"}`},
		{false, `{"user":{"id":"4","name":"root","avatar":"","admin":false},` +
			`"caps":["dashboard.audit","dashboard.health","dashboard.use"],"csrfToken":"","sections":[` +
			`{"name":"things","title":"Things","cap":"dashboard.use"},{"name":"empty","title":"Empty","cap":"dashboard.use"}],"app":"2397318d356b5996"}`},
	} {
		dashboard.SetGate(d, allow(webapi.Viewer{UserID: 4, Name: "root", Admin: tt.admin}))
		rec := do(t, d, "GET", dashboard.PathMe, nil)
		if rec.Code != http.StatusOK || rec.Body.String() != tt.want {
			t.Errorf("admin %v: %d %s", tt.admin, rec.Code, rec.Body)
		}
	}
}

// TestStatusRouteNoPermissions: without a permissions report the field is there, unchecked and
// empty.
func TestStatusRouteNoPermissions(t *testing.T) {
	t.Parallel()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	deps := testDeps(t, slog.New(slog.DiscardHandler), noDB{}, &fakeAccess{})
	deps.Permissions = nil
	d, err := dashboard.New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 1, Name: "ann", Admin: true}))
	rec := do(t, d, "GET", dashboard.PathStatus, nil)
	const want = `"permissions":{"inServer":true,"checked":false,"missing":[],"inviteUrl":"","channels":[]},"commands":{"pending":false,"refused":false}}`
	if rec.Code != http.StatusOK || !strings.HasSuffix(rec.Body.String(), want) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// rawProvider is a section whose API registers on the router it is given, as is.
type rawProvider struct {
	provider
}

func (p rawProvider) API(r *webapi.Router) { p.api(r) }

// TestNewRefusesUngated: dashboard.New fails for a section route registered outside Need (a read
// and a change alike), one needing a capability nobody declared, a section capability nobody
// declared, and Need(core.Public).
func TestNewRefusesUngated(t *testing.T) {
	t.Parallel()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	read := func(*http.Request) (int, error) { return 0, nil }
	write := func(*http.Request, struct{}) (int, error) { return 0, nil }
	for _, tt := range []struct {
		name string
		p    webapi.Provider
		want string
	}{
		{
			"ungated GET",
			rawProvider{provider{name: "a", title: "A", api: func(r *webapi.Router) { webapi.Get(r, "/x", read) }}},
			"GET /x: registered outside Need",
		},
		{
			"ungated POST",
			rawProvider{provider{name: "a", title: "A", api: func(r *webapi.Router) { webapi.Post(r, "/x", write) }}},
			"POST /x: registered outside Need",
		},
		{"undeclared route capability", provider{name: "a", title: "A", api: func(r *webapi.Router) {
			webapi.Get(r.Need("a.nothing"), "/x", read)
		}}, "Need(a.nothing): nobody declared it"},
		{"undeclared section capability", provider{name: "a", title: "A", cap: "a.nothing", api: func(r *webapi.Router) {
			webapi.Get(r, "/x", read)
		}}, `section "a": Cap a.nothing: nobody declared it`},
		{"Need(Public)", rawProvider{provider{name: "a", title: "A", api: func(r *webapi.Router) {
			webapi.Get(r.Need(core.Public), "/x", read)
		}}}, "a section route needs a capability"},
	} {
		deps := testDeps(t, slog.New(slog.DiscardHandler), noDB{}, &fakeAccess{})
		if _, err := dashboard.New(cfg, deps, tt.p); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want %q", tt.name, err, tt.want)
		}
	}
}
