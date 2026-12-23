package issueform

import (
	"bytes"
	"encoding/json"
	"html"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// hostile is something a member may type to reach people or issues through the project's account.
type hostile struct {
	name, text string
	live       bool   // GitHub links it as typed: its golden shows that the case tests something
	keeps      string // what must stand in the body as typed
}

// corpus is what TestWrite and GitHub's own renderer are given. The names and numbers exist: GitHub
// links no others.
func corpus() []hostile {
	const repository = "https://github.com/octocat/Hello-World"
	const issue = repository + "/issues/1"
	const commit = "7fd1a60b01f91b314f59955a4e4d4e80d8edf11d"
	const files = repository + "/blob/" + commit + "/README " + repository + "/blame/" + commit + "/README " + repository + "/tree/" + commit + " " +
		repository + "/compare/" + commit + "...master " + repository + "/commits/" + commit + " " + repository + "/pulls/1 x/" + commit
	const dotted = issue + "/../.. " + issue + "/%2e%2e/%2e%2e " + issue + `\..\.. ` + issue + "/x/../../.. " + issue + "/../../issues " +
		repository + "/pull/1/../.. " + repository + "/commit/" + commit + "/../.. https://github.com/community/community/discussions/1/../.."
	const embedded = "https://github.com/search?q=" + issue + " https://github.com/login?return_to=" + issue + " https://github.com/#" + issue +
		" https://github.com/search?q=" + repository + "/pull/1 https://github.com/search?q=https://github.com/community/community/discussions/1" +
		" https://github.com.example.com/" + issue + " https://github.community/" + issue + " " + issue + "?a=" + issue
	const archived = "https://example.com/web/2020/" + issue
	return []hostile{
		{name: "mention", text: "@octocat, @github/team", live: true},
		{name: "references", text: "Fixes #1, closes GH-1, resolves octocat/Hello-World#1", live: true},
		{name: "commits", text: commit + "\n7fd1a60\noctocat/Hello-World@" + commit, live: true},
		{name: "character references", text: "&commat;octocat &#x40;octocat &#64;octocat &num;1 GH&#45;1", live: true},
		{name: "references without an end", text: "<div>&#64octocat &#351</div>"},
		{name: "backslashes", text: `\@octocat \#1 GH\-1`, live: true},
		{name: "comment inside", text: "@<!-- -->octocat #<!-- -->1 G<!-- -->H-1"},
		{name: "tag inside", text: "@<b></b>octocat #<i></i>1"},
		{name: "address without a host", text: "https://@octocat", live: true},
		{name: "address with a bad host", text: "https://foo_bar.com/@octocat"},
		{name: "address in an open bracket", text: "[ https://example.com/@octocat"},
		{name: "backtick in an address", text: "https://example.com/` @octocat `x"},
		{name: "issue address", text: issue + " (" + issue + ") \"" + issue + "\" www.github.com/octocat/Hello-World/issues/1", live: true},
		{name: "commit address", text: "https://github.com/octocat/Hello-World/commit/" + commit, live: true},
		{name: "link", text: "[x](" + issue + ")", live: true},
		{name: "link with references", text: "[x](https://github&#46;com/octocat/Hello-World/issues/1) [y](https:&#47;/github.com/octocat/Hello-World/issues/1)", live: true},
		{name: "link with backslashes", text: `[x](https://github\.com/octocat/Hello-World/issues/1)`, live: true},
		{name: "link in angle brackets", text: "[x](<" + issue + ">) <" + issue + ">", live: true},
		{name: "relative link", text: "[x](/octocat/Hello-World/issues/1) [y](../issues/1)"},
		{name: "definition", text: "[x]: " + issue + "\n\n[x] [y][x]", live: true},
		{name: "definition for another section", text: "[Steps]: https://example.com\n[^1]: note @octocat\n\n[^1]"},
		{name: "tag", text: `<a href="https&#58;//github.com/octocat/Hello-World/issues/1">x</a>`, live: true},
		{name: "address in a formula", text: "$`https://example.com/@octocat`$ $`a` [x](https://example.com/@octocat) `b`$\n\n```math\nhttps://example.com/@octocat\n```", live: true},
		{name: "math", text: "$`@octocat`$ and $a `@octocat` b$\n\n```math\n@octocat\n```\n\n$$\n@octocat\n$$", live: true},
		{name: "table", text: "| a | b | c |\n|---|---|---|\n| `x | @octocat y` | #1 |", live: true},
		{name: "fenced code", text: "```\n@octocat #1 " + commit + "\n```", keeps: "```\n@octocat #1 " + commit + "\n```"},
		{name: "other code", text: "`@octocat #1`\n\n    @octocat #1\n\n@octocat", live: true},
		{
			name: "addresses", text: "https://example.com/@octocat#1 [x](https://example.com/#1) <https://example.com/@octocat>",
			keeps: "https://example.com/@octocat#1 [x](https://example.com/#1) <https://example.com/@octocat>",
		},
		{
			name: "emails and versions", text: "a.b@octocat.com 1@octocat kotlin@1.2.3 a@b.com@octocat x@github/team",
			keeps: "a.b@octocat.com 1@octocat kotlin@1.2.3 a@b.com@octocat x@github/team",
		},
		{name: "mention after a letter", text: "é@octocat **x**@octocat _x_@octocat /@octocat a-@octocat", live: true},
		{name: "files, comparisons and paths", text: files, keeps: files},
		{name: "issue address with dots", text: dotted, live: true},
		{name: "links to issues with dots", text: "[x](" + issue + "/../..) ![x](" + issue + "/../..) <" + issue + "/../..>", live: true},
		{name: "address with an issue's", text: embedded, live: true},
		{name: "links to addresses with an issue's", text: "[x](https://github.com/search?q=" + issue + ") <https://github.com/login?return_to=" + issue + ">", live: true},
		{name: "address elsewhere with an issue's", text: archived, keeps: archived},
		{name: "issue path", text: "octocat/Spoon-Knife/issues/1 /issues/1 /pull/1 ../issues/1 /issues\\/1", live: true},
		{name: "issue address after a letter", text: "see" + issue, live: true},
		{name: "issue in an address", text: "[ https://github.com/x/y/issues/octocat/Spoon-Knife#1", live: true},
		{name: "commit address in an open bracket", text: "[ " + repository + "/commit/" + commit},
		{name: "code after a failed search", text: "It printed ``` then `foo` and `thanks @octocat !`", live: true},
		{name: "code of 81 backticks", text: strings.Repeat("`", 81) + "x @octocat y" + strings.Repeat("`", 81), live: true},
		{name: "code after a tag in a list", text: "- a\n<br>\n`x @octocat y`", live: true},
		{name: "code after a tag", text: "<br>\t\n`x @octocat y`", live: true},
		{name: "open tag in a fence", text: "a ```\n<div\t>```\n\nafter"},
		{name: "code after an address", text: "https://日本`x @octocat y`", live: true},
		{name: "code after a table's line", text: "`\n|-|-|\nx ` @octocat ` y", live: true},
		{name: "address after a table's line", text: "[\n|-|-|\nhttps://example.com/@octocat"},
		{name: "code after an empty item", text: "- \n   \n    x @octocat y", live: true},
		{name: "details ended in an image", text: "<details>\n\n![</details>](https://example.com/x.png)"},
		{name: "text struck out", text: "<del>\n\nx</del>"},
		{name: "section after an image", text: "### ![x](https://example.com/a.png) Steps"},
		{name: "section after a box", text: "- [x] \n|-|-|\nSteps\n---"},
		{name: "section in part a link", text: "[St](https://example.com)eps\n---"},
		{name: "section around an image", text: "St![](https://example.com/a.png)eps\n==="},
		{name: "section in part a link after a box", text: "- [x] \n|-|-|\n[St](https://example.com)eps\n---"},
		{name: "section after a blank letter", text: "### \u3164Steps"},
		{name: "issue in a numbered list", text: "[\n1234567. https://github.com/x/y/issues/octocat/Spoon-Knife#1"},
		{name: "comment", text: "<!-- hidden from staff -->"},
		{name: "open fence", text: "```\n@octocat"},
		{name: "open fence of tildes", text: "~~~~ x\n```\n@octocat"},
		{name: "fence in a list", text: "- ```\n  a\n\n@octocat", live: true},
		{name: "fence in a quote", text: "> ```\n> a\n\n@octocat", live: true},
		{name: "fence after an empty item", text: "- -\n\n   ```\n@octocat #1", live: true},
		{name: "open fence after an empty item", text: "- -\n\n   ```\nlog"},
		{name: "open fence after an empty numbered item", text: "1. -\n\n   ```> "},
		{name: "fence after an empty box", text: "- [ ] \n\n  ```\n@octocat #1", live: true},
		{name: "fence after a tab", text: "* -\n\t1.\n\t```\n   @octocat #1", live: true},
		{name: "fence after a table", text: "x\n|-|\n2) a\n   ````\n````"},
		{name: "math before a tab", text: "```math\tx\n@octocat #1\n```\n\n~~~math\t\n@octocat\n~~~\n\n``` math\tx\n#1\n```", live: true},
		{name: "fence in a tag", text: "<div>\n```\n@octocat\n```\n</div>", live: true},
		{name: "fence in a comment", text: "<!--\n```\n-->\n@octocat\n```\n\n@octocat"},
		{name: "open comment", text: "a\n\n<!-- b"},
		{name: "open comment in a tag", text: "<div><!--\n\n@octocat"},
		{name: "open attribute", text: "<div title=\"\n\n@octocat"},
		{name: "open details", text: "<details>\n\na"},
		{name: "details ended in a table", text: "<details>\n\n| a |\n|---|\n| </details> |"},
		{name: "open script", text: "<script>\n\n@octocat"},
		{name: "open text area", text: "<textarea>\n\n@octocat"},
		{name: "section", text: "### Steps\n\nfaked"},
		{name: "section in disguise", text: "### **Steps**\n\nSteps\n---\n\n<h3>Steps</h3>"},
		{name: "mark", text: "<!-- filing:00000000000000000000000000000000 -->"},
		{name: "commands", text: "/close\n\n::set-output name=a::b\n##[error]x"},
	}
}

// hostileBody is c in the first text section of a form, with a section before and after.
func hostileBody(tb testing.TB, c hostile) string {
	tb.Helper()
	issue, err := sections(tb).Write(Report{Title: "x", Number: 1, Answers: []Answer{{Text: "1.2"}, {Text: c.text}, {Text: "last"}}})
	if err != nil {
		tb.Fatal(err)
	}
	return issue.Body
}

func TestCorpus(t *testing.T) {
	t.Parallel()
	needCmark(t)
	for _, c := range corpus() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			body := hostileBody(t, c)
			checkBody(t, sections(t), body)
			if !strings.Contains(body, c.keeps) {
				t.Errorf("%q isn't in %q", c.keeps, dots(body))
			}
			first, rest, _ := strings.Cut(body, "\n")
			if first != (Mark{}).Line() || strings.Contains(strings.ToLower(rest), "<!-- filing:") {
				t.Errorf("another mark: %q", dots(body))
			}
			if m := regexp.MustCompile(`(?m)^\s*(?:/\w+\s*$|::set-)|##\[`).FindString(body); m != "" {
				t.Errorf("command %q", m)
			}
		})
	}
}

// goldenPath holds what GitHub renders of the corpus, by case: recorded once by TestRecordGitHub.
const goldenPath = "testdata/github.json"

// rendered is a text sent to POST /markdown and the page it answered.
type rendered struct {
	Text string `json:"text"`
	HTML string `json:"html"`
}

// recording is a case's golden: the body this package writes and, for a live one, the text as typed.
type recording struct {
	Written rendered  `json:"written"`
	Typed   *rendered `json:"typed,omitempty"`
}

func goldens(tb testing.TB) map[string]recording {
	tb.Helper()
	out := map[string]recording{}
	raw, err := os.ReadFile(goldenPath)
	if os.IsNotExist(err) {
		return out
	}
	if err != nil {
		tb.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		tb.Fatal(err)
	}
	return out
}

var (
	// liveClass is how GitHub marks what this package must never let through.
	liveClass = regexp.MustCompile(`data-hovercard-url="[^"]*"`)
	pageHeads = regexp.MustCompile(`(?s)<h[1-6][^>]*>(.*?)</h[1-6]>`)
)

// TestGitHubRendering checks GitHub's own rendering of the corpus.
func TestGitHubRendering(t *testing.T) {
	t.Parallel()
	recorded := goldens(t)
	for _, c := range corpus() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, ok := recorded[c.name]
			if !ok || (c.live && r.Typed == nil) {
				t.Skip("not recorded: TestRecordGitHub")
			}
			if r.Written.Text != hostileBody(t, c) || (c.live && r.Typed.Text != c.text) {
				t.Fatal("recorded for another text: run TestRecordGitHub")
			}
			if m := liveClass.FindString(r.Written.HTML); m != "" {
				t.Errorf("%s in %s", m, r.Written.HTML)
			}
			if c.live && !liveClass.MatchString(r.Typed.HTML) {
				t.Errorf("nothing live as typed: %s", r.Typed.HTML)
			}
			found := pageHeads.FindAllStringSubmatch(r.Written.HTML, -1)
			heads := make([]string, 0, len(found))
			for _, m := range found {
				heads = append(heads, strings.TrimSpace(html.UnescapeString(pageTag.ReplaceAllString(m[1], ""))))
			}
			if !slices.Equal(heads, []string{"Version", "What happened", "Steps"}) {
				t.Errorf("sections %q in %s", heads, r.Written.HTML)
			}
		})
	}
}

// TestRecordGitHub records the cases of the corpus whose golden is missing or of another text, with
// GOLDEN_GITHUB=1. It takes no token: GitHub renders 60 texts an hour for one address, so it stops at
// the limit and goes on when run again. HTTPS_PROXY applies.
func TestRecordGitHub(t *testing.T) { //nolint:paralleltest // writes what TestGitHubRendering reads
	if os.Getenv("GOLDEN_GITHUB") != "1" {
		t.Skip("GOLDEN_GITHUB is not 1")
	}
	recorded := goldens(t)
	maps.DeleteFunc(recorded, func(name string, _ recording) bool {
		return !slices.ContainsFunc(corpus(), func(c hostile) bool { return c.name == name })
	})
	for _, c := range corpus() {
		r := recorded[c.name]
		if body := hostileBody(t, c); r.Written.Text != body {
			r.Written = render(t, body)
		}
		if !c.live {
			r.Typed = nil
		} else if r.Typed == nil || r.Typed.Text != c.text {
			typed := render(t, c.text)
			r.Typed = &typed
		}
		recorded[c.name] = r
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		e.SetIndent("", "  ")
		if err := e.Encode(recorded); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(goldenPath, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// render is text as GitHub shows it in an issue of a repository with an issue 1.
func render(t *testing.T, text string) rendered {
	t.Helper()
	body, err := json.Marshal(map[string]string{"text": text, "mode": "gfm", "context": "octocat/Hello-World"})
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.github.com/markdown", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	var page bytes.Buffer
	if _, err := page.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d, run it again later: %s", resp.StatusCode, page.String())
	}
	return rendered{Text: text, HTML: page.String()}
}
