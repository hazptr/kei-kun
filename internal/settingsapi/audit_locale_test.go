package settingsapi_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// TestAuditPseudo: each audit summary of the section (the golden's rows), with a locale picker
// that renders everything in en-XA: the summary comes from the catalog, nothing in English. The
// stored summary has lost the argument marks (webapi.SetAuditSummary makes them spaces), so the
// row's argument values are cut out of it, in order, before the rest is checked.
func TestAuditPseudo(t *testing.T) {
	t.Parallel()
	for _, row := range auditRows() {
		t.Run(row.site, func(t *testing.T) {
			t.Parallel()
			summary := auditSummary(t, row, i18ntest.Fixed{Printer: i18ntest.Pseudo(t)}, nil)
			if !strings.ContainsRune(summary, '⟦') {
				t.Errorf("%q not rendered by the pseudo-locale", summary)
			}
			var text strings.Builder
			rest := summary
			for _, arg := range row.args {
				before, after, ok := strings.Cut(rest, arg)
				if !ok {
					t.Fatalf("argument %q not in %q", arg, rest)
				}
				text.WriteString(before)
				rest = after
			}
			text.WriteString(rest)
			i18ntest.NoEnglish(t, text.String())
		})
	}
}

// TestAuditServerLocale: each audit summary of the section is written in the server locale, not
// the locale the request asks for; after shared.locale changes, the next one is in the new
// locale.
func TestAuditServerLocale(t *testing.T) {
	t.Parallel()
	c := i18ntest.Translated(t, "de", map[string]string{
		"settingsapi.audit_no_group":    "Einstellungen {group}: keine solche Gruppe",
		"settingsapi.audit_bad_request": "Einstellungen {group}: ungültige Anfrage",
		"settingsapi.audit_patch": "Einstellungen {group}: {keys}" +
			"{installed, select, yes {; Revision {revision} ({via}) übernommen} other {}}",
		"settingsapi.audit_no_change": "Einstellungen {group}: keine Änderung",
		"settingsapi.audit_saved": "Einstellungen {group}: Revision {revision}: " +
			"{normalised, select, yes {vereinheitlicht} other {{keys}}}",
	})
	server := i18ntest.NewSharedLocale("de")
	l := i18n.NewLocales(c, server)
	english := http.Header{"Accept-Language": {"en"}}
	want := []string{
		`Einstellungen "nope": keine solche Gruppe`,
		`Einstellungen "a\"b\\c": keine solche Gruppe`,
		"Einstellungen sample: ungültige Anfrage",
		"Einstellungen sample: count, wait",
		"Einstellungen sample: count; Revision 6 (cli) übernommen",
		"Einstellungen sample: keine Änderung",
		"Einstellungen sample: Revision 5: count, wait",
		"Einstellungen sample: Revision 5: vereinheitlicht",
		`Einstellungen sample: a"b c d`,
		"Einstellungen sample: ",
		"Einstellungen sample: Revision 12345: count, wait",
		"Einstellungen sample: Revision 5: mode",
	}
	rows := auditRows()
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(rows), len(want))
	}
	for i, row := range rows {
		if got := auditSummary(t, row, l, english); got != want[i] {
			t.Errorf("%s: %q, want %q", row.site, got, want[i])
		}
	}
	server.Set("en")
	i := slices.IndexFunc(rows, func(r auditRow) bool { return r.site == "patch: saved, normalised" })
	if got, want := auditSummary(t, rows[i], l, english), "settings sample: revision 5: normalised"; got != want {
		t.Errorf("after the change to en: %q, want %q", got, want)
	}
}
