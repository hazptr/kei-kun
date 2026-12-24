package i18n_test

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// TestRetiredWords: no English message and no dashboard string uses a word the glossary replaced
// (docs/translating.md, Words). The CLI and the logs aren't in the catalogs and keep theirs. The other
// words the dashboard's search finds things by are never shown, and are often the replaced ones.
func TestRetiredWords(t *testing.T) {
	t.Parallel()
	texts := dashboardStrings(t)
	maps.DeleteFunc(texts, func(id, _ string) bool { return strings.HasPrefix(id, "search.words.") })
	c := i18ntest.Catalog(t)
	for _, m := range shippedMessages(t) {
		// Not a section's title, "Search".
		if id := string(m.id); (strings.HasSuffix(id, ".search") && !strings.Contains(id, ".section.")) || strings.HasSuffix(id, "_search") {
			continue
		}
		pattern, ok := c.English(m.id)
		if !ok {
			t.Fatalf("%s: not in the catalog", m.id)
		}
		texts[string(m.id)] = pattern
	}
	allowed := map[string]string{
		"access.settings.scopes.scope.help": "exempt", // quotes an ID
		"status.grant":                      "Grant",  // Discord's permissions, for the bot
		"overview.grant":                    "Grant",
	}
	for id, text := range texts {
		word := retiredWord(text)
		if want := allowed[id]; word != want {
			t.Errorf("%s: %q: retired word %q, want %q; see Words in docs/translating.md", id, text, word, want)
		}
		delete(allowed, id)
	}
	for id := range allowed {
		t.Errorf("%s: allowed, but no such text", id)
	}
}

// TestRetiredWord: whole words in any case, not a placeholder's name.
func TestRetiredWord(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"Trial": "Trial", "2 modules": "modules", "Dry run done": "Dry run", "Hints: shadow mode.": "shadow mode",
		"Restart required: {modules}": "", "{module} off": "", "{n, plural, one {# scope} other {# rules}}": "scope",
		"Industrial": "", "Shadow": "",
	} {
		if got := retiredWord(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// retiredWord is the first retired word in the message pattern text, "" when it has none.
func retiredWord(text string) string {
	placeholder := regexp.MustCompile(`\{\w+`)
	retired := regexp.MustCompile(`(?i)\b(trial|silent|shadow mode|modules?|scopes?|exempt(ed|ions?)?|capabilit(y|ies)|` +
		`grant(s|ed)?|overrid(e|es|den)|resync|reconcile|backfill|dry[ -]run|prefix calls?|stale|native|binding|` +
		`support hints?|fixed repl(y|ies)|references?|gateway|cached?|routes?|colours?|cancelled|organisations?)\b`)
	return retired.FindString(placeholder.ReplaceAllString(text, ""))
}

// dashboardStrings are the dashboard's own texts by ID, read from web/src/app/strings.ts.
func dashboardStrings(t *testing.T) map[string]string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "app", "strings.ts"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	entry := regexp.MustCompile(`(?m)^ {2}"([\w.]+)":\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'),$`)
	for _, m := range entry.FindAllSubmatch(src, -1) {
		out[string(m[1])] = string(m[2]) + string(m[3])
	}
	if keys := regexp.MustCompile(`(?m)^ {2}"[\w.]+":`).FindAll(src, -1); len(out) != len(keys) || len(out) == 0 {
		t.Fatalf("read %d texts of %d in strings.ts", len(out), len(keys))
	}
	return out
}
