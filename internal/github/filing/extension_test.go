package filing

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
	"github.com/hazptr/kei-kun/internal/github/issueform"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

const (
	extForm = `name: Report
body:
  - type: input
    id: ext
    attributes: {label: Extension, description: Name and version}
  - type: input
    attributes: {label: Language}
  - type: input
    attributes: {label: What}
`
	extRepo  = "https://a.example.org/index.json"
	extOther = "https://b.example.org/index.json"
)

func extension(pkg, name string, langs ...string) extindex.Package {
	return extindex.Package{Pkg: pkg, Name: name, Version: "1.6.5", Code: 65, Langs: langs, Content: extindex.ContentSafe}
}

// readyExt is ready with form, its extension search on, and two extensions listed.
func (e *env) readyExt(form string) {
	e.t.Helper()
	e.gh.repos[0].files["report.yml"] = form
	e.ready("report.yml")
	e.set.Forms[0].ExtensionSearch = true
	e.index.extFields, e.index.langFields = []string{"Source", "extension"}, []string{"LANGUAGE"}
	e.lists(extRepo, extOther)
	e.store(extRepo, extension("org.example.scans", "App: Example Scans", "es-419"), extension("org.example.reader", "Other Reader", "en", "fr"))
}

// lists configures the extension repositories.
func (e *env) lists(urls ...string) {
	e.t.Helper()
	set := extindex.DefaultSettings()
	for _, u := range urls {
		set.Repositories = append(set.Repositories, extindex.Repository{URL: u, Link: extindex.LinkNone})
	}
	e.exts.Set(set)
	extindextest.Feeds(e.t, e.pool, testGuild, urls...)
}

func (e *env) store(url string, pkgs ...extindex.Package) {
	e.t.Helper()
	extindextest.Store(e.t, e.pool, testGuild, url, e.clk.Now(), nil, pkgs...)
}

func (e *env) choice(url, pkg string) string {
	e.t.Helper()
	return extindex.ChoiceValue(extindextest.ID(e.t, e.pool, testGuild, url, pkg))
}

func (e *env) remove(pkg string) {
	e.t.Helper()
	extindextest.Remove(e.t, e.pool, testGuild, extRepo, e.clk.Now(), pkg)
}

// find starts an issue and searches for typed.
func (e *env) find(typed string) shown {
	e.t.Helper()
	return e.fill(alice, e.command(alice, "new", "").modal, false, typed)
}

// values are what a modal's text inputs start with.
func values(t *testing.T, m *discord.ModalCreate) []string {
	t.Helper()
	if m == nil {
		t.Fatal("no modal")
	}
	var out []string
	for _, c := range inputs(m) {
		if in, ok := c.(discord.TextInputComponent); ok {
			out = append(out, in.Value)
		}
	}
	return out
}

func wantValues(t *testing.T, what string, got shown, want ...string) {
	t.Helper()
	if v := values(t, got.modal); !slices.Equal(v, want) {
		t.Errorf("%s: starts with %q, want %q", what, v, want)
	}
}

// isSearch reports whether m asks for the extension.
func isSearch(m *discord.ModalCreate) bool { return m != nil && strings.Contains(m.CustomID, pathFind) }

func (e *env) drafts() (n int) {
	e.t.Helper()
	if err := e.pool.QueryRow(e.t.Context(), `SELECT count(*) FROM github_drafts`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// TestPickExtension walks from the posted button to the issue: the search is answered in a message of the
// member's own, the one picked fills in page 1, both editable, and nothing is stored before that is submitted.
func TestPickExtension(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	e.public = true
	m := e.press(alice, idPrefix+pathStart).modal
	if !isSearch(m) || m.Title != "Report" {
		t.Fatalf("starts with %+v", m)
	}
	found := e.fill(alice, m, true, "example")
	e.public = false
	scans := e.choice(extRepo, "org.example.scans")
	if found.kind != discord.InteractionResponseTypeCreateMessage || !slices.Contains(found.picks, scans) || found.buttons["Search again"] == "" || found.buttons["Not listed"] == "" {
		t.Fatalf("found %+v", found)
	}
	if again := e.press(alice, found.buttons["Search again"]).modal; !isSearch(again) {
		t.Errorf("searches again with %+v", again)
	} else if got := e.fill(alice, again, true, "reader"); got.kind != discord.InteractionResponseTypeUpdateMessage || len(got.picks) != 1 {
		t.Errorf("found again %+v", got)
	}
	wantValues(t, "not listed", e.press(alice, found.buttons["Not listed"]), "", "", "", "")
	wantValues(t, "several languages", e.pick(alice, found.buttons["select"], e.choice(extRepo, "org.example.reader")), "", "Other Reader", "", "")
	page := e.pick(alice, found.buttons["select"], scans)
	wantValues(t, "picked", page, "", "Example Scans", "Latin American Spanish", "")
	if l, ok := page.modal.Components[1].(discord.LabelComponent); !ok || l.Description != "Name and version · Newest: 1.6.5" {
		t.Errorf("the extension's field: %+v", page.modal.Components[1])
	}
	if n := e.drafts(); n != 0 {
		t.Errorf("%d drafts stored before page 1", n)
	}
	preview := e.fill(alice, page.modal, true, "No pages", "Example Scans 1.6.4", "Spanish", "x")
	if !strings.Contains(preview.text, "### Extension\n\nExample Scans 1.6.4\n\n### Language\n\nSpanish") {
		t.Errorf("preview %q", preview.text)
	}
	e.press(alice, preview.buttons["Submit"])
	e.work()
	e.wantMade("No pages")
}

// TestWhichForms: the forms an issue starts with the search for, and the fields a pick fills in.
func TestWhichForms(t *testing.T) {
	t.Parallel()
	field := func(typ, label string) string {
		if typ == "dropdown" {
			return "  - type: dropdown\n    attributes: {label: " + label + ", options: [a, b]}\n"
		}
		return "  - type: " + typ + "\n    attributes: {label: " + label + "}\n"
	}
	form := func(fields ...string) string { return "name: Report\nbody:\n" + strings.Join(fields, "") }
	for _, tt := range []struct {
		name, form string
		with       func(e *env)
		want       []string // page 1 once picked; nil: no search
	}{
		{"switch off", extForm, func(e *env) { e.set.Forms[0].ExtensionSearch = false }, nil},
		{"field gone", form(field("input", "What")), nil, nil},
		{"not tied to extensions", extForm, func(e *env) { e.index.extFields = nil }, nil},
		{"no repositories", extForm, func(e *env) { e.lists() }, nil},
		{"nothing listed", extForm, func(e *env) { e.remove("org.example.scans"); e.remove("org.example.reader") }, nil},
		{"index invalid", extForm, func(e *env) {
			e.s.Extensions = extindex.New(nil, []core.Problem{core.NoStatus()}, e.pool, testGuild, nil, e.clk.Now, e.s.Log)
		}, nil},
		{"a dropdown", form(field("dropdown", "Extension"), field("input", "What")), nil, nil},
		{"hidden", form(field("input", `"<!-- Extension -->"`), field("input", "What")), func(e *env) { e.index.extFields = []string{"<!-- Extension -->"} }, nil},
		{"on page 2", form(field("input", "A"), field("input", "B"), field("input", "C"), field("input", "D"), field("input", "Extension")), nil, nil},
		{"two of one label", form(field("input", "Extension"), field("textarea", "Extension")), nil, []string{"", "Example Scans", ""}},
		{"the first is a dropdown", form(field("dropdown", "Extension"), field("input", "extension")), nil, nil},
		{"the first label wins", form(field("input", "EXTENSION"), field("input", "source")), nil, []string{"", "", "Example Scans"}},
		{"one field for both", extForm, func(e *env) { e.index.langFields = e.index.extFields }, []string{"", "Example Scans", "", ""}},
		{"language on page 2", form(field("input", "Extension"), field("input", "B"), field("input", "C"), field("input", "D"), field("input", "Language")), nil, []string{"", "Example Scans", "", "", ""}},
		{"language a dropdown", form(field("input", "Extension"), field("dropdown", "Language")), nil, []string{"", "Example Scans"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.readyExt(tt.form)
			scans := e.choice(extRepo, "org.example.scans")
			if tt.with != nil {
				tt.with(e)
			}
			if m := e.command(alice, "new", "").modal; m == nil || isSearch(m) != (tt.want != nil) {
				t.Errorf("starts with %+v", m)
			}
			got := e.commandWith(alice, "new", map[string]string{"extension": scans})
			if tt.want != nil {
				wantValues(t, "named", got, tt.want...)
			} else if v := strings.Join(values(t, got.modal), ""); v != "" {
				t.Errorf("filled in %q", v)
			}
		})
	}
}

// TestFormsExtension: the page offers the switch for a form that is on and has the field.
func TestFormsExtension(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	offered := func(what string, want bool) {
		t.Helper()
		f, _ := call[Forms](e, "GET "+PathForms, nil)
		for _, i := range f.Items {
			if i.Extension != (want && i.File == "report.yml") {
				t.Errorf("%s: %s %t", what, i.File, i.Extension)
			}
		}
	}
	offered("on", true)
	e.set.Forms = []FormRef{{Form: "example/app/report.yml"}, {Form: "example/app/bug.yml"}}
	offered("switched off itself", true)
	e.index.extFields = nil
	offered("no such field", false)
	e.index.extFields, e.set.Forms = []string{"Extension"}, nil
	offered("form off", false)
}

// TestNamedExtension: the command's option, chosen or typed.
func TestNamedExtension(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	e.store(extRepo, extension("org.example.twin", "Twin Site", "en"), extension("org.example.gone", "Gone Site", "en"),
		extindex.Package{Pkg: "org.example.adult", Name: "Adult Site", Version: "1", Code: 1, Content: extindex.ContentNSFW})
	e.store(extOther, extension("org.example.twin", "Twin Site", "en"))
	set := e.exts.Current()
	set.Content = extindex.ContentHideNSFW
	e.exts.Set(set)
	gone, adult := e.choice(extRepo, "org.example.gone"), e.choice(extRepo, "org.example.adult")
	e.remove("org.example.gone")
	named := func(v string) shown {
		t.Helper()
		return e.commandWith(alice, "new", map[string]string{"extension": v})
	}
	wantValues(t, "typed", named("other reader"), "", "Other Reader", "", "")
	wantValues(t, "its package", named("org.example.reader"), "", "Other Reader", "", "")
	for v, found := range map[string]int{
		"Twin Site": 2, "exam": 1, "Gone Site": 0, "Adult Site": 0, "no such": 0, "!!!": 0, gone: 0, adult: 0,
		"id:0": 0, "id:99999999999999999999": 0, "id:9223372036854775807": 0, "id:x": 0,
	} {
		got := named(v)
		if len(got.picks) != found || (got.text == "Not found.") != (found == 0) || got.buttons["Not listed"] == "" {
			t.Errorf("%q: %+v, want %d to pick from", v, got, found)
		}
	}

	focus := func(form, ext string) shown {
		t.Helper()
		return e.interact(4, alice, fmt.Sprintf(`{"type":1,"id":"4","name":"issue","options":[{"type":1,"name":"new","options":[
			{"type":3,"name":"form","value":%q},{"type":3,"name":"extension","value":%q,"focused":true}]}]}`, form, ext), false)
	}
	if got := focus("report", "scans").buttons; len(got) != 1 || got["App: Example Scans · es-419 · 1.6.5 · a.example.org/index.json"] != e.choice(extRepo, "org.example.scans") {
		t.Errorf("choices %v", got)
	}
	if got := focus("", "").buttons; len(got) != 4 {
		t.Errorf("choices for nothing typed %v", got)
	}
	e.set.Mode = ModeTrusted
	if got := focus("", "").buttons; len(got) != 0 {
		t.Errorf("choices for who may not file %v", got)
	}
}

// TestExtensionThroughPicker: the extension named with the command outlives the choice of the form, and is
// ignored by one without the search.
func TestExtensionThroughPicker(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	e.set.Forms = append(e.set.Forms, FormRef{Form: "example/app/bug.yml"})
	for _, typed := range []string{"Example Scans", e.choice(extRepo, "org.example.scans")} {
		pick := e.commandWith(alice, "new", map[string]string{"extension": typed})
		if len(pick.picks) != 2 {
			t.Fatalf("picker %+v", pick)
		}
		wantValues(t, "with the search", e.pick(alice, pick.buttons["select"], pick.picks[0]), "", "Example Scans", "Latin American Spanish", "")
		wantValues(t, "without", e.pick(alice, pick.buttons["select"], pick.picks[1]), "", "")
	}
	pick := e.commandWith(alice, "new", map[string]string{"extension": "example"})
	if m := e.pick(alice, pick.buttons["select"], pick.picks[0]).modal; !isSearch(m) {
		t.Errorf("none named: %+v", m)
	}
}

// TestSearchText: a search without a word finds nothing rather than everything.
func TestSearchText(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	e.store(extRepo, extension("org.example.twin", "Twin Site", "en"))
	e.store(extOther, extension("org.example.twin", "Twin Site", "en"))
	for typed, want := range map[string]int{"!!!": 0, "😀": 0, " ": 0, "id:1": 0, "zzz": 0, "scans": 1, "twin": 2} {
		if got := e.find(typed); len(got.picks) != want || got.kind != discord.InteractionResponseTypeCreateMessage {
			t.Errorf("%q found %+v", typed, got)
		}
	}
	for i := range 30 {
		e.store(extRepo, extension(fmt.Sprintf("org.example.many%d", i), fmt.Sprintf("Many %d", i), "en"))
	}
	if got := e.find("many"); len(got.picks) != maxMatches {
		t.Errorf("%d to pick from", len(got.picks))
	}
}

// TestStepsBeforePage1: each step, also of an old message, shows the draft there is and leaves it as it is, and
// is refused to who may not file now.
func TestStepsBeforePage1(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	e.index.known = []Duplicate{{Number: 7, Title: "Old"}}
	scans := e.choice(extRepo, "org.example.scans")
	search := e.command(alice, "new", "").modal
	found := e.fill(alice, search, false, "example")
	known := e.pick(alice, found.buttons["select"], scans)
	page := e.press(alice, known.buttons["Continue"]).modal
	steps := map[string]func() shown{
		"search":       func() shown { return e.fill(alice, search, true, "example") },
		"pick":         func() shown { return e.pick(alice, found.buttons["select"], scans) },
		"Search again": func() shown { return e.press(alice, found.buttons["Search again"]) },
		"Not listed":   func() shown { return e.press(alice, found.buttons["Not listed"]) },
		"Continue":     func() shown { return e.press(alice, known.buttons["Continue"]) },
		"command":      func() shown { return e.commandWith(alice, "new", map[string]string{"extension": scans}) },
	}
	refused := func(what, want string) {
		t.Helper()
		for name, step := range steps {
			if got := step(); got.modal != nil || !strings.Contains(got.text, want) {
				t.Errorf("%s, %s: %+v, want %q", what, name, got, want)
			}
		}
	}
	on := e.set
	e.set.Mode = ModeOff
	refused("off", "Off.")
	e.set = on
	e.set.Mode = ModeTrusted
	refused("not selected", "Not allowed.")
	e.set = on
	e.set.MemberAge = 10 * 365 * 24 * time.Hour
	refused("over a limit", "<t:")
	e.set = on
	e.set.Forms = nil
	refused("form off", "No forms.")
	e.set = on

	e.fill(alice, page, false, "", "Mine", "", "")
	refused("with a draft", "Page 1: 1 missing")
	if d, err := e.s.draftOf(t.Context(), e.pool, alice); err != nil || d == nil || d.size() != len("Mine") {
		t.Errorf("draft %+v, %v", d, err)
	}
	card := e.command(alice, "new", "")
	e.press(alice, card.buttons["Discard"])

	// Removed since its message was shown; and with the search switched off the form starts as any.
	e.remove("org.example.scans")
	for _, name := range []string{"pick", "Continue"} {
		if got := steps[name](); got.text != "Not found." || got.buttons["Search again"] == "" {
			t.Errorf("%s of a removed one: %+v", name, got)
		}
	}
	e.set.Forms = []FormRef{{Form: "example/app/report.yml"}}
	for _, name := range []string{"pick", "Search again", "Not listed", "Continue"} {
		wantValues(t, "switched off, "+name, steps[name](), "", "", "", "")
	}
}

// TestKnownIssues: the open issues of the extension picked come before page 1, as staff left them.
func TestKnownIssues(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	scans := e.choice(extRepo, "org.example.scans")
	start := func() shown {
		t.Helper()
		return e.commandWith(alice, "new", map[string]string{"extension": scans})
	}
	page := func(title string) *discord.ModalCreate {
		t.Helper()
		e.index.known = nil
		m := start().modal
		e.press(bob, e.fill(bob, m, false, title, "x", "", title).buttons["Submit"])
		return m
	}
	page("Closed by staff")
	page("Removed by staff")
	e.workFor(time.Minute)
	e.wantMade("Closed by staff", "Removed by staff")
	e.sql(`UPDATE github_filings SET closed_at = $1 WHERE issue = 100`, e.clk.Now())
	e.sql(`UPDATE github_filings SET closed_at = $1, removed_at = $1, body = NULL WHERE issue = 101`, e.clk.Now())
	e.index.known = []Duplicate{{Number: 100, Title: "Closed by staff"}, {Number: 101, Title: "Removed by staff"}}
	wantValues(t, "none left", start(), "", "Example Scans", "Latin American Spanish", "")

	for i := range 6 {
		e.index.known = append(e.index.known, Duplicate{Number: i + 1, Title: fmt.Sprintf("Open %d", i+1)})
	}
	got := start()
	if !strings.HasPrefix(got.text, "Known issues: Example Scans\n") || strings.Count(got.text, "/issues/") != 5 ||
		!strings.Contains(got.text, "Open 5") || strings.Contains(got.text, "staff") || len(got.buttons) != 2 {
		t.Errorf("known %+v", got)
	}
	wantValues(t, "Continue", e.press(alice, got.buttons["Continue"]), "", "Example Scans", "Latin American Spanish", "")
	if l := e.index.picked; l.Repo != e.index.asked.Repo || l.Repo == 0 || l.Pkg != "org.example.scans" || l.Limit != maxLook {
		t.Errorf("looked for %+v", l)
	}
	again := e.press(alice, got.buttons["Search again"]).modal
	if !isSearch(again) {
		t.Fatalf("searches again with %+v", again)
	}
	if other := e.fill(alice, again, true, "reader"); other.kind != discord.InteractionResponseTypeUpdateMessage || len(other.picks) != 1 {
		t.Errorf("another one %+v", other)
	}
	e.index.searched = false
	wantValues(t, "not searched", start(), "", "Example Scans", "Latin American Spanish", "")
}

// TestKnownIssuesDeletedMember: the issue of a member whose data was deleted has no title left, and isn't known
// for whatever extension is picked next.
func TestKnownIssuesDeletedMember(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	page := e.commandWith(bob, "new", map[string]string{"extension": e.choice(extRepo, "org.example.reader")}).modal
	e.press(bob, e.fill(bob, page, false, "No pages", "Other Reader", "", "x").buttons["Submit"])
	e.work()
	e.wantMade("No pages")
	if err := DeleteMember(t.Context(), e.pool, bob, true); err != nil {
		t.Fatal(err)
	}
	e.index.known = []Duplicate{{Number: 7, Title: "Old"}}
	got := e.commandWith(alice, "new", map[string]string{"extension": e.choice(extRepo, "org.example.scans")})
	if strings.Count(got.text, "/issues/") != 1 || !strings.Contains(got.text, "/issues/7") {
		t.Errorf("known %q", got.text)
	}
}

func TestLanguageName(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		langs []string
		want  string
	}{
		{[]string{"en"}, "English"},
		{[]string{"es-419"}, "Latin American Spanish"},
		{[]string{"pt-BR"}, "Brazilian Portuguese"},
		{[]string{"pt-br"}, "Brazilian Portuguese"},
		{[]string{"zh-Hans"}, "Simplified Chinese"},
		{[]string{"zh-TW"}, "Chinese (Taiwan)"},
		{[]string{"und"}, ""},
		{[]string{"all"}, ""},
		{[]string{"en", "fr"}, ""},
		{nil, ""},
		{[]string{"other"}, ""},
		{[]string{"qaa"}, ""},
		{[]string{"??"}, ""},
	} {
		if got := languageName(&extindex.Package{Langs: tt.langs}); got != tt.want {
			t.Errorf("%q is %q, want %q", tt.langs, got, tt.want)
		}
	}
}

// TestNewestVersion: the version is added to the field's own description where both fit.
func TestNewestVersion(t *testing.T) {
	t.Parallel()
	pr := i18ntest.Catalog(t).Printer()
	const added = " · Newest: 1.6.5"
	fits := strings.Repeat("a", 100-len([]rune(added)))
	for _, tt := range []struct{ name, description, want string }{
		{"none", "", "Newest: 1.6.5"},
		{"both", "Name and version", "Name and version" + added},
		{"100 characters", fits, fits + added},
		{"101 characters", fits + "a", fits + "a"},
		{"shown above the field", strings.Repeat("a", 101), ""},
	} {
		sh := layOut(&offer{}, "name: x\nbody:\n  - type: input\n    attributes: {label: Extension, description: \""+tt.description+"\"}\n")
		n := slices.IndexFunc(sh.pages[0], func(p issueform.Part) bool { return p.Kind == issueform.Line })
		describe(pr, sh.pages[0], n, "1.6.5")
		if got := sh.pages[0][n].Description; got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
