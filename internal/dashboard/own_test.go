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
			`"caps":["dashboard.audit","dashboard.features","dashboard.health","dashboard.setup","dashboard.use"],"csrfToken":"","sections":[` +
			`{"name":"rules","title":"Rules","cap":"dashboard.setup"},{"name":"things","title":"Things","cap":"dashboard.use"},` +
			`{"name":"empty","title":"Empty","cap":"dashboard.use"}],"features":[],"app":"2397318d356b5996"}`},
		{false, `{"user":{"id":"4","name":"root","avatar":"","admin":false},` +
			`"caps":["dashboard.audit","dashboard.health","dashboard.use"],"csrfToken":"","sections":[` +
			`{"name":"things","title":"Things","cap":"dashboard.use"},{"name":"empty","title":"Empty","cap":"dashboard.use"}],"features":[],"app":"2397318d356b5996"}`},
	} {
		dashboard.SetGate(d, allow(webapi.Viewer{UserID: 4, Name: "root", Admin: tt.admin}))
		rec := do(t, d, "GET", dashboard.PathMe, nil)
		if rec.Code != http.StatusOK || rec.Body.String() != tt.want {
			t.Errorf("admin %v: %d %s", tt.admin, rec.Code, rec.Body)
		}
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
