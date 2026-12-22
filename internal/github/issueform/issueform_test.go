package issueform

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const report = `
name: Report
description: Something broke
title: "[Bug] "
labels: [bug, "needs triage"]
assignees: octocat, hubot
type: Bug
body:
  - type: markdown
    attributes:
      value: Thanks!
  - type: input
    id: version
    attributes: {label: Version, description: Settings → About, placeholder: "1.2"}
    validations: {required: true}
  - type: textarea
    attributes: {label: Log, render: shell, value: "a\nb"}
  - type: dropdown
    attributes: {label: Since, multiple: true, default: 1, options: [1.0, yes, No]}
  - type: checkboxes
    attributes:
      label: Checks
      options:
        - {label: I searched, required: true}
        - label: I read [the guide](https://example.org)
  - type: checkboxes
    attributes:
      label: <!-- footer -->
      options: [{label: x}]
  - type: upload
    attributes: {label: Files}
`

func TestParse(t *testing.T) {
	t.Parallel()
	f, err := Parse(report)
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "Report" || f.Description != "Something broke" || f.Title != "[Bug] " || f.IssueType != "Bug" ||
		!reflect.DeepEqual(f.Labels, []string{"bug", "needs triage"}) || !reflect.DeepEqual(f.Assignees, []string{"octocat", "hubot"}) {
		t.Errorf("form %+v", f)
	}
	want := []Element{
		{Type: Markdown, Value: "Thanks!", Default: -1},
		{Type: Input, ID: "version", Label: "Version", Description: "Settings → About", Placeholder: "1.2", Default: -1, Required: true},
		{Type: Textarea, Label: "Log", Render: "shell", Value: "a\nb", Default: -1},
		{Type: Dropdown, Label: "Since", Multiple: true, Default: 1, Options: []Option{{Label: "1.0"}, {Label: "yes"}, {Label: "No"}}},
		{Type: Checkboxes, Label: "Checks", Default: -1, Options: []Option{
			{Label: "I searched", Required: true}, {Label: "I read [the guide](https://example.org)"},
		}},
		{Type: Checkboxes, Label: "<!-- footer -->", Default: -1, Options: []Option{{Label: "x"}}},
		{Type: Upload, Label: "Files", Default: -1},
	}
	if !reflect.DeepEqual(f.Elements, want) {
		t.Errorf("elements\n%+v, want\n%+v", f.Elements, want)
	}
	pages, err := f.Pages("https://example.org/form")
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, p := range pages {
		for _, part := range p {
			got += fmt.Sprintf("%d:%d ", part.Kind, part.Element)
		}
		got += "| "
	}
	// title, markdown, version, log, since | the numbered option, its group; the footer and the
	// upload aren't asked.
	if want := "1:-1 0:0 2:1 3:2 4:3 | 0:4 6:4 | "; got != want {
		t.Errorf("pages %s, want %s", got, want)
	}
	if text := pages[1][0].Text; text != "2. I read [the guide](https://example.org)" {
		t.Errorf("numbered option %q", text)
	}
}

func form(body string) string { return "name: N\nbody:\n" + body }

func element(kind, attributes string) string {
	return "  - type: " + kind + "\n    attributes: {" + attributes + "}\n"
}

func TestProblems(t *testing.T) {
	t.Parallel()
	input := element("input", "label: x")
	long := strings.Repeat("o", 500)
	bomb := "a: &a [x,x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]\n" +
		"d: [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]\n" + form(input)
	for name, c := range map[string]struct {
		src  string
		want Problem
	}{
		"empty":            {"", Problem{Kind: Invalid}},
		"not YAML":         {"name: [", Problem{Kind: Invalid}},
		"a list":           {"- 1", Problem{Kind: Invalid}},
		"no name":          {"body:\n" + input, Problem{Kind: Invalid}},
		"no fields":        {form(element("markdown", "value: x")), Problem{Kind: Invalid}},
		"no body":          {"name: x", Problem{Kind: Invalid}},
		"no label":         {form(element("input", "")), Problem{Kind: Invalid}},
		"no options":       {form(element("dropdown", "label: x")), Problem{Kind: Invalid}},
		"empty option":     {form(element("dropdown", "label: x, options: ['']")), Problem{Kind: Invalid}},
		"alias bomb":       {bomb, Problem{Kind: Invalid}},
		"recursive alias":  {"name: x\nbody: &b [*b]\n", Problem{Kind: Invalid}},
		"unknown type":     {form(element("slider", "label: x")), Problem{Kind: UnknownType, Name: "slider"}},
		"required upload":  {form(input + "  - type: upload\n    attributes: {label: Log}\n    validations: {required: true}\n"), Problem{RequiredUpload, "Log"}},
		"too many":         {form(strings.Repeat(input, MaxElements+1)), Problem{Kind: TooManyElements}},
		"options too long": {form(element("checkboxes", "label: Big, options: ["+strings.Repeat("{label: "+long+"},", 9)+"]")), Problem{OptionsTooLong, "Big"}},
		"too many pages": {
			form(strings.Repeat(element("textarea", "label: x, description: "+strings.Repeat("d", 3990)), 11)), Problem{Kind: TooManyPages},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, err := Parse(c.src)
			if err == nil {
				_, err = f.Pages("u")
			}
			if p, ok := errors.AsType[*Problem](err); !ok || *p != c.want {
				t.Errorf("got %v, want %v", err, &c.want)
			}
		})
	}
}

// FuzzPages: whatever the file, a form that can be offered stays in Discord's limits, asks every
// element once and in order, and cuts no option.
func FuzzPages(f *testing.F) {
	f.Add(report)
	f.Add(form(strings.Repeat(element("dropdown", "label: "+strings.Repeat("ü", 60)+", options: [a, "+strings.Repeat("b", 101)+"]"), 12)))
	f.Add(form(element("checkboxes", "label: x, description: "+strings.Repeat("😀 ", 1500)+", options: ["+strings.Repeat("{label: https://example.org},", 25)+"]")))
	f.Add(form(element("markdown", "value: "+strings.Repeat("m", 900)) + element("input", "label: x")))
	const url = "https://github.com/example/app/blob/HEAD/.github/ISSUE_TEMPLATE/bug.yml"
	f.Fuzz(func(t *testing.T, src string) {
		form, err := Parse(src)
		if err != nil {
			problem(t, err)
			return
		}
		pages, err := form.Pages(url)
		if err != nil {
			problem(t, err)
			return
		}
		if len(pages) == 0 || len(pages) > MaxPages || pages[0][0].Kind != Title {
			t.Fatalf("%d pages", len(pages))
		}
		last, boxes := -1, map[int]int{}
		for _, p := range pages {
			checkPage(t, form, p)
			for _, part := range p {
				if part.Element < last {
					t.Errorf("element %d after %d", part.Element, last)
				}
				last = part.Element
				if part.Kind == Boxes {
					if part.From != boxes[part.Element] {
						t.Errorf("boxes from %d, want %d", part.From, boxes[part.Element])
					}
					boxes[part.Element] += part.Count
				}
			}
		}
		for i := range form.Elements {
			if e := &form.Elements[i]; e.Type == Checkboxes && !e.Hidden() && boxes[i] != len(e.Options) {
				t.Errorf("element %d: %d of %d boxes", i, boxes[i], len(e.Options))
			}
		}
	})
}

func problem(t *testing.T, err error) {
	t.Helper()
	if _, ok := errors.AsType[*Problem](err); !ok {
		t.Errorf("error %v is no *Problem", err)
	}
}

func checkPage(t *testing.T, f *Form, p Page) {
	t.Helper()
	shown := 0
	for _, part := range p {
		shown += length(part.Text) + length(part.Label)
		if length(part.Label) > maxLabel || length(part.Description) > maxDescription || (part.Kind == Show) != (part.Text != "") {
			t.Errorf("part %+v", part)
		}
		switch part.Kind {
		case Boxes:
			if part.Count < 1 || part.Count > maxBoxes {
				t.Errorf("%d boxes", part.Count)
			}
		case Select:
			if !selectable(&f.Elements[part.Element]) {
				t.Errorf("select over %+v", f.Elements[part.Element].Options)
			}
		case Show, Title, Line, Text, Typed:
		}
	}
	if len(p) == 0 || len(p) > maxPlaces || shown > maxShown {
		t.Errorf("%d places, %d characters", len(p), shown)
	}
}
