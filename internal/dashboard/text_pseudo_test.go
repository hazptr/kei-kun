package dashboard_test

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// pseudoLocale is a locale picker that renders every request in en-XA.
func pseudoLocale(t *testing.T) func(*dashboard.Deps) {
	t.Helper()
	return func(d *dashboard.Deps) { d.Locales = i18ntest.Fixed{Printer: i18ntest.Pseudo(t)} }
}

// TestTextPseudo: every plain-text page the dashboard writes (the golden's rows), with a
// locale picker that renders each request in en-XA: the page comes from the catalog, nothing
// in English.
func TestTextPseudo(t *testing.T) {
	t.Parallel()
	for _, row := range textRows() {
		t.Run(row.site, func(t *testing.T) {
			t.Parallel()
			body := row.reach(t, pseudoLocale(t)).Body.String()
			if !strings.ContainsRune(body, '⟦') {
				t.Errorf("%q not rendered by the pseudo-locale", body)
			}
			i18ntest.NoEnglish(t, body)
		})
	}
}

// TestMeSectionsPseudo: /api/me renders each section's title in the request's locale.
func TestMeSectionsPseudo(t *testing.T) {
	t.Parallel()
	rec := meSections(t, pseudoLocale(t))
	var me dashboard.Me
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	if len(me.Sections) != 1 || !strings.ContainsRune(me.Sections[0].Title, '⟦') {
		t.Fatalf("sections %+v not rendered by the pseudo-locale", me.Sections)
	}
	i18ntest.NoEnglish(t, me.Sections[0].Title)
}

// TestTextAcceptLanguagePseudo: a page asked for in en-XA is English: the pseudo-locale is never
// picked by a tag, only injected by tests.
func TestTextAcceptLanguagePseudo(t *testing.T) {
	t.Parallel()
	d, _ := newDashboard(t, options{})
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
	r.Host = testHost
	r.Header.Set("Accept-Language", "en-XA")
	rec := httptest.NewRecorder()
	dashboard.Handler(d).ServeHTTP(rec, r)
	if rec.Code != http.StatusMethodNotAllowed || rec.Body.String() != "Method not allowed.\n" {
		t.Errorf("%d %q", rec.Code, rec.Body)
	}
}
