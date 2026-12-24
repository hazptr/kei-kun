package dashboard_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// fakePolicy is a privacy page showing the bot's name and the language, or err.
type fakePolicy struct {
	published bool
	err       error
}

func (f fakePolicy) Published() bool { return f.published }

func (f fakePolicy) Page(_ context.Context, p *i18n.Printer, bot string) ([]byte, error) {
	return []byte("<p>" + bot + " " + p.Tag().String() + "</p>"), f.err
}

// TestPrivacyRoute: GET /privacy needs no session and is cached for minutes under the usual
// security headers; while it isn't published it is a 404 nobody caches, and /api/brand says so.
func TestPrivacyRoute(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		policy fakePolicy
		status int
		cache  string
		body   string
	}{
		{"published", fakePolicy{published: true}, http.StatusOK, "public, max-age=300, no-transform", "<p>Kei en</p>"},
		{"not published", fakePolicy{}, http.StatusNotFound, "no-store", "Not found.\n"},
		{"failing", fakePolicy{published: true, err: errors.New("no database")}, http.StatusInternalServerError, "no-store", "Internal error."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			self := botUser("Kei", "")
			d, _ := newDashboard(t, options{over: func(deps *dashboard.Deps) {
				deps.Policy, deps.SelfREST = c.policy, &fakeSelfREST{user: &self}
			}})
			if err := dashboard.FetchSelf(t.Context(), d); err != nil {
				t.Fatal(err)
			}
			rec := do(t, d, http.MethodGet, "/privacy", nil)
			if rec.Code != c.status || !strings.HasPrefix(rec.Body.String(), c.body) {
				t.Errorf("%d %q, want %d %q", rec.Code, rec.Body, c.status, c.body)
			}
			h := rec.Header()
			if got := h.Get("Cache-Control"); got != c.cache {
				t.Errorf("Cache-Control %q, want %q", got, c.cache)
			}
			if h.Get("Content-Security-Policy") == "" || h.Get("X-Frame-Options") != "DENY" {
				t.Errorf("security headers missing: %v", h)
			}
			if c.status == http.StatusOK && (h.Get("Content-Type") != "text/html; charset=utf-8" || h.Get("Vary") != "Accept-Language") {
				t.Errorf("headers %v", h)
			}
			var b dashboard.Brand
			if err := json.Unmarshal(do(t, d, http.MethodGet, dashboard.PathBrand, nil).Body.Bytes(), &b); err != nil || b.Privacy != c.policy.published {
				t.Errorf("brand %+v, %v; want privacy %v", b, err, c.policy.published)
			}
			if rec := do(t, d, http.MethodPost, "/privacy", nil); rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("POST: %d", rec.Code)
			}
		})
	}
}
