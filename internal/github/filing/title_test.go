package filing

import (
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
)

// titleOf is the title the modal of Edit title starts with.
func titleOf(t *testing.T, m *discord.ModalCreate) string {
	t.Helper()
	if m == nil {
		t.Fatal("no modal")
	}
	in, ok := inputs(m)[0].(discord.TextInputComponent)
	if !ok {
		t.Fatalf("modal %+v", m)
	}
	return in.Value
}

// wantPreview checks the title a preview shows, and the typed one below it; "" for none.
func wantPreview(t *testing.T, got shown, title, typed string) {
	t.Helper()
	line := "Your title: " + typed
	if !strings.Contains(got.text, "\n"+title+"\n") || got.buttons["Submit"] == "" ||
		strings.Contains(got.text, "Your title: ") != (typed != "") || !strings.Contains(got.text+"\n", line) && typed != "" {
		t.Errorf("preview %q, want the title %q, typed %q", got.text, title, typed)
	}
}

// TestTitleNamesExtension: the extension's name is put before the typed title, in the preview and the issue,
// and is asked for once a step.
func TestTitleNamesExtension(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.ext = "Example Scans"
	preview := e.write(alice, " Http 403 *error*", "x")
	wantPreview(t, preview, `Example Scans: Http 403 \*error\*`, `Http 403 \*error\*`)
	e.press(alice, preview.buttons["Discard"])

	e.index.named = 0
	preview = e.write(alice, "Http 403 as in #1", "x")
	if !strings.Contains(preview.text, "\nYour title: Http 403 as in #1") || !strings.Contains(e.index.asked.Body, "\n\nx") {
		t.Errorf("preview %q, searched for %+v", preview.text, e.index.asked)
	}
	if got := e.press(alice, preview.buttons["Submit"]); got.text != "Sending." {
		t.Errorf("submit: %q", got.text)
	}
	if e.index.named != 2 {
		t.Errorf("name asked for %d times in two steps", e.index.named)
	}
	e.work()
	made := e.gh.titles()
	if len(made) != 1 || made[0] == "Example Scans: Http 403 as in #1" || strings.ReplaceAll(made[0], "\u200b", "") != "Example Scans: Http 403 as in #1" {
		t.Errorf("made %q", made)
	}

	// Another member's issue of the same title is found by the one it was filed under, as written.
	if got := e.write(bob, "Http 403 as in #1", "y"); got.buttons["This one: #100"] == "" {
		t.Errorf("the same title: %+v", got)
	}
}

// TestSearchAsTyped: an added name neither loses a match of the typed title nor brings issues that share
// only the name.
func TestSearchAsTyped(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.ext, e.index.half = "Example Comic Reader", true
	e.index.found = []Duplicate{{Number: 3, Title: "Example Comic Reader: filters"}, {Number: 4, Title: "Cloudflare error"}}
	got := e.write(alice, "Cloudflare error", "x")
	if got.buttons["This one: #4"] == "" || got.buttons["This one: #3"] != "" {
		t.Errorf("duplicates %+v", got)
	}
	wantPreview(t, e.press(alice, got.buttons["File anyway"]), "Example Comic Reader: Cloudflare error", "Cloudflare error")
}

// TestTitleAsTyped: the titles nothing is added to.
func TestTitleAsTyped(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, form, title, shown string }{
		{"named", "", "Example Scans is down", ""},
		{"form with a title", "title: \"[Bug] \"\n", "[Bug] Broken", `\[Bug\] Broken`},
		{"too long with the name", "", strings.Repeat("a", 245), ""},
		// Each reference takes a zero-width space: 243 characters as written, 258 with the name.
		{"too long with the name once neutralised", "", strings.Repeat("#1 ", 8) + strings.Repeat("a", 211), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.gh.repos[0].files["bug.yml"] = simpleForm + tt.form
			e.ready()
			e.index.ext = "Example Scans"
			preview := e.write(alice, tt.title, "x")
			if strings.Contains(preview.text, "Your title: ") || tt.shown != "" && !strings.Contains(preview.text, tt.shown) {
				t.Errorf("preview %q", preview.text)
			}
			e.press(alice, preview.buttons["Submit"])
			e.work()
			made := e.gh.titles()
			if len(made) != 1 || strings.ReplaceAll(made[0], "\u200b", "") != tt.title {
				t.Errorf("made %q", made)
			}
		})
	}
}

// TestEditTitle: a title set in the preview is filed as it is, until the one of page 1 is changed.
func TestEditTitle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.ext = "Example Scans"
	preview := e.write(alice, "Http 403 error", "x")
	m := e.press(alice, preview.buttons["Edit title"]).modal
	if got := titleOf(t, m); got != "Example Scans: Http 403 error" {
		t.Errorf("starts with %q", got)
	}
	card := e.fill(alice, m, true, " ")
	if !strings.Contains(card.text, "Page 1: 1 missing") || card.buttons["Submit"] != "" {
		t.Errorf("blank: %+v", card)
	}
	preview = e.fill(alice, m, true, "No pages")
	wantPreview(t, preview, "No pages", "")
	if got := titleOf(t, e.press(alice, preview.buttons["Edit title"]).modal); got != "No pages" {
		t.Errorf("then starts with %q", got)
	}

	page := e.press(alice, e.press(alice, preview.buttons["Edit"]).buttons["Page 1"]).modal
	wantPreview(t, e.fill(alice, page, true, "No pages", "more"), "No pages", "")
	wantPreview(t, e.fill(alice, page, true, "No covers", "more"), "Example Scans: No covers", "No covers")
	preview = e.fill(alice, m, true, "Nothing loads")
	wantPreview(t, preview, "Nothing loads", "")
	e.press(alice, preview.buttons["Submit"])
	e.work()
	e.wantMade("Nothing loads")

	// The draft is gone; the next one starts anew.
	for what, got := range map[string]shown{"button": e.press(alice, preview.buttons["Edit title"]), "modal": e.fill(alice, m, true, "Late")} {
		if got.modal != nil || got.text != "Draft expired." {
			t.Errorf("%s of a draft that is gone: %+v", what, got)
		}
	}
	wantPreview(t, e.write(alice, "No search", "x"), "Example Scans: No search", "No search")
	// As does one that takes the place of a draft with a title set.
	e.sql(`UPDATE github_drafts SET title_kept = true, updated_at = $1`, e.clk.Now().Add(-draftFor))
	wantPreview(t, e.write(alice, "No filters", "x"), "Example Scans: No filters", "No filters")
}

// TestRepeatAsFiled: the same issue is refused whether its title was typed or set in the preview.
func TestRepeatAsFiled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.ext = "Example Scans"
	preview := e.write(alice, "Http 403 error", "x")
	m := e.press(alice, preview.buttons["Edit title"]).modal
	e.press(alice, e.fill(alice, m, true, titleOf(t, m)).buttons["Submit"])
	e.work()
	if got := e.press(alice, e.write(alice, "Http 403 error", "x").buttons["Submit"]); !strings.Contains(got.text, "/issues/100") {
		t.Errorf("typed again: %q", got.text)
	}
}

// TestPassedAsFiled: File anyway holds while the title to file stays, whatever else changes.
func TestPassedAsFiled(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.ext, e.index.found = "Example Scans", []Duplicate{{Number: 7, Title: "Old"}}
	found := e.write(alice, "No pages", "x")
	e.index.named = 0
	preview := e.press(alice, found.buttons["File anyway"])
	if e.index.named != 1 {
		t.Errorf("name asked for %d times in one step", e.index.named)
	}
	wantPreview(t, preview, "Example Scans: No pages", "No pages")
	page := e.press(alice, e.press(alice, preview.buttons["Edit"]).buttons["Page 1"]).modal
	if got := e.fill(alice, page, true, "No pages", "more"); got.buttons["Submit"] == "" {
		t.Errorf("another answer: %+v", got)
	}
	e.index.ext = "Other Reader"
	if got := e.fill(alice, page, true, "No pages", "Other Reader"); got.buttons["File anyway"] == "" {
		t.Errorf("another extension: %+v", got)
	}
}

// TestCatalogSwapped: a name that is gone at Submit, as after a restart, or is there only then, has the new
// preview shown first.
func TestCatalogSwapped(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, before, after, title, typed string }{
		{"gone", "Example Scans", "", "No pages", ""},
		{"new", "", "Example Scans", "Example Scans: No pages", "No pages"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.ready()
			e.index.ext = tt.before
			preview := e.write(alice, "No pages", "x")
			e.index.ext = tt.after
			again := e.press(alice, preview.buttons["Submit"])
			wantPreview(t, again, tt.title, tt.typed)
			if got := e.states(); len(got) != 0 {
				t.Fatalf("filed %v without showing it", got)
			}
			e.press(alice, again.buttons["Submit"])
			e.work()
			e.wantMade(tt.title)
		})
	}
}
