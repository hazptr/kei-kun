package filing

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extindex/extindextest"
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
	e.index.extFields = []string{"Source", "extension"}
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

// about writes a report about typed and returns the message before sending.
func (e *env) about(typed string) shown {
	e.t.Helper()
	return e.fill(alice, e.start(alice), false, "No pages", typed, "", "x")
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

func (e *env) drafts() (n int) {
	e.t.Helper()
	if err := e.pool.QueryRow(e.t.Context(), `SELECT count(*) FROM github_drafts`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// questionOf is what the message before sending says above its list; "" when it doesn't ask.
func questionOf(s shown) string {
	_, rest, _ := strings.Cut(s.text, "**Did you mean one of these extensions?**\n")
	line, _, _ := strings.Cut(rest, "\n")
	return line
}

// wantQuestion checks that s asks about typed and offers the choices want; none without.
func (e *env) wantQuestion(what string, s shown, typed string, want ...string) {
	e.t.Helper()
	line := ""
	if len(want) > 0 {
		line = "You wrote: " + typed + ". Pick yours in the list below. Not there? Just go on."
	}
	if got := questionOf(s); got != line || !slices.Equal(s.picks, want) || s.buttons["Send"] == "" {
		e.t.Errorf("%s: asks %q with %q, want %q with %q", what, got, s.picks, line, want)
	}
}

// TestTypedExtension walks from the posted button to the issue: a name spelled wrong is asked about in the one
// message, a pick keeps what was typed, and it is what is sent.
func TestTypedExtension(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	e.store(extRepo, extension("org.example.soft", "Exemplaria", "id"))
	soft := e.choice(extRepo, "org.example.soft")
	e.public = true
	m := e.press(alice, idPrefix+pathStart).modal
	wantValues(t, "the window", shown{modal: m}, "", "", "", "")
	review := e.fill(alice, m, true, "No pages", "exemplria 1.4.3", "", "x")
	e.public = false
	if review.kind != discord.InteractionResponseTypeCreateMessage || !slices.Equal(review.rows, []string{"Pick your extension", "Send | Change something"}) {
		t.Errorf("review %+v", review)
	}
	e.wantQuestion("a typo", review, "exemplria 1.4.3", soft)

	picked := e.pick(alice, review.buttons["select"], soft)
	if !strings.HasPrefix(picked.text, "**Got it: Exemplaria. Your report is NOT sent yet.**\n") ||
		!strings.Contains(picked.text, "### Extension\n\nExemplaria (exemplria 1.4.3)\n") || !slices.Equal(picked.rows, []string{"Send | Change something"}) {
		t.Fatalf("picked %+v", picked)
	}
	// Pressed twice, or in a message from before, it doesn't nest.
	if again := e.pick(alice, review.buttons["select"], soft); !strings.HasPrefix(again.text, textUnsent) || strings.Count(again.text, "Exemplaria (") != 1 {
		t.Errorf("picked twice: %q", again.text)
	}
	if got := e.press(alice, review.buttons["Send"]); !strings.HasPrefix(got.text, textChanged) {
		t.Errorf("sent from the message before the pick: %q", got.text)
	}
	page := e.press(alice, picked.buttons["Change something"])
	wantValues(t, "changed", page, "No pages", "Exemplaria (exemplria 1.4.3)", "", "x")
	e.press(alice, e.fill(alice, page.modal, true, "No pages", "Exemplaria (exemplria 1.4.3)", "", "more").buttons["Send"])
	e.work()
	e.wantMade("No pages")
	if body := e.gh.made[0].in.Body; !strings.Contains(body, "### Extension\n\nExemplaria (exemplria 1.4.3)\n") || !strings.Contains(body, "more") {
		t.Errorf("made %q", body)
	}
}

// TestUnrecognized: what is asked for what is typed.
func TestUnrecognized(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	for i, url := range []string{extRepo, extRepo, extOther} { // three packages of one name
		e.store(url, extension(fmt.Sprintf("org.example.hub%d", i), "Hub Site", "en"))
	}
	e.store(extRepo, extension("org.example.twin", "Twin Site", "en"), extension("org.example.plain", "Plain (unofficial)", "en"),
		extension("org.example.gone", "Gone Site", "en"), extension("org.example.gone2", "Gone Site Anew", "en"),
		extension("org.example.soft", "Exemplaria", "id"), extension("org.example.night", "Night Atlas", "en"),
		extindex.Package{Pkg: "org.example.adult", Name: "Adult Place", Version: "1", Code: 1, Content: extindex.ContentNSFW})
	e.store(extOther, extension("org.example.twin", "Twin Site", "en")) // one package in two repositories
	e.remove("org.example.gone")
	set := e.exts.Current()
	set.Content = extindex.ContentHideNSFW
	e.exts.Set(set)
	scans, soft, twin := e.choice(extRepo, "org.example.scans"), e.choice(extRepo, "org.example.soft"), e.choice(extRepo, "org.example.twin")
	hub, plain, anew := e.choice(extRepo, "org.example.hub0"), e.choice(extRepo, "org.example.plain"), e.choice(extRepo, "org.example.gone2")
	e.index.names = []string{"Reader and Scans"}

	for typed, want := range map[string][]string{
		"Example Scans":            nil,
		"example scans 1.4.3":      nil, // the version aside
		"Example Scans v1.4 (en)":  nil,
		"[EN] Example Scans":       nil,
		"Plain (unofficial)":       nil,
		"Plain (unofficial) 1.2.3": nil,
		"Twin Site":                nil,
		"Hub Site":                 nil,
		"Adult Place":              nil, // hidden, yet listed
		"Other Reader and Scans":   nil, // both, as the index reads it
		"org.example.scans":        nil,
		"":                         nil,
		"1.6.74":                   nil,
		"v1.6.74":                  nil,
		"!!!":                      nil,
		"😀":                        nil,
		"n/a":                      nil, // although Night Atlas begins so
		"zzz":                      nil,
		"id:1":                     nil,
		"adult":                    nil,    // never offered
		"Gone Site":                {anew}, // listed no more
		"scans":                    {scans},
		"Scans 1.4 (latest)":       {scans},
		"twin":                     {twin}, // a name once
		"hub":                      {hub},
		"exemplria":                {soft},
		"Exempl ria":               {soft},
		"plain":                    {plain},
	} {
		e.wantQuestion(typed, e.about(typed), discordfmt.Inline(typed), want...)
	}

	for i := range 30 {
		e.store(extRepo, extension(fmt.Sprintf("org.example.many%d", i), fmt.Sprintf("Many %d", i), "en"))
	}
	if got := e.about("many"); len(got.picks) != maxOffered {
		t.Errorf("%d to pick from", len(got.picks))
	}
}

// TestPicked: what a pick does once the answer, or the extension, is another one than when the list was shown.
func TestPicked(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	scans, reader := e.choice(extRepo, "org.example.scans"), e.choice(extRepo, "org.example.reader")
	shows := func(what string, got shown, first, answer string) {
		t.Helper()
		if !strings.HasPrefix(got.text, first+"\n") || !strings.Contains(got.text, "### Extension\n\n"+answer+"\n") {
			t.Errorf("%s: %q, want the answer %q", what, got.text, answer)
		}
	}
	review := e.about("scans")
	e.fill(alice, e.press(alice, review.buttons["Change something"]).modal, true, "No pages", "Other Reader 1.2", "", "x")
	shows("named since", e.pick(alice, review.buttons["select"], scans), textUnsent, "Other Reader 1.2")
	e.fill(alice, e.press(alice, review.buttons["Change something"]).modal, true, "No pages", "read", "", "x")
	shows("another typo since", e.pick(alice, review.buttons["select"], reader), "**Got it: Other Reader. Your report is NOT sent yet.**", "Other Reader (read)")
	e.fill(alice, e.press(alice, review.buttons["Change something"]).modal, true, "No pages", "", "", "x")
	shows("emptied since", e.pick(alice, review.buttons["select"], scans), textUnsent, "_No response_")

	review = e.about("scans")
	for _, id := range []string{"id:0", "id:x", "id:99999999999999999999", "scans"} {
		shows(id, e.pick(alice, review.buttons["select"], id), textUnsent, "scans")
	}
	e.remove("org.example.scans")
	got := e.pick(alice, review.buttons["select"], scans)
	shows("removed since", got, textUnsent, "scans")
	if len(got.picks) != 0 {
		t.Errorf("a removed one is offered: %+v", got)
	}
	e.set.Forms[0].ExtensionSearch = false
	shows("switched off since", e.pick(alice, review.buttons["select"], reader), textUnsent, "scans")
}

// TestLongAnswer: an answer that has no room for the name isn't asked about: it would be too long to change.
func TestLongAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(strings.Replace(extForm, "type: input", "type: textarea", 1))
	scans := e.choice(extRepo, "org.example.scans")
	e.store(extRepo, extension("org.example.longer", "Example Scans Extended", "en"))
	room := maxTextInput - len("Example Scans ()")
	long := func(n int) string { return "scans (" + strings.Repeat("x", n-len("scans ()")) + ")" }
	fits := e.about(long(room))
	if !slices.Equal(fits.picks, []string{scans}) {
		t.Fatalf("with room: asks %q", questionOf(fits))
	}
	// The longer name has no room, whatever a press says.
	if got := e.pick(alice, fits.buttons["select"], e.choice(extRepo, "org.example.longer")); !strings.HasPrefix(got.text, textUnsent) || strings.Contains(got.text, "Extended (") {
		t.Errorf("picked one without room: %.200q", got.text)
	}
	picked := e.pick(alice, fits.buttons["select"], scans)
	if v := values(t, e.press(alice, picked.buttons["Change something"]).modal); len([]rune(v[1])) != maxTextInput || !strings.HasSuffix(v[1], "x))") {
		t.Errorf("an answer of %d", len([]rune(v[1])))
	}
	e.wantQuestion("without", e.about(long(room+1)), "")
}

// TestWhichForms: the forms whose field is asked about, and filled in from the command's option.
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
		filled     []string // the window's texts with the command's option
		asks       bool
	}{
		{"a line", extForm, nil, []string{"", "Example Scans", "", ""}, true},
		{"a text", form(field("textarea", "Extension")), nil, []string{"", "Example Scans"}, true},
		{"switch off", extForm, func(e *env) { e.set.Forms[0].ExtensionSearch = false }, []string{"", "Example Scans", "", ""}, false},
		{"field gone", form(field("input", "What")), nil, []string{"", ""}, false},
		{"not tied to extensions", extForm, func(e *env) { e.index.extFields = nil }, []string{"", "", "", ""}, false},
		{"no repositories", extForm, func(e *env) { e.lists() }, []string{"", "", "", ""}, false},
		{"index invalid", extForm, func(e *env) {
			e.s.Extensions = extindex.New(nil, []core.Problem{core.NoStatus()}, e.pool, testGuild, nil, e.clk.Now, e.s.Log)
		}, []string{"", "Example Scans", "", ""}, true}, // what is stored counts, as for /ext
		{"a dropdown", form(field("dropdown", "Extension"), field("input", "What")), nil, []string{"", ""}, false},
		{"hidden", form(field("input", `"<!-- Extension -->"`), field("input", "What")), func(e *env) { e.index.extFields = []string{"<!-- Extension -->"} }, []string{"", ""}, false},
		{"two of one label", form(field("input", "Extension"), field("textarea", "Extension")), nil, []string{"", "Example Scans", ""}, true},
		{"the first label wins", form(field("input", "EXTENSION"), field("input", "source")), nil, []string{"", "", "Example Scans"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.readyExt(tt.form)
			scans := e.choice(extRepo, "org.example.scans")
			if tt.with != nil {
				tt.with(e)
			}
			got := e.commandWith(alice, "new", map[string]string{"extension": scans})
			wantValues(t, "named", got, tt.filled...)
			answers := make([]any, len(inputs(got.modal)))
			for i := range answers {
				answers[i] = "scans"
			}
			if c, ok := inputs(got.modal)[1].(discord.StringSelectMenuComponent); ok {
				answers[1] = []string{c.Options[0].Value}
			}
			if review := e.fill(alice, got.modal, false, answers...); (len(review.picks) > 0) != tt.asks || review.buttons["Send"] == "" {
				t.Errorf("review %+v", review)
			}
		})
	}
}

// TestExtensionOnPage2: a field on a later page is asked about once it is filled in, and a pick writes there.
func TestExtensionOnPage2(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	form := "name: Report\nbody:\n"
	for _, l := range []string{"A", "B", "C", "D", "Extension"} {
		form += "  - type: input\n    attributes: {label: " + l + "}\n"
	}
	e.readyExt(form)
	scans := e.choice(extRepo, "org.example.scans")
	start := e.commandWith(alice, "new", map[string]string{"extension": scans})
	wantValues(t, "page 1", start, "", "", "", "", "")
	card := e.fill(alice, start.modal, false, "No pages", "", "", "", "")
	if len(card.picks) != 0 || card.buttons["Next questions"] == "" {
		t.Fatalf("page 1 of 2: %+v", card)
	}
	review := e.fill(alice, e.press(alice, card.buttons["Next questions"]).modal, true, "scans")
	e.wantQuestion("page 2", review, "scans", scans)
	picked := e.pick(alice, review.buttons["select"], scans)
	if !strings.Contains(picked.text, "### Extension\n\nExample Scans (scans)\n") {
		t.Errorf("picked %q", picked.text)
	}
	parts := e.press(alice, picked.buttons["Change something"])
	wantValues(t, "changed", e.press(alice, parts.buttons["2: Extension"]), "Example Scans (scans)")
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
	for v, want := range map[string]string{
		e.choice(extRepo, "org.example.scans"): "Example Scans", "other reader": "other reader", "!!!": "!!!", "exam": "exam",
		gone: "", adult: "", "id:9223372036854775807": "",
	} {
		wantValues(t, v, named(v), "", want, "", "")
	}
	if n := e.drafts(); n != 0 {
		t.Errorf("%d drafts stored before the window was sent", n)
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

// TestExtensionThroughPicker: the extension named with the command outlives the choice of the form, and the
// draft in the way.
func TestExtensionThroughPicker(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.readyExt(extForm)
	e.set.Forms = append(e.set.Forms, FormRef{Form: "example/app/bug.yml"})
	for typed, want := range map[string]string{
		"a/b 100% (é)": "a/b 100% (é)", e.choice(extRepo, "org.example.scans"): "Example Scans",
		strings.Repeat("é", 30): "", // no room in a custom ID
	} {
		options := map[string]string{"extension": typed}
		pick := e.commandWith(alice, "new", options)
		if len(pick.picks) != 2 {
			t.Fatalf("picker %+v", pick)
		}
		wantValues(t, "with the field", e.pick(alice, pick.buttons["select"], pick.picks[0]), "", want, "", "")
		page := e.pick(alice, pick.buttons["select"], pick.picks[1])
		wantValues(t, "without", page, "", "")

		e.fill(alice, page.modal, true, "Broken", "x")
		back := e.commandWith(alice, "new", options)
		pick = e.press(alice, back.buttons["Delete it and start a new one"])
		if len(pick.picks) != 2 {
			t.Fatalf("picker anew %+v", pick)
		}
		wantValues(t, "anew", e.pick(alice, pick.buttons["select"], pick.picks[0]), "", want, "", "")
	}
}

// TestLargestMessage: everything at its longest still fits, and the checkboxes stay whole.
func TestLargestMessage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	boxes := ""
	for i := range 5 {
		boxes += fmt.Sprintf("        - {label: \"%d%s\", required: true}\n", i, strings.Repeat("_w*", 98)) // 297 and a line end each
	}
	e.readyExt("name: Report\nbody:\n  - type: textarea\n    attributes: {label: Extension}\n  - type: textarea\n    attributes: {label: What}\n" +
		"  - type: checkboxes\n    attributes:\n      label: Terms\n      options:\n" + boxes)
	for i := range 12 {
		e.store(extRepo, extension(fmt.Sprintf("org.example.long%d", i), fmt.Sprintf("Long %d %s", i, strings.Repeat("*", 90)), "en"))
	}
	// A repository, an account and an extension's name of the most characters.
	repo := strings.Repeat("o", 39) + "/" + strings.Repeat("r", 100)
	e.sql(`UPDATE github_filing_targets SET name = $1`, repo)
	e.sql(`UPDATE github_filing_account SET login = $1`, strings.Repeat("l", 39))
	e.set.Forms[0].Form, e.index.ext = formKey(repo, "report.yml"), strings.Repeat("N", 60)
	e.set.ShowReporter, e.set.Forms[0].ClosedWithin, e.nick = true, 30*24*time.Hour, strings.Repeat("*", 32)
	for i := range 5 {
		e.index.found = append(e.index.found, Duplicate{Number: 2147483000 + i, Title: strings.Repeat("*", 256), Closed: i > 0})
	}
	got := e.fill(alice, e.start(alice), false, strings.Repeat("*", 194), "long "+strings.Repeat("*", 300),
		"https://cdn.discordapp.com/"+strings.Repeat("*", 3900)) // look checks the limits
	if len(got.rows) != 3 || len(got.picks) != maxOffered || got.files != 1 || got.buttons["Send"] == "" {
		t.Fatalf("largest %+v", got)
	}
	if n := strings.Count(got.text, "/issues/21474830"); n < 3 || n == 5 {
		t.Errorf("%d similar issues, want the last ones dropped: %d", n, discordfmt.Units(got.text))
	}
	if n := strings.Count(got.text, "_w*"); n != 5*98 {
		t.Errorf("%d of the checkboxes' words", n)
	}
	for _, want := range []string{"Same as #2147483000", "Your title was: ", "Links to files on Discord stop working after a while."} {
		if !strings.Contains(got.text+fmt.Sprint(got.buttons), want) {
			t.Errorf("lacks %q", want)
		}
	}
}

// TestShownAnswers: what the form hides and the boxes Send confirms are in the issue, not a second time above them.
func TestShownAnswers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.gh.repos[0].files["bug.yml"] = simpleForm + "  - type: checkboxes\n    attributes: {label: Terms, options: [{label: I searched, required: true}]}\n" +
		"  - type: input\n    attributes: {label: \"<!-- footer -->\", value: made here}\n"
	e.ready("bug.yml")
	got := e.fill(alice, e.command(alice, "new", "").modal, false, "Broken", "x")
	if strings.Contains(got.text, "footer") || strings.Contains(got.text, "### Terms") || strings.Contains(got.text, "[x]") || got.files != 0 ||
		strings.Count(got.text, "I searched") != 1 {
		t.Errorf("shown %q", got.text)
	}
	e.press(alice, got.buttons["Send"])
	e.work()
	if body := e.gh.made[0].in.Body; !strings.Contains(body, "### <!-- footer -->") || !strings.Contains(body, "### Terms\n\n- [x] I searched") {
		t.Errorf("made %q", body)
	}
}
