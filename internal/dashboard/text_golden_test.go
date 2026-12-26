package dashboard_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/goldentest"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// textRow reaches one place the dashboard answers with a plain-text page; over changes the
// dashboard's dependencies (nil: none).
type textRow struct {
	site  string
	reach func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder
}

// textRows are the dashboard's writeText sites, one row each, less serveFile's two (a file
// that vanishes or stops being a regular file between serveBuilt's check and the open), which
// write the not-found page the rows below pin.
func textRows() []textRow {
	// get serves method target on a dashboard over webDir ("": the built fixture) with host as
	// the Host ("": the base URL's).
	get := func(method, target, webDir, host string) func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
		return func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			d, _ := newDashboard(t, options{webDir: webDir, over: over})
			r := httptest.NewRequestWithContext(t.Context(), method, target, nil)
			r.Host = testHost
			if host != "" {
				r.Host = host
			}
			rec := httptest.NewRecorder()
			dashboard.Handler(d).ServeHTTP(rec, r)
			return rec
		}
	}
	return []textRow{
		{"static.go static: method not allowed", get(http.MethodPost, "/", "", "")},
		{"static.go static: invalid path", get(http.MethodGet, "/%2e%2e/etc/passwd", "", "")},
		{"static.go static: dotfile", get(http.MethodGet, "/.env", "", "")},
		{"static.go static: under /api or /auth", get(http.MethodGet, "/%2e/api/me", "", "")},
		{"static.go serveBuilt: not built", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			return get(http.MethodGet, "/", t.TempDir(), "")(t, over)
		}},
		{"static.go serveBuilt: missing asset", get(http.MethodGet, "/assets/app-old.js", "", "")},
		{"middleware.go internalError: outside /api", func(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
			t.Helper()
			d, _ := newDashboard(t, options{over: over})
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/callback", nil)
			r.Host = testHost
			rec := httptest.NewRecorder()
			dashboard.InternalError(d, rec, r, "c0ffee")
			return rec
		}},
		{"middleware.go checkHost: unknown host", get(http.MethodGet, "/", "", "evil.example")},
	}
}

// titleOnly is a real provider's name and title, with no endpoints.
type titleOnly struct{ webapi.Provider }

func (titleOnly) API(*webapi.Router) {}

// meSections serves GET /api/me on a dashboard with the settings section, by its shipped name
// and title (features' sections are pinned in cmd/kei-kun, which may import them).
func meSections(t *testing.T, over func(*dashboard.Deps)) *httptest.ResponseRecorder {
	t.Helper()
	withSettings := func(deps *dashboard.Deps) {
		deps.Caps = testCaps(t, staffDoc(), accesstest.Declaring("settings", settingsapi.Capabilities[settingsapi.Editor](nil), nil))
		if over != nil {
			over(deps)
		}
	}
	d, _ := newDashboard(t, options{over: withSettings}, titleOnly{&settingsapi.API{}})
	dashboard.SetGate(d, allow(webapi.Viewer{
		UserID: 4, Name: "root", Admin: true, Caps: []core.CapID{dashboard.CapUse, settingsapi.CapView},
	}))
	return do(t, d, http.MethodGet, dashboard.PathMe, nil)
}

// TestTextGolden: every plain-text page the dashboard writes, one row each with its status,
// content type and body, and the settings section's title as /api/me lists it, in English,
// against testdata/text.golden (GOLDEN_UPDATE=1 rewrites it).
func TestTextGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, row := range textRows() {
		rec := row.reach(t, nil)
		fmt.Fprintf(&b, "%s\n  text: %d %s %q\n", row.site, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	rec := meSections(t, nil)
	fmt.Fprintf(&b, "own.go me: settings section\n  me: %d %s\n", rec.Code, rec.Body.String())
	goldentest.Check(t, "text.golden", b.String())
}
