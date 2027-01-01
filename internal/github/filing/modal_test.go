package filing

import (
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// FuzzModals: every page of any form that is offered is a modal Discord takes, empty and with every
// box ticked, every option chosen and the longest answers.
func FuzzModals(f *testing.F) {
	const element = "  - type: %t\n    attributes: {label: %l, options: [%o]}\n"
	with := func(typ, label, options string) string {
		return strings.NewReplacer("%t", typ, "%l", label, "%o", options).Replace(element)
	}
	f.Add("Crash", longForm)
	f.Add(strings.Repeat("ü", 200), "name: x\nbody:\n"+strings.Repeat(with("dropdown", strings.Repeat("L", 60), "a, "+strings.Repeat("b", 101)), 12))
	f.Add("", "name: x\nbody:\n"+with("dropdown", "x", strings.Repeat("a, "+strings.Repeat("b", 120)+", ", 45)))
	f.Add("x", "name: x\nbody:\n"+with("checkboxes", "x", strings.Repeat("{label: https://example.org, required: true},", 25)))
	f.Add("x", "name: x\ntitle: "+strings.Repeat("t", 400)+"\nbody:\n"+
		"  - type: input\n    attributes: {label: x, value: \"a\\nb\", placeholder: \""+strings.Repeat("p\\n", 80)+"\"}\n")
	f.Fuzz(func(t *testing.T, name, body string) {
		if name == "" {
			name = "form"
		}
		sh := layOut(&offer{ref: refOf(1, "x.yml"), name: name, url: "https://github.com/example/app/blob/HEAD/x.yml"}, body)
		if sh == nil {
			return
		}
		pr := i18ntest.Catalog(t).Printer()
		full := &draft{title: strings.Repeat("t", maxIssueTitle), kept: map[string]issueform.Kept{}}
		for i, key := range sh.keys {
			full.kept[key] = issueform.Kept{Text: strings.Repeat("x\n", maxTextInput/2), Picked: sh.form.Elements[i].OptionKeys()}
		}
		for n := range sh.pages {
			for _, d := range []*draft{{}, full} {
				m := (*Service)(nil).modal(pr, sh, d, n, strings.Repeat("d", 32))
				checkModal(t, &m)
			}
		}
		pkg := extindex.Package{Pkg: "org.example.x", Name: "App: " + strings.Repeat("n", 5000), Version: "1.6.5", Langs: []string{"es-419"}}
		for n := range sh.pages[0] {
			if k := sh.pages[0][n].Kind; k == issueform.Line || k == issueform.Text {
				m := (*Service)(nil).filled(pr, sh, places{extension: n, language: -1}, &pkg)
				checkModal(t, &m)
			}
		}
	})
}
