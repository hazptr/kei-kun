package dashboard_test

import (
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// TestAuditPseudo: each of the dashboard's own audit summaries (the golden's rows), with a
// locale picker that renders everything in en-XA: the summary comes from the catalog, nothing in
// English.
func TestAuditPseudo(t *testing.T) {
	t.Parallel()
	for i, s := range auditSites() {
		t.Run(s.site, func(t *testing.T) {
			t.Parallel()
			summary := summaryOf(siteRow(t, s, i, pseudoLocale(t)))
			if !strings.ContainsRune(summary, '⟦') {
				t.Errorf("%q not rendered by the pseudo-locale", summary)
			}
			i18ntest.NoEnglish(t, summary)
		})
	}
}

// TestAuditServerLocale: each of the dashboard's own audit summaries is written in the server
// locale, not the locale the request asks for; after shared.locale changes, the next row is in
// the new locale and the rows written before keep theirs.
func TestAuditServerLocale(t *testing.T) {
	t.Parallel()
	c := i18ntest.Translated(t, "de", map[string]string{
		"dashboard.audit_member_data":       "Daten von {id} gelöscht",
		"dashboard.audit_member_data_all":   "Daten und Verlauf von {id} gelöscht",
		"dashboard.audit_member_data_files": "{summary}, nicht alle Dateien",
		"dashboard.audit_signed_in":         "Angemeldet",
		"dashboard.audit_sign_in_refused":   "Anmeldung abgelehnt",
		"dashboard.audit_signed_out":        "Abgemeldet",
		"dashboard.audit_revoked":           "Zugang entzogen",
	})
	server := i18ntest.NewSharedLocale("de")
	h := newHarnessWith(t, "", func(d *dashboard.Deps) { d.Locales = i18n.NewLocales(c, server) }, things())
	english := map[string]string{"Accept-Language": "en"}
	sites := auditSites()
	for i, s := range sites {
		s.act(h, snowflake.ID(30+i), english)
	}
	server.Set("en")
	sites[0].act(h, 40, english)
	want := []string{
		"30 GET /auth/callback NULL 303 Angemeldet",
		"31 GET /auth/callback NULL 303 Anmeldung abgelehnt",
		"32 GET /auth/callback NULL 303 Angemeldet",
		"32 POST /api/logout NULL 200 Abgemeldet",
		"33 GET /auth/callback NULL 303 Angemeldet",
		"33 GET /api/m/things/things/{id} things 401 Zugang entzogen",
		"34 GET /auth/callback NULL 303 Angemeldet",
		"34 POST /api/m/things/things things 401 Zugang entzogen",
		"35 GET /auth/callback NULL 303 Angemeldet",
		"35 POST /api/members/{user}/delete-data NULL 200 Daten von 1215000000000000061 gelöscht",
		"36 GET /auth/callback NULL 303 Angemeldet",
		"36 POST /api/members/{user}/delete-data NULL 200 Daten und Verlauf von 1215000000000000061 gelöscht",
		"37 GET /auth/callback NULL 303 Angemeldet",
		"37 POST /api/members/{user}/delete-data NULL 200 Daten und Verlauf von 1215000000000000061 gelöscht, nicht alle Dateien",
		"40 GET /auth/callback NULL 303 Signed in",
	}
	if got := h.audit(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("audit rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
