package issueform

import (
	"html"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// cmarkRequired makes the tests that need cmark-gfm fail without it rather than skip, as in CI.
const cmarkRequired = "KEIKUN_TEST_CMARK_REQUIRED"

// needCmark skips a test on a machine without cmark-gfm.
func needCmark(tb testing.TB) {
	tb.Helper()
	if _, err := exec.LookPath("cmark-gfm"); err == nil {
		return
	}
	if os.Getenv(cmarkRequired) != "" {
		tb.Fatal("cmark-gfm is not installed")
	}
	tb.Skip("cmark-gfm is not installed")
}

// omitted is what cmark-gfm puts for a tag or comment.
const omitted = "<!-- raw HTML omitted -->"

// cmark is body as cmark-gfm renders it, the parser GitHub uses.
func cmark(tb testing.TB, body string) string {
	tb.Helper()
	cmd := exec.CommandContext(tb.Context(), "cmark-gfm",
		"-e", "table", "-e", "strikethrough", "-e", "autolink", "-e", "tasklist")
	cmd.Stdin = strings.NewReader(body)
	page, err := cmd.Output()
	if err != nil {
		tb.Fatal(err)
	}
	return string(page)
}

var (
	pageTag   = regexp.MustCompile(`<[^>]*>`)
	mathBlock = regexp.MustCompile(`(?is)<pre><code class="language-math">(.*?)</code></pre>`)
	// linkless is where GitHub links nothing, but for formulas.
	linkless = regexp.MustCompile(`(?s)<pre>.*?</pre>|<code>.*?</code>|<a [^>]*>.*?</a>`)
	liveText = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])@[a-z0-9_-]|#\d|\bgh-\d|/(?:issues|pull|discussions)/\d|(?:^|[^\w/])[0-9a-f]{7,40}\b`)
	// footnote is a definition of one: GitHub reads them, but cmark-gfm's program doesn't.
	footnote = regexp.MustCompile(`\[\^[^\]\s]+\]:`)
	formula  = regexp.MustCompile(`\$<code>.*</code>\$`)
	// pageLink is an address a page may link or show, an email also without "mailto:", which cmark-gfm
	// leaves out after a typed one, and one typed without its scheme; liveLink is one that is a reference.
	pageLink = regexp.MustCompile(`(?i)^(?:https?|ftp)://|^www\.|^[\w.+-]*mailto:|^[^/:]+@[^/]+$`)
	liveLink = regexp.MustCompile(`(?i)^https?://(?:www\.)?github\.com(?:/[^/?#]+/[^/?#]+/(?:issues|pull|discussions|commit)/[0-9a-f]|` +
		`.*https?://(?:www\.)?github\.com/[^/?#]+/[^/?#]+/(?:issues|pull|discussions)/\d)`)
	addresses = regexp.MustCompile(`(?:href|src)="([^"]*)"`)
	pageHead  = regexp.MustCompile(`(?s)<h[1-6]>(.*?)</h[1-6]>`)
	altText   = regexp.MustCompile(`<img [^>]*alt="([^"]*)"[^>]*>`)
)

// checkRendered fails for anything of a member's that acts in body as cmark-gfm renders it: a mention, a
// reference or a link to one, or a tag.
func checkRendered(tb testing.TB, body string) string {
	tb.Helper()
	page := cmark(tb, body)
	if strings.Contains(page, omitted) {
		tb.Errorf("tag in %q", dots(body))
	}
	for _, m := range addresses.FindAllStringSubmatch(page, -1) {
		if a := html.UnescapeString(m[1]); !pageLink.MatchString(a) || liveLink.MatchString(a) {
			tb.Errorf("link to %s in %q", a, dots(body))
		}
	}
	if m := formula.FindString(page); m != "" {
		tb.Errorf("formula %s of %q", m, dots(body))
	}
	if m := footnote.FindString(linkless.ReplaceAllString(page, "\x01")); m != "" && strings.Contains(body, m) { // not with an escaped ":"
		tb.Errorf("footnote %s of %q", m, dots(body))
	}
	text := linkless.ReplaceAllString(mathBlock.ReplaceAllString(page, "$1"), "\x01")
	if m := liveText.FindString(html.UnescapeString(pageTag.ReplaceAllString(text, "\x01"))); m != "" {
		tb.Errorf("%q live in %q", m, dots(body))
	}
	return page
}

// checkBody is checkRendered for a whole body of f, which must also have f's sections and no other heading
// that reads as one of them.
func checkBody(tb testing.TB, f *Form, body string) {
	tb.Helper()
	mark, rest, _ := strings.Cut(body, "\n")
	if !strings.HasPrefix(mark, "<!-- filing:") {
		tb.Errorf("no mark: %q", dots(body))
	}
	page := checkRendered(tb, rest)
	want := make([]string, len(f.Elements))
	for i := range f.Elements {
		want[i] = f.Elements[i].Label
	}
	var got []string
	for _, m := range pageHead.FindAllStringSubmatchIndex(page, -1) {
		before, head := page[:m[0]], page[m[2]:m[3]]
		if strings.Count(before, "<li>") != strings.Count(before, "</li>") ||
			strings.Count(before, "<blockquote>") != strings.Count(before, "</blockquote>") {
			got = append(got, "nested: ")
		}
		name := html.UnescapeString(pageTag.ReplaceAllString(head, ""))
		alt := html.UnescapeString(pageTag.ReplaceAllString(altText.ReplaceAllString(head, "$1"), ""))
		if slices.ContainsFunc(want, func(label string) bool {
			return strings.HasPrefix(headingKey(name), headingKey(label)) || strings.HasPrefix(headingKey(alt), headingKey(label))
		}) {
			got = append(got, name)
		} else if n := len(got); n > 0 && got[n-1] == "nested: " {
			got = got[:n-1] // a heading of the member's own
		}
	}
	if !slices.Equal(got, want) {
		tb.Errorf("sections %q of %q", got, dots(body))
	}
}
