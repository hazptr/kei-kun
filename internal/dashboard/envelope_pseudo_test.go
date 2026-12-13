package dashboard_test

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestEnvelopesPseudo: every envelope the dashboard writes (the golden's rows), with a locale
// picker that renders each request in en-XA: its message comes from the catalog, nothing in
// English.
func TestEnvelopesPseudo(t *testing.T) {
	t.Parallel()
	for _, row := range envelopeRows() {
		t.Run(row.site, func(t *testing.T) {
			t.Parallel()
			pseudo := func(d *dashboard.Deps) { d.Locales = i18ntest.Fixed{Printer: i18ntest.Pseudo(t)} }
			rec := row.reach(t, pseudo)
			var env webapi.Envelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("%v: %s", err, rec.Body)
			}
			if !strings.ContainsRune(env.Error.Message, '⟦') {
				t.Errorf("%q not rendered by the pseudo-locale", env.Error.Message)
			}
			i18ntest.NoEnglish(t, env.Error.Message)
			for _, f := range env.Error.Fields {
				i18ntest.NoEnglish(t, f.Message)
			}
		})
	}
}

// TestEnvelopeAcceptLanguagePseudo: a request asking for en-XA gets English: the pseudo-locale
// is never picked by a tag, only injected by tests.
func TestEnvelopeAcceptLanguagePseudo(t *testing.T) {
	t.Parallel()
	d, _ := newDashboard(t, options{})
	for _, header := range []string{"en-XA", "en-XA, en;q=0.5", ""} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/nope", nil)
		r.Host = testHost
		if header != "" {
			r.Header.Set("Accept-Language", header)
		}
		rec := httptest.NewRecorder()
		dashboard.Handler(d).ServeHTTP(rec, r)
		if want := `{"error":{"code":"not_found","message":"Not found.","fields":[]}}`; rec.Code != http.StatusNotFound || rec.Body.String() != want {
			t.Errorf("%q: %d %s, want 404 %s", header, rec.Code, rec.Body, want)
		}
	}
}
