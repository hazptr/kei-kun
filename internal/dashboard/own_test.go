package dashboard_test

import (
	"net/http"
	"testing"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestStatusRoute: /api/status carries the host's rows (shadow mode as a flag) and the gateway,
// as /status shows them;
// staff who aren't Administrators get the dashboard's own row without its listen address, web
// directory or listen error.
func TestStatusRoute(t *testing.T) {
	t.Parallel()
	const head = `{"version":"test","startedAt":"2023-11-14T22:13:20Z","gateway":{"state":"Ready","latencyMs":42},` +
		`"modules":[{"module":"antispam","state":"ok","detail":"","shadow":true,"fields":[{"name":"Mode","value":"live"}],` +
		`"host":{"handled":3,"errors":0,"panics":0,"queued":0,"dropped":0,"discarded":0,"jobRestarts":0}},`
	const noStats = `"host":{"handled":0,"errors":0,"panics":0,"queued":0,"dropped":0,"discarded":0,"jobRestarts":0}}]}`
	for _, tt := range []struct {
		admin bool
		want  string
	}{
		{true, head + `{"module":"dashboard","state":"degraded","detail":"not serving: listen tcp :1: in use","shadow":false,` +
			`"fields":[{"name":"Listen","value":"127.0.0.1:0"},{"name":"Web directory","value":"/srv/web"}],` + noStats},
		{false, head + `{"module":"dashboard","state":"degraded","detail":"not serving; not built","shadow":false,` +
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

// TestMeSections: /api/me lists the sections in order, an all-Admin section marked
// adminOnly, and the viewer's admin flag.
func TestMeSections(t *testing.T) {
	t.Parallel()
	empty := provider{name: "empty", title: "Empty", api: func(*webapi.Router) {}}
	adminOnly := provider{name: "rules", title: "Rules", api: func(r *webapi.Router) {
		webapi.Get(r.Admin(), "/rules", func(*http.Request) (int, error) { return 0, nil })
	}}
	d, _ := newDashboard(t, options{}, adminOnly, things(), empty)
	dashboard.SetGate(d, allow(webapi.Viewer{UserID: 4, Name: "root", Admin: true}))
	rec := do(t, d, "GET", dashboard.PathMe, nil)
	want := `{"user":{"id":"4","name":"root","avatar":"","admin":true},"csrfToken":"","sections":[` +
		`{"name":"rules","title":"Rules","adminOnly":true},{"name":"things","title":"Things","adminOnly":false},` +
		`{"name":"empty","title":"Empty","adminOnly":false}]}`
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
