package dashboard_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// fakePage is an Access page with one read and one change route under dashboard.use; the change
// sets an audit summary.
type fakePage struct{}

func (fakePage) Endpoints() []webapi.Endpoint {
	return []webapi.Endpoint{
		{Method: http.MethodGet, Path: "/api/access", Kind: webapi.KindRead, Cap: webapi.CapUse, Serve: func(w http.ResponseWriter, _ *http.Request) error {
			return webapi.WriteJSON(w, http.StatusOK, map[string]string{"page": "access"})
		}},
		{Method: http.MethodPatch, Path: "/api/access", Kind: webapi.KindChange, Cap: webapi.CapUse, Serve: func(w http.ResponseWriter, r *http.Request) error {
			webapi.SetAuditSummary(r, "access saved: revision 2")
			return webapi.WriteJSON(w, http.StatusOK, map[string]string{"page": "access"})
		}},
	}
}

// TestAccessPageRoutes: the Access page's routes are own routes behind the session, CSRF and
// audit like every other: no session is 401, a forged change 403 csrf, a change audited with
// the page's summary, and both listed with their capability.
func TestAccessPageRoutes(t *testing.T) {
	t.Parallel()
	h := newHarnessWith(t, "", func(deps *dashboard.Deps) { deps.AccessPage = fakePage{} })
	expect(t, "signed out", h.do(req{method: "GET", path: "/api/access"}), http.StatusUnauthorized, "")
	ck := h.signIn(70, false)
	expect(t, "read", h.do(req{method: "GET", path: "/api/access", ck: ck}), http.StatusOK, "")
	expect(t, "forged", h.do(req{method: "PATCH", path: "/api/access", ck: ck, header: map[string]string{dashboard.CSRFHeader: ""}}),
		http.StatusForbidden, "csrf")
	expect(t, "change", h.do(req{method: "PATCH", path: "/api/access", ck: ck}), http.StatusOK, "")
	got := h.audit()
	if len(got) != 2 || got[1] != "70 PATCH /api/access NULL 200 access saved: revision 2" {
		t.Errorf("audit %q", got)
	}
	var routes []string
	for _, r := range h.d.Routes() {
		if strings.HasPrefix(r.Path, "/api/access") {
			routes = append(routes, r.Method+" "+r.Path+" "+string(r.Cap))
		}
	}
	if strings.Join(routes, ", ") != "GET /api/access dashboard.use, PATCH /api/access dashboard.use" {
		t.Errorf("routes %q", routes)
	}
}
