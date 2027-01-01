package issueform

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// typed is a member's answers of text.
func typed(texts ...string) []Answer {
	out := make([]Answer, len(texts))
	for i, s := range texts {
		out[i].Text = s
	}
	return out
}

func picked(n ...int) Answer { return Answer{Picked: n} }

// mustParse is the form of elements.
func mustParse(tb testing.TB, elements ...string) *Form {
	tb.Helper()
	f, err := Parse(form(strings.Join(elements, "")))
	if err != nil {
		tb.Fatal(err)
	}
	return f
}

// sectionsOf is body from its first heading on.
func sectionsOf(tb testing.TB, body string) string {
	tb.Helper()
	at := strings.Index(body, "### ")
	if at < 0 {
		tb.Fatalf("no heading in %q", body)
	}
	return body[at:]
}

// TestAsWebForm compares with bodies GitHub's own form wrote, read on 2026-12-22 from public issues:
// forms cut to the elements that differ, free text shortened.
func TestAsWebForm(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		form    *Form
		answers []Answer
		want    string
	}{
		"text, choice, empty answers, empty code": {
			mustParse(t, element("textarea", "label: The problem"), element("markdown", "value: '## Environment'"),
				element("input", "label: 'What version of Home Assistant Core has the issue?'"),
				element("input", "label: 'What was the last working version of Home Assistant Core?'"),
				element("dropdown", "label: 'What type of installation are you running?', options: [Home Assistant OS, Home Assistant Container]"),
				element("textarea", "label: Example YAML snippet, render: yaml"),
				element("textarea", "label: 'Anything in the logs that might be useful for us?', render: txt"),
				element("textarea", "label: Additional information")),
			[]Answer{{Text: "When undertaking a backup.\n\nI believe that this might be incorrect."}, {}, {Text: "core-2026.12.3"}, {}, picked(0)},
			"### The problem\n\nWhen undertaking a backup.\n\nI believe that this might be incorrect.\n\n" +
				"### What version of Home Assistant Core has the issue?\n\ncore-2026.12.3\n\n" +
				"### What was the last working version of Home Assistant Core?\n\n_No response_\n\n" +
				"### What type of installation are you running?\n\nHome Assistant OS\n\n" +
				"### Example YAML snippet\n\n```yaml\n\n```\n\n" +
				"### Anything in the logs that might be useful for us?\n\n```txt\n\n```\n\n" +
				"### Additional information\n\n_No response_",
		},
		"boxes ticked": {
			mustParse(t, element("textarea", "label: Alternative"), element("checkboxes", "label: Validations, options: ["+
				"{label: 'Follow our [Code of Conduct](https://github.com/vitejs/.github/blob/main/CODE_OF_CONDUCT.md)', required: true}, "+
				"{label: 'Read the [docs](https://vite.dev/guide).', required: true}]")),
			[]Answer{{}, picked(0, 1)},
			"### Alternative\n\n_No response_\n\n### Validations\n\n" +
				"- [x] Follow our [Code of Conduct](https://github.com/vitejs/.github/blob/main/CODE_OF_CONDUCT.md)\n" +
				"- [x] Read the [docs](https://vite.dev/guide).",
		},
		"code, box not ticked": {
			mustParse(t, element("textarea", "label: Astro Info, render: block"),
				element("checkboxes", "label: Participation, options: [{label: I am willing to submit a pull request for this issue.}]")),
			typed("Astro                    v7.5.3\nIntegrations             @astrojs/vue"),
			"### Astro Info\n\n```block\nAstro                    v7.5.3\nIntegrations             @astrojs/vue\n```\n\n" +
				"### Participation\n\n- [ ] I am willing to submit a pull request for this issue.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			issue, err := c.form.Write(Report{Title: "x", Answers: c.answers})
			if err != nil {
				t.Fatal(err)
			}
			if got := sectionsOf(t, issue.Body); got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestWrite(t *testing.T) {
	t.Parallel()
	f, err := Parse(report)
	if err != nil {
		t.Fatal(err)
	}
	answers := []Answer{{}, {Text: " 1.2\r\n@x "}, {Text: "\n  @a ```` b\n"}, picked(2, 0), picked(0)}
	issue, err := f.Write(Report{Title: "[Bug] It broke #1", Answers: answers, Mark: Mark{0x4f, 15: 1}, Number: 1042, Reporter: Reporter{Name: "The `Ex`", Username: "ex`am\nple", ID: 5}})
	if err != nil {
		t.Fatal(err)
	}
	if dots(issue.Title) != "[Bug] It broke #·1" {
		t.Errorf("title %q", dots(issue.Title))
	}
	want := `<!-- filing:4f000000000000000000000000000001 -->
_Filed from Discord by ` + "`The Ex` · [`exam ple`](https://discord.com/users/5) · ID `5`" + ` (F-1042)._

### Version

1.2 @·x

### Log

` + "`````shell\n  @a ```` b\n`````" + `

### Since

1.0, No

### Checks

- [x] I searched
- [ ] I read [the guide](https://example.org)

### <!-- footer -->

- [ ] x

### Files

_No response_`
	if dots(issue.Body) != want {
		t.Errorf("body %s", dots(issue.Body))
	}
	_, shown, _ := strings.Cut(strings.Replace(want, "\n\n### <!-- footer -->\n\n- [ ] x", "", 1), "\n\n")
	if dots(issue.Answered) != shown {
		t.Errorf("shown %s", dots(issue.Answered))
	}
	if first, _, _ := strings.Cut(issue.Body, "\n"); first != (Mark{0x4f, 15: 1}).Line() {
		t.Errorf("first line %q", first)
	}
}

// TestHidden: an element whose label is a comment keeps its default, which no member typed.
func TestHidden(t *testing.T) {
	t.Parallel()
	f := mustParse(t, element("input", "label: a"), element("textarea", "label: '<!-- x -->', value: 'ping @o/team'"),
		element("dropdown", "label: '<!-- y -->', default: 1, options: [b, c]"))
	issue, err := f.Write(Report{Title: "x", Answers: []Answer{{}, {Text: "typed"}, picked(0)}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := sectionsOf(t, issue.Body), "### a\n\n_No response_\n\n### <!-- x -->\n\nping @o/team\n\n### <!-- y -->\n\nc"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// boxes is a group of required boxes of these lengths, as they are confirmed: with a bullet and a line end.
func boxes(label string, lengths ...int) string {
	options := make([]string, len(lengths))
	for i, n := range lengths {
		options[i] = "{label: " + strings.Repeat("a", n-len([]rune("• \n"))) + ", required: true}"
	}
	return element("checkboxes", "label: "+label+", options: ["+strings.Join(options, ", ")+"]")
}

// TestConfirmed: groups of required boxes only are confirmed in the form's order while they fit, whatever is
// answered; the others are asked.
func TestConfirmed(t *testing.T) {
	t.Parallel()
	mixed := element("checkboxes", "label: m, options: [{label: a, required: true}, {label: b}]")
	hidden := element("checkboxes", "label: '<!-- h -->', options: [{label: a, required: true}]")
	for _, tt := range []struct {
		name     string
		elements []string
		asked    string // the labels of those that are
	}{
		{"all required", []string{boxes("a", 10, 20)}, ""},
		{"one not required", []string{mixed}, "m"},
		{"hidden", []string{hidden}, ""},
		{"1500", []string{boxes("a", 1000, 500)}, ""},
		{"1501", []string{boxes("a", 1000, 501)}, "a"},
		{"two, 1500", []string{boxes("a", 1000), boxes("b", 500)}, ""},
		{"two, the second over", []string{boxes("a", 1000), boxes("b", 501)}, "b"},
		{"two, the first over", []string{boxes("a", 1501), mixed, boxes("b", 500)}, "am"},
	} {
		f := mustParse(t, append(tt.elements, element("input", "label: text"))...)
		asked := ""
		for i := range f.Elements {
			e := &f.Elements[i]
			if e.Type == Checkboxes && e.Asked() {
				asked += e.Label
			}
			if e.Hidden() && e.Confirmed {
				t.Errorf("%s: confirms what the form hides", tt.name)
			}
		}
		if asked != tt.asked {
			t.Errorf("%s: asks %q, want %q", tt.name, asked, tt.asked)
		}
		if n := length(f.Confirms()); n > maxConfirmed {
			t.Errorf("%s: %d to confirm", tt.name, n)
		}
		pages, err := f.Pages("https://example.org")
		if err != nil {
			t.Fatal(err)
		}
		paged := ""
		for _, page := range pages {
			for _, part := range page {
				if part.Kind == Boxes {
					paged += f.Elements[part.Element].Label
				}
			}
		}
		if paged != tt.asked {
			t.Errorf("%s: the pages have %q, want %q", tt.name, paged, tt.asked)
		}
	}
}

// TestConfirmedTicked: a confirmed group is written ticked, whatever was answered before, and not shown twice.
func TestConfirmedTicked(t *testing.T) {
	t.Parallel()
	f := mustParse(t, element("input", "label: a"),
		element("checkboxes", "label: b, options: [{label: \"I *read* the\\n guide\", required: true}, {label: I searched, required: true}]"))
	if got, want := f.Confirms(), "• I *read* the guide\n• I searched"; got != want {
		t.Errorf("confirms %q, want %q", got, want)
	}
	for _, answers := range [][]Answer{nil, {{Text: "x"}, picked()}, {{Text: "x"}, picked(1)}} {
		if got := f.Missing("x", answers); len(got) != 0 {
			t.Errorf("%v: %v missing", answers, got)
		}
		issue, err := f.Write(Report{Title: "x", Answers: answers})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(issue.Body, "- [x] ") != 2 || strings.Contains(issue.Answered, "### b") || !strings.Contains(issue.Answered, "### a") {
			t.Errorf("%v: %q, shown %q", answers, issue.Body, issue.Answered)
		}
	}
}

// TestBlank: an optional answer that shows nothing is none.
func TestBlank(t *testing.T) {
	t.Parallel()
	f := mustParse(t, element("textarea", "label: a"))
	issue, err := f.Write(Report{Title: "x", Answers: typed("\u3164\n\u2800")})
	if err != nil {
		t.Fatal(err)
	}
	if got := sectionsOf(t, issue.Body); got != "### a\n\n_No response_" {
		t.Errorf("got %q", got)
	}
}

func TestReporter(t *testing.T) {
	t.Parallel()
	f := sections(t)
	for name, want := range map[string]string{
		"":                       "_Filed from Discord (F-1)._",
		"``":                     "_Filed from Discord (F-1)._",
		"www.example.com @x #1":  "_Filed from Discord by [`www.example.com @x #1`](https://discord.com/users/7) · ID `7` (F-1)._",
		"a\n### Steps\n/close":   "_Filed from Discord by [`a ###· Steps /close`](https://discord.com/users/7) · ID `7` (F-1)._",
		"` <!-- filing:0 --> \\": "_Filed from Discord by [`<·!-- filing:0 --> \\`](https://discord.com/users/7) · ID `7` (F-1)._",
	} {
		issue, err := f.Write(Report{Title: "x", Number: 1, Reporter: Reporter{Name: name, Username: name, ID: 7}})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Split(issue.Body, "\n")[1]; dots(got) != want {
			t.Errorf("%q: %q", name, dots(got))
		}
	}
}

// TestRunsOn: a body whose parts read otherwise together than alone is written flat, code too.
func TestRunsOn(t *testing.T) {
	t.Parallel()
	// The form's own label leaves a comment open, so what follows it is no code to GitHub.
	f := mustParse(t, element("input", "label: a"), element("textarea", "label: '<!-- x -->', value: '<!--'"), element("textarea", "label: b"))
	issue, err := f.Write(Report{Title: "x", Answers: typed("`@a`", "", "```\n@b\n```")})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dots(sectionsOf(t, issue.Body)), "### a\n\n`@·a`\n\n### <!-- x -->\n\n<!--\n\n### b\n\n·```\n@·b\n·```"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRenderedMath(t *testing.T) {
	t.Parallel()
	f := mustParse(t, element("textarea", "label: a, render: math"))
	issue, err := f.Write(Report{Title: "x", Answers: typed("@a #1")})
	if err != nil {
		t.Fatal(err)
	}
	if got := dots(sectionsOf(t, issue.Body)); got != "### a\n\n```math\n@·a #·1\n```" {
		t.Errorf("got %q", got)
	}
}

func TestMissing(t *testing.T) {
	t.Parallel()
	f := mustParse(t,
		"  - {type: input, attributes: {label: a}, validations: {required: true}}\n",
		"  - {type: dropdown, attributes: {label: b, options: [x, y]}, validations: {required: true}}\n",
		element("dropdown", "label: c, options: [x, y]"),
		element("dropdown", "label: d, options: [x, y], multiple: true"),
		element("checkboxes", "label: e, options: [{label: x, required: true}, {label: y}]"),
		"  - {type: input, attributes: {label: '<!-- f -->'}, validations: {required: true}}\n",
		element("textarea", "label: g"))
	f.Title = "[Bug] "
	complete := []Answer{{Text: "x"}, picked(1), {}, picked(1, 0), picked(0)}
	with := func(i int, a Answer) []Answer {
		out := slices.Clone(append(slices.Clone(complete), Answer{}, Answer{}))
		out[i] = a
		return out
	}
	for name, c := range map[string]struct {
		title   string
		answers []Answer
		want    []int
	}{
		"complete":               {"[Bug] x", complete, nil},
		"nothing":                {"", nil, []int{TitleField, 0, 1, 4}},
		"the prefix alone":       {"[Bug]", complete, []int{TitleField}},
		"the prefix and a blank": {"[Bug] \u3164", complete, []int{TitleField}},
		"blank letters":          {"\u3164\u2800", with(0, Answer{Text: "\uffa0 \u115f\ufe0f\u200d"}), []int{TitleField, 0}},
		"a title too long":       {strings.Repeat("x", 257), complete, []int{TitleField}},
		"nothing visible":        {"\u200b", with(0, Answer{Text: " \u200b\u202e\n"}), []int{TitleField, 0}},
		"two of one":             {"x", with(2, picked(0, 1)), []int{2}},
		"one twice":              {"x", with(3, picked(1, 1)), []int{3}},
		"no such option":         {"x", with(3, picked(2)), []int{3}},
		"no option":              {"x", with(1, picked(-1)), []int{1}},
		"another box":            {"x", with(4, picked(1)), []int{4}},
		"a text too long":        {"x", with(6, Answer{Text: strings.Repeat("x", 4001)}), []int{6}},
		"one that isn't asked":   {"x", with(5, picked(9)), nil},
	} {
		if got := f.Missing(c.title, c.answers); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
		if _, err := f.Write(Report{Title: c.title, Answers: c.answers}); errors.Is(err, ErrMissing) != (c.want != nil) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTooLong(t *testing.T) {
	t.Parallel()
	f := sections(t)
	if _, err := f.Write(Report{Title: strings.Repeat("#1", 128)}); !errors.Is(err, ErrTitleTooLong) {
		t.Errorf("title: %v", err)
	}
	long := mustParse(t, strings.Repeat(element("textarea", "label: a"), 17))
	texts := make([]string, 17)
	for i := range texts {
		texts[i] = strings.Repeat("x", maxText)
	}
	if _, err := long.Write(Report{Title: "x", Answers: typed(texts...)}); !errors.Is(err, ErrBodyTooLong) {
		t.Errorf("body: %v", err)
	}
	if _, err := long.Write(Report{Title: "x", Answers: typed(texts[:16]...)}); err != nil {
		t.Errorf("body that fits: %v", err)
	}
	// It counts as it is written: 64,000 characters typed.
	for i := range texts {
		texts[i] = strings.Repeat("#1", maxText/2)
	}
	if _, err := long.Write(Report{Title: "x", Answers: typed(texts[:16]...)}); !errors.Is(err, ErrBodyTooLong) {
		t.Errorf("body with gaps: %v", err)
	}
}

func TestExcerpt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		body  string
		limit int
		want  string
		more  bool
	}{
		{"abc", 3, "abc", false},
		{"abcd", 3, "abc", true},
		{"a😀b", 2, "a", true},
		{"a😀b", 3, "a😀", true},
		{"", 3, "", false},
		{"a\n```\nbcdefgh\n```", 12, "a\n```\nbc\n```", true},
		{"````go\n```\nbcdefgh\n````", 18, "````go\n```\nbc\n````", true},
		{"~~~\nabcdefgh\n~~~", 10, "~~~\nab\n~~~", true},
		{"```\na\n```\nbcdefgh", 12, "```\na\n```\nbc", true}, // closed before the cut
		{"```a``` bcdefgh", 9, "```a``` b", true},             // code in a line
		{"abcd\n````````", 9, "abcd", true},                   // no room to close it
	} {
		if got, more := Excerpt(c.body, c.limit); got != c.want || more != c.more {
			t.Errorf("Excerpt(%q, %d) = %q, %t", c.body, c.limit, got, more)
		}
	}
}
