package filing

import (
	"slices"
	"strings"
	"testing"
)

// wantReview checks the title the message before sending shows, and the typed one below it; "" for none.
func wantReview(t *testing.T, got shown, title, typed string) {
	t.Helper()
	line := "Your title was: " + typed
	if !strings.Contains(got.text, "\n"+title+"\n") || got.buttons["Send"] == "" ||
		strings.Contains(got.text, "Your title was: ") != (typed != "") || !strings.Contains(got.text+"\n", line) && typed != "" {
		t.Errorf("review %q, want the title %q, typed %q", got.text, title, typed)
	}
}

// TestTitleNamesExtension: the extension's name is put before the typed title, in what is shown and the issue,
// and is asked for once a step.
func TestTitleNamesExtension(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.ext = "Example Scans"
	review := e.write(alice, " Http 403 *error*", "x")
	wantReview(t, review, `Example Scans: Http 403 \*error\*`, `Http 403 \*error\*`)

	e.sql(`DELETE FROM github_drafts`)
	e.index.named = 0
	review = e.write(alice, "Http 403 as in #1", "x")
	if !strings.Contains(review.text, "\nYour title was: Http 403 as in #1") || !strings.Contains(e.index.asked.Body, "\n\nx") {
		t.Errorf("review %q, searched for %+v", review.text, e.index.asked)
	}
	if got := e.press(alice, review.buttons["Send"]); got.text != textSending {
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
	if got := e.write(bob, "Http 403 as in #1", "y"); got.buttons["Same as #100"] == "" {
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
	if got.buttons["Same as #4"] == "" || got.buttons["Same as #3"] != "" {
		t.Errorf("duplicates %+v", got)
	}
	wantReview(t, got, "Example Comic Reader: Cloudflare error", "Cloudflare error")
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
			review := e.write(alice, tt.title, "x")
			if strings.Contains(review.text, "Your title was: ") || tt.shown != "" && !strings.Contains(review.text, tt.shown) {
				t.Errorf("review %q", review.text)
			}
			e.press(alice, review.buttons["Send"])
			e.work()
			made := e.gh.titles()
			if len(made) != 1 || strings.ReplaceAll(made[0], "\u200b", "") != tt.title {
				t.Errorf("made %q", made)
			}
		})
	}
}

// TestChangedTitle: the name is worked out anew for whatever the window says now.
func TestChangedTitle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.index.ext = "Example Scans"
	review := e.write(alice, "No pages", "x")
	page := e.press(alice, review.buttons["Change something"]).modal
	if got := values(t, page); !slices.Equal(got, []string{"No pages", "x"}) {
		t.Errorf("starts with %q", got)
	}
	if got := e.fill(alice, page, true, " ", "x"); got.text != "**Something is missing: Title.** Press the green button and fill it in." {
		t.Errorf("blank: %+v", got)
	}
	wantReview(t, e.fill(alice, page, true, "No covers", "more"), "Example Scans: No covers", "No covers")
	e.index.ext = "Other Reader"
	wantReview(t, e.fill(alice, page, true, "No covers", "Other Reader"), "Other Reader: No covers", "No covers")
}

// TestLongTitle: one that only fits GitHub until its references are neutralised.
func TestLongTitle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	got := e.write(alice, strings.Repeat("#1 ", 85), "x")
	if got.text != "Your title is too long. Press Change something and make it shorter." || !slices.Equal(got.rows, []string{"Change something"}) {
		t.Fatalf("too long: %+v", got)
	}
	page := e.press(alice, got.buttons["Change something"]).modal
	wantReview(t, e.fill(alice, page, true, "Short", "x"), "Short", "")
}

// TestCatalogSwapped: with a name that is gone at Send, as after a restart, or is there only then, the report is
// shown again, and says that it wasn't sent.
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
			review := e.write(alice, "No pages", "x")
			e.index.ext = tt.after
			again := e.press(alice, review.buttons["Send"])
			wantReview(t, again, tt.title, tt.typed)
			if !strings.HasPrefix(again.text, textChanged+"\n") {
				t.Errorf("says %q", again.text)
			}
			if got := e.states(); len(got) != 0 {
				t.Fatalf("filed %v without showing it", got)
			}
			e.press(alice, again.buttons["Send"])
			e.work()
			e.wantMade(tt.title)
		})
	}
}
