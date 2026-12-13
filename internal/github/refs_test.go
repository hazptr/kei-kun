package github

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestFindRefs covers §6's syntax and skipped text over example-org/app (the default, alias
// app) and example-org/extensions (alias ext); example-org/gone is configured but its rows
// aren't in use.
func TestFindRefs(t *testing.T) {
	t.Parallel()
	const app, ext, gone = "example-org/app", "example-org/extensions", "example-org/gone"
	repos := newRefRepos([]Repository{
		{Repo: app, Alias: "app"}, {Repo: ext, Alias: "ext"}, {Repo: gone, Alias: "gone"},
	}, func(repo string) bool { return repo != gone })
	r := func(repo string, n int) refKey { return refKey{repo: repo, number: n} }
	tests := []struct {
		name    string
		content string
		want    []refKey
	}{
		{"bare", "see #12", []refKey{r(app, 12)}},
		{"bare at start and end", "#1 and #2", []refKey{r(app, 1), r(app, 2)}},
		{"alias", "ext#5 is it", []refKey{r(ext, 5)}},
		{"alias any case", "EXT#5", []refKey{r(ext, 5)}},
		{"owner/name", "example-org/extensions#7.", []refKey{r(ext, 7)}},
		{"owner/name any case", "(Example-Org/Extensions#7)", []refKey{r(ext, 7)}},
		{"punctuation around", "fixed by #3, #4; also (#5)!", []refKey{r(app, 3), r(app, 4), r(app, 5)}},
		{"unknown repository", "other-org/thing#5", nil},
		{"unknown alias", "abc#5", nil},
		{"letter before", "a#1", nil},
		{"digit before", "1#1", nil},
		{"underscore before", "_#1", nil},
		{"slash before", "/#1", nil},
		{"hyphen before", "-#1", []refKey{r(app, 1)}},
		{"dot before", "fixed.#1", []refKey{r(app, 1)}},
		{"alias with a dot after", "ext.#1", []refKey{r(app, 1)}},
		{"entity before an alias", "&ext#1", nil},
		{"escaped", `\#1`, nil},
		{"escaped alias", `\ext#1`, nil},
		{"kelvin sign in an alias", "\u212Aext#1", nil}, // no Unicode case mapping: K (U+212A) isn't k
		{"kelvin sign alone", "e\u212A#1", nil},
		{"precomposed accent before", "app\u00e9#1", nil},
		{"combining accent before", "appe\u0301#1", nil}, // reads as the precomposed form does
		{"combining accent after", "#1\u0301", nil},
		{"keycap tail", "#1\ufe0f\u20e3", nil},
		{"keycap hash", "#\ufe0f\u20e31", nil},
		{"unclosed mention", "<#123 oops", []refKey{r(app, 123)}}, // Discord shows it as text
		{"unicode letter before", "é#1", nil},
		{"html entity", "&#123;", nil},
		{"double hash", "##123", nil},
		{"prefix longer than a key", "x/example-org/app#1", nil},
		{"leading zero", "#012", nil},
		{"zero", "#0", nil},
		{"letter after", "#12a", nil},
		{"underscore after", "#12_", nil},
		{"unicode digit after", "#12٣", nil},
		{"largest", "#2147483647", []refKey{r(app, 2147483647)}},
		{"past 2^31-1", "#2147483648", nil},
		{"eleven digits", "#12345678901", nil},
		{"no number", "# 12 and #x", nil},
		{"distinct", "#3 #3 app#3 example-org/app#3", []refKey{r(app, 3)}},
		{"rows not in use", "gone#5 example-org/gone#6", nil},
		{"rows not in use take no slot", "gone#1 #1 #2 #3", []refKey{r(app, 1), r(app, 2), r(app, 3)}},
		{"4 references", "#1 #2 ext#3 #4", []refKey{r(app, 1), r(app, 2), r(ext, 3)}},

		// skipped text
		{"code block", "```\n#1\n``` #2", []refKey{r(app, 2)}},
		{"code block with language", "```go\nx := 1 // #1\n```", nil},
		{"inline code", "`#1` and ``#2`` #3", []refKey{r(app, 3)}},
		{"block quote", "> #1\n#2", []refKey{r(app, 2)}},
		{"indented block quote", "  > #1", nil},
		{"multi-line quote", "#1\n>>> #2\n#3", []refKey{r(app, 1)}},
		{"quote needs a space", ">#1", []refKey{r(app, 1)}},
		{"spoiler", "||#1|| #2", []refKey{r(app, 2)}},
		{"spoiler across lines", "||a\n#1|| #2", []refKey{r(app, 2)}},
		{"masked link", "[#1](https://example.com/x) #2", []refKey{r(app, 2)}},
		{"masked link with a title", `[a #1](https://x "title") #2`, []refKey{r(app, 2)}},
		{"masked link with a quoted title", `[a #1](https://x 'title')`, nil},
		{"url", "https://github.com/example-org/app/issues/1#issuecomment-2 #3", []refKey{r(app, 3)}},
		{"url with fragment", "https://example.com/#4", nil},
		{"angle url", "<https://example.com/#4> #5", []refKey{r(app, 5)}},
		{"channel mention", "<#123456789012345678>", nil},
		{"user mention", "<@123456789012345678>#1", []refKey{r(app, 1)}},
		{"nickname mention", "<@!123456789012345678>", nil},
		{"role mention", "<@&123456789012345678>", nil},
		{"custom emoji", "<:name:123456789012345678> <a:x:123456789012345678>", nil},
		{"emoji named like a reference", "<:ext:5>", nil},
		{"timestamp", "<t:1700000000:R> <t:1700000000>", nil},
		{"command mention", "</issue search:123456789012345678>", nil},
		{"a span separates", "app`x`#1", []refKey{r(app, 1)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := findRefs(tt.content, repos); !slices.Equal(got, tt.want) {
				t.Errorf("findRefs(%q) = %v, want %v", tt.content, got, tt.want)
			}
		})
	}
}

// TestFindRefsWithoutRepositories finds nothing with no repository configured, and no bare
// reference without a default.
func TestFindRefsWithoutRepositories(t *testing.T) {
	t.Parallel()
	if got := findRefs("#1 app#2", newRefRepos(nil, nil)); got != nil {
		t.Errorf("findRefs = %v", got)
	}
}

// TestFindRefsLongMessage reads a message at Discord's 4000 characters full of references and
// stops at 3.
func TestFindRefsLongMessage(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := 1; b.Len() < 4000; i++ {
		fmt.Fprintf(&b, "#%d ", i)
	}
	got := findRefs(b.String(), newRefRepos([]Repository{{Repo: "example-org/app"}}, nil))
	if len(got) != maxRefs || got[2].number != 3 {
		t.Errorf("findRefs = %v", got)
	}
}

// FuzzFindRefs: no panic, at most 3 distinct references, every number in range; the input
// inside a code block, inline code or a spoiler yields nothing.
func FuzzFindRefs(f *testing.F) {
	for _, s := range []string{"#1", "app#2 ```#3```", "&#4;", "<#5>", "||#6", "é#7", "#\xff1", "a\xc3#1"} {
		f.Add(s)
	}
	repos := newRefRepos([]Repository{{Repo: "example-org/app", Alias: "app"}}, nil)
	f.Fuzz(func(t *testing.T, s string) {
		got := findRefs(s, repos)
		if len(got) > maxRefs {
			t.Fatalf("%d references", len(got))
		}
		for i, r := range got {
			if r.number < 1 || r.repo != "example-org/app" || slices.Contains(got[:i], r) {
				t.Fatalf("findRefs(%q) = %v", s, got)
			}
		}
		if !strings.Contains(s, "`") {
			for _, w := range []string{"```\n" + s + "\n```", "`" + s + "`"} {
				if got := findRefs(w, repos); len(got) != 0 {
					t.Fatalf("findRefs(%q) = %v, want none", w, got)
				}
			}
		}
		if !strings.Contains(s, "|") && !strings.Contains(s, "`") {
			if w := "||" + s + "||"; len(findRefs(w, repos)) != 0 {
				t.Fatalf("findRefs(%q) = %v, want none", w, findRefs(w, repos))
			}
		}
	})
}
