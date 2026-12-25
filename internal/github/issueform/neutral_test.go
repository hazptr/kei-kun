package issueform

import (
	"math/rand/v2"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// dots shows gaps in a test's text.
func dots(s string) string { return strings.ReplaceAll(s, gap, "·") }

// sections is a form of three text sections: what a member types stands between two others.
func sections(tb testing.TB) *Form {
	tb.Helper()
	f, err := Parse(form(element("input", "label: Version") + element("textarea", "label: What happened") +
		element("textarea", "label: Steps")))
	if err != nil {
		tb.Fatal(err)
	}
	return f
}

func TestAnswer(t *testing.T) {
	t.Parallel()
	const hash = "7fd1a60b01f91b314f59955a4e4d4e80d8edf11d"
	for _, c := range []struct{ name, in, want string }{
		{"mention", "@octocat (@o/team) a@b.com x@1.2 _@a é@a", "@·octocat (@·o/team) a@b.com x@1.2 _@·a é@·a"},
		{"at alone", "a @ b @", "a @ b @"},
		{"references", "Fixes #1, o/r#2, GH-3, gh-4", "Fixes #·1, o/r#·2, GH-·3, gh-·4"},
		{"addresses in part", `o/r/issues/1 ../PULL/2 /discussions\/3 x/issues/a1 /pulls/1`, `o/r/issues/·1 ../PULL/·2 /discussions\/·3 x/issues/a1 /pulls/1`},
		{"escapes", `\@octocat \#1 GH\-1 @\_x`, `\@·octocat \#·1 GH\-·1 @·\_x`},
		{"commit", hash + " o/r@abcdef1 abcdef", "7fd1a6·0b01f9·1b314f·59955a·4e4d4e·80d8ed·f11d o/r@abcdef·1 abcdef"},
		{"commit in a path", "x/" + hash + " [a https://github.com/o/r/commit/abcdef1#abcdef1", "x/" + hash + " [a https://github.com/o/r/com%6Dit/abcdef1#abcdef·1"},
		{"longer than a commit", strings.Repeat("a1", 32), strings.Repeat("a1", 32)},
		{"character references", "&commat;octocat &num;1 &#64;x &#x40;x &amp a & b", "&·commat;octocat &·num;1 &·#·64;x &·#·x40;x &·amp a & b"},
		{"comment inside", "@<!-- -->octocat #<b></b>1", "@<·!-- -->octocat #<·b><·/b>1"},

		{"fenced code", "```\n@octocat " + hash + "\n<b>\n```", "```\n@octocat " + hash + "\n<b>\n```"},
		{"other code", "`@octocat #1 <b>` $`@a`$\n\n    #1 @x", "`@·octocat #·1 <·b>` $·`@·a`$\n\n    #·1 @·x"},
		{"math block", "```math\n@a https://e.com/@a\n```\n~~~ MATH x\n@a <b>\n~~~", "```math\n@·a https://e.com/@·a\n```\n~~~ MATH x\n@·a <b>\n~~~"},
		{"backtick or pipe in an address", "https://e.com/`@x https://e.com/|@x", "https://e.com/`@·x https://e.com/|@·x"},

		{"address", "https://e.com/@a#1 (http://e.com:80/@a). www.e.com/@a", "https://e.com/@a#1 (http://e.com:80/@a). www.e.com/@a"},
		{"no host", "https://@octocat https://x_y.com/@a https://localhost/@a", "https://@·octocat https://x_y.com/@·a https://localhost/@·a"},
		{"address with a user", "https://a@e.com/", "https://a@e.com/"},
		{"address after an open bracket", "[ https://e.com/@a", "[ https://e.com/@·a"},
		{"issue after an open bracket", "[a https://github.com/x/y/issues/o/r#1]", "[a https://github.com/x/y/iss%75es/o/r#·1]"},
		{"address after closed brackets", "[12:00] [INFO] https://e.com/@a\n[a](https://e.com) https://e.com/@a", "[12:00] [INFO] https://e.com/@a\n[a](https://e.com) https://e.com/@a"},
		{"address in another block", "[\n\nhttps://e.com/@a", "[\n\nhttps://e.com/@a"},
		{"issue address", "https://github.com/o/r/issues/1#issuecomment-2", "https://github.com/o/r/iss%75es/1#issuecomment-2"},
		{"pull request", "(http://WWW.GitHub.com//o/./r/pull/1?a=b).", "(https://github.com/o/r/pu%6Cl/1?a=b)."},
		{"quoted", `"https://github.com/o/r/issues/1"`, `"https://github.com/o/r/iss%75es/1"`},
		{
			"other references", "https://github.com/o/r/commit/abc https://github.com/orgs/o/discussions/1",
			"https://github.com/o/r/com%6Dit/abc https://github.com/orgs/o/discu%73sions/1",
		},
		{
			"other pages of GitHub", "https://github.com/o/r/issues https://github.com/o/r/blob/main/a.go#L1 https://github.com/o/r/compare/a...b https://github.com/o/r/tree/main",
			"https://github.com/o/r/issues https://github.com/o/r/blob/main/a.go#L1 https://github.com/o/r/compare/a...b https://github.com/o/r/tree/main",
		},
		{"dots in an issue address", "https://github.com/o/r/issues/1/../.. https://github.com/o/r/x/../y", "https://github.com/o/r/iss%75es/1/../.. https://github.com/o/r/x/../y"},
		{
			"issue address in another", "https://github.com/login?to=https://github.com/o/r/issues/1 https://e.com/https://github.com/o/r/issues/1",
			"https://github.com/login?to=https://github.com/o/r/issues/·1 https://e.com/https://github.com/o/r/issues/1",
		},
		{"issue address in one that ended early", "https://github.com/a]https://e.com/https://github.com/o/r/issues/1", "https://github.com/a]https://e.com/https://github.com/o/r/issues/·1"},
		{"written before", "https://github.com/o/r/iss%75es/1", "https://github.com/o/r/iss%75es/1"},
		{"entities in an address", "https://github&#46;com/o/r/issues/1", "https://github.com/o/r/iss%75es/1"},

		{"link", "[a](https://e.com/@a) ![b](<https://e.com/b.png>)", "[a](https://e.com/@a) ![b](<https://e.com/b.png>)"},
		{
			"link to an issue", `[a](https://github&#46;com/o/r/issues/1) [b](https://github\.com/o/r/issues/1 "t") [c](https:\\github.com/o/r/issues/1)`,
			`[a](https://github.com/o/r/iss%75es/1) [b](https://github.com/o/r/iss%75es/1 "t") [c](https://github.com/o/r/iss%75es/1)`,
		},
		{"link by a user or port", "[a](https://x@github.com:443/o/r/issues/1)", "[a](https://github.com/o/r/iss%75es/1)"},
		{"encoded host", "[a](https://%67ithub.com/o/r/%69ssues/1)", "[a](https://github.com/o/r/iss%75es/1)"},
		{"wide host", "[a](https://ｇithub.com/o/r/issues/1)", "[a](https://github.com/o/r/iss%75es/1)"},
		{"link elsewhere", "[a](/o/r/issues/1) [b](javascript:x) [c](mailto:a@b.c)", "[a]·(/o/r/issues/·1) [b]·(javascript:x) [c]·(mailto:a@b.c)"},
		{"link that may end early", "[a](https://e.com/|@a) [b](https://e.com/`@a)", "[a]·(https://e.com/|@·a) [b]·(https://e.com/`@·a)"},
		{"autolink that may end early", "<https://e.com/|@a>", "<·https://e.com/|@·a>"},
		{"autolink", "<https://e.com/@a> <https://github.com/o/r/issues/1> <a@b.com>", "<https://e.com/@a> <https://github.com/o/r/iss%75es/1> <·a@b.com>"},
		{"definition", "[a]: https://github.com/o/r/issues/1\n\n[a][b] [^1]\n\n[^1]: x", "[a]·: https://github.com/o/r/iss%75es/1\n\n[a][b] [^1]\n\n[^1]·: x"},
		{"brackets and a definition", "[a]: https://e.com/@a", "[a]·: https://e.com/@a"},
		{"log line", "[INFO]: started", "[INFO]·: started"},

		{"open fence", "```sh\n@a", "```sh\n@a\n```"},
		{"open fence of tildes", "~~~~\n```\na", "~~~~\n```\na\n~~~~"},
		{"fence in a list", "- ```\n  @a\n\n@b", "- ```\n  @a\n\n@·b"},
		{"empty items", "-\n1. - [ ] \n> *\n```\n-\n```\n- - -", "- ·\n1. - [ ]  ·\n> * ·\n```\n-\n```\n- - -"},
		{"tabs before text", "-\ta\tb\n\t@a\n```\n\ta\n```", "-   a\tb\n    @·a\n```\n\ta\n```"},
		{"indented fence", "  ```\n  a\n  ```", "```\n  a\n  ```"},
		{"open comment", "a\n\n<!-- b\n@c", "a\n\n<·!-- b\n@·c"},
		{"open comment, then a fence", "<!--\n```\n@c", "<·!--\n```\n@c\n```"},
		{"comment", "<!-- #1 @a -->\nb", "<·!-- #·1 @·a -->\nb"},
		{"other declarations", "<?php\n\n<!DOCTYPE x\n\n<![CDATA[ x", "<·?php\n\n<·!DOCTYPE x\n\n<·![CDATA[ x"},
		{"tags", "<details open>\n@a</details> List<String> <h3>Steps</h3>", "<·details open>\n@·a<·/details> List<·String> <·h3>Steps<·/h3>"},
		{"tag with an issue", `<a href="https://github.com/o/r/issues/1">x</a>`, `<·a href="https://github.com/o/r/iss%75es/1%22%3Ex<·/a>`},

		{"section", "x # Steps\n### what HAPPENED", "x #· Steps\n###· what HAPPENED"},
		{"section in code", "```\n#\u00a0Steps\n```", "```\n#·\u00a0Steps\n```"},
		{"section in disguise", "### **Steps**\nSteps\n---\n> St`eps`\n> ===", "###· **Steps**\nSteps\n·---\n> St`eps`\n> ·==="},
		{"section after an image", "### ![x](https://e.com/a.png) Steps\n### ![Steps](https://e.com/a.png)", "###· ![x](https://e.com/a.png) Steps\n###· ![Steps](https://e.com/a.png)"},
		{"section in part a link", "[St](https://e.com)eps\n---\n\n### \u3164Steps", "[St](https://e.com)eps\n·---\n\n###· \u3164Steps"},
		{"own heading", "## Notes", "## Notes"},
		{"mark", "`<!-- filing:00 -->`", "`<·!-- filing:00 -->`"},
		{
			"commands", "/close\n/usr/bin/x\n```\n  /assign me\n::set-output name=a::b\n::std::string\n##[group]x\n```",
			"/·close\n/usr/bin/x\n```\n  /·assign me\n:·:set-output name=a::b\n::std::string\n##·[group]x\n```",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			n := newNeutraliser(sections(t))
			got := n.answer(clean(c.in))
			if dots(got) != c.want {
				t.Errorf("got  %q\nwant %q", dots(got), c.want)
			}
			if again := n.answer(got); again != got {
				t.Errorf("not stable: %q", dots(again))
			}
		})
	}
}

func TestClean(t *testing.T) {
	t.Parallel()
	in := "a\r\nb\rc\u2028/close\u0085 \u200b\t\nd\x00\x1b[31m\u202ee\u200b\ufefff\U000E0041\tg\xff"
	if got, want := clean(in), "a\nb\nc\n/close\n\nd[31mef\tg\uFFFD"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTitle(t *testing.T) {
	t.Parallel()
	n := newNeutraliser(sections(t))
	for in, want := range map[string]string{
		" [Bug] a\nb ":                         "[Bug] a b",
		"/close #1 @a &#64;b `@c`":             "/·close #·1 @·a &·#·64;b `@·c`",
		"[Bug] https://e.com/@a [x](/y) <b>":   "[Bug] https://e.com/@a [x](/y) <b>",
		"see https://github.com/o/r/issues/1.": "see https://github.com/o/r/iss%75es/1.",
		"o/r/issues/1":                         "o/r/issues/·1",
		"# Steps":                              "#· Steps",
	} {
		if got := dots(n.title(in)); got != want {
			t.Errorf("title(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestFlat: text with all structure broken is a run of paragraphs, whatever it was.
func TestFlat(t *testing.T) {
	t.Parallel()
	needCmark(t)
	n := newNeutraliser(sections(t))
	for _, in := range []string{
		"```\n@a", "~~~\n#1", "<!-- a", "<details>", "### **Steps**", "Steps\n===", "> Steps\n> - \n", "[a]: https://github.com/o/r/issues/1\n\n[a]",
		"[a](https://github.com/o/r/issues/1) www.github.com/o/r/issues/1 <https://github.com/o/r/issues/1>",
	} {
		s := n.flat(in)
		if page := checkRendered(t, s); regexp.MustCompile(`<(?:h\d|pre|a )`).MatchString(page) {
			t.Errorf("%q: %s", dots(s), page)
		}
	}
}

// cpuTime is what the process has used so far: unlike the clock it stands still while other processes run.
func cpuTime(tb testing.TB) time.Duration {
	tb.Helper()
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		tb.Fatal(err)
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// TestHostileSize: the longest answers take no more than a moment, whatever they are made of.
func TestHostileSize(t *testing.T) { //nolint:paralleltest // it measures the whole process, and would slow TestHostileText, which measures time
	f, err := Parse(form(strings.Repeat(element("textarea", "label: Steps"), MaxElements)))
	if err != nil {
		t.Fatal(err)
	}
	for _, unit := range []string{
		"[", "![", "]", "[a](", "[a](b)", "[a https://e.com/", "<", "<b>", "</b>", "<!--", "<!-- ", "<?", "<a href=\"", "`", "` ``", "*a_", "**", "~", "> ", "- ", "1. ", "&", "&#",
		"$`a`$", "|", "|-", "a|b\n-|-\n", "#", "# ", "# Steps\n", "@", "a1", "https://", "https://github.com/", "https://e.com/;", "www.", "&a;", "(", "\\", "```\n", "~~~\n````\n",
		"<!--\n```\n", "[a]:", "[a]: b\n", "/a\n", "\t", "<details>\n\n", "Steps\n-\n", "é",
	} {
		text := strings.Repeat(unit, maxText/length(unit))
		answers := make([]Answer, 4) // an answer is bounded, so more take longer by their number
		for i := range answers {
			answers[i].Text = text
		}
		start := cpuTime(t)
		_, _ = f.Write(Report{Title: "a", Answers: answers}) // some are too long with their gaps
		took := cpuTime(t) - start
		t.Logf("%q %s", unit, took)
		if took > 10*time.Second {
			t.Errorf("%q took %s", unit, took)
		}
	}
}

func FuzzWrite(f *testing.F) {
	needCmark(f)
	for _, c := range corpus() {
		f.Add(c.text, "a")
		f.Add(c.text, c.text)
	}
	form := sections(f)
	f.Fuzz(func(t *testing.T, a, b string) {
		if len(a)+len(b) > 2000 {
			t.Skip()
		}
		issue, err := form.Write(Report{Title: "x", Answers: []Answer{{Text: a}, {Text: a}, {Text: b}}})
		if err != nil {
			t.Fatal(err)
		}
		checkBody(t, form, issue.Body)
		n := newNeutraliser(form)
		if name := n.name(a); strings.ContainsAny(name, "`\n") {
			t.Errorf("name %q", name)
		}
	})
}

// mixtures is how many TestMixtures writes, unless KEIKUN_TEST_MIXTURES has another number.
const mixtures = 3000

// TestMixtures: pieces of markup in random order, which a fuzzer seldom gets to by itself.
func TestMixtures(t *testing.T) {
	t.Parallel()
	needCmark(t)
	count := mixtures
	if s := os.Getenv("KEIKUN_TEST_MIXTURES"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			t.Fatal(err)
		}
		count = n
	}
	pieces := []string{
		"\n", "\n", "\n\n", "\n\n", "\t\n", "\n  ", "\n   ", "\n    ", "\n        ", " ", " ", "  ", "    ", "\t", "> ", "- ", "+ ", "* ", "1. ", "2) ", "0. ", "1234567. ", "- \n   \n    ",
		"a", "x y", "é", "日本", "。", "\u00a0", "\u200d", "\u3000", "\\", ":---:", "- [ ] ", "- [x] ", "\n|-|-|\n",
		"`", "``", "```", "````", "```\n", "~~~\n", "```math\n", "$", "$$", "$`", "`$", "$`a` ", " `b`$", "`x @octocat y`", "`x @octocat`", "` #1 `", "``a ` b``", "`\n|-|-|\n",
		"|", "|-|-|\n", "|a|b|\n", "\\|", "| `x \\| @octocat` |\n", "x|", "\n|", "https://e.com/|@octocat|", "<https://e.com/|@octocat>", "https://e.com/`@octocat",
		"<!--", "-->", "--", "<!-- a -->", "<details>", "</details>", "<b>", "</b>", "<pre>", "</pre>", "<p>", "</p>", "<code>", "</code>", "<table>", "</table>", "<td>", "<li>", "</li>", "<del>", "</del>", "<sub>", "<ruby>", "<ul>",
		"<a href=\"", "<a href=\"https://e.com\">", "</a>", "\">", "<div ", "<div\t>", "<div>", "</div>", ">", "<br>", "<br>\t\n", "<br >\n", "<script>", "<?", "?>", "<![CDATA[", "]]>", "<!X", "![</details>](https://e.com/x)",
		"@octocat", "#1", "GH-1", "&commat;octocat", "&#64;", "7fd1a60b01", "\\@", "x@y.zz", "mailto:a@octocat.com", "o/r", "/issues/1", "/pull/2", "/discussions\\/3",
		"https://", "e.com/", "https://e.com/@octocat", "www.e.com/#1", "http://a_b.c/@octocat", "https://日本", "https://github.com/o/r/issues/1", "https://github.com/o/r/issues/o/r#1", "github.com/o/r/pull/2", "<https://e.com/@octocat>",
		"[", "[a", "[INFO] ", "](", "](https://e.com)", "](https://e.com/@octocat)", "](https://github.com/o/r/issues/1)", ")", "]", "]: ", "[a]", "[^1]", "[^1]: ", "[^1]: a\n\n", "![", "(", "*", "**", "_", "~~", "~", "\"", "'", ";",
		"- -\n\n   ", "math\t", "/../..", "https://github.com/search?q=", "search?q=", "[St](https://e.com)", "![](https://e.com/a.png)", "St", "eps",
		"### Steps", "**Steps**", "Steps", "Steps\n---\n", "---\n", "===\n", "# ", "#", "![x](https://e.com/a.png)", "/close\n", "<!-- filing:",
	}
	// blocks are what decides where a fence is, which the pieces above seldom put together.
	blocks := []string{
		"- ", "- ", "-\n", "1. ", "1.\n", "> ", "> ", ">\n", ">", "* ", "+\n", "2)\n", "- [ ] ", "\n", "\n", "\n\n", " ", "  ", "   ", "    ", "\t", "  \n",
		"```", "```\n", "````\n", "~~~\n", "```math\t\n", "```\n@octocat #1\n", "```\n  @octocat\n", "@octocat\n", "log\n", "a", "\\", "|-|\n", "<div>\n",
		"Steps\n", "---\n", "# ", "[St](https://e.com)eps\n",
	}
	f := sections(t)
	const parts = 8 // at a time
	for part := range parts {
		t.Run(strconv.Itoa(part), func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(1, uint64(part))) // the same mixtures every time
			for i := range count / parts {
				from := [][]string{pieces, blocks}[i%2]
				var answers [3]Answer
				for i := range answers {
					for range random.IntN(14) {
						answers[i].Text += from[random.IntN(len(from))]
					}
				}
				issue, err := f.Write(Report{Title: "x", Answers: answers[:]})
				if err != nil {
					t.Fatal(err)
				}
				checkBody(t, f, issue.Body)
				if t.Failed() {
					t.Fatalf("answers %+q", []string{answers[0].Text, answers[1].Text, answers[2].Text})
				}
			}
		})
	}
}
