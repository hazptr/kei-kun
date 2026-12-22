// Package issueform reads GitHub issue forms and lays them out as Discord modal pages (ADR 0026 §4):
// pure, no network and no Discord calls. Every refusal is a *Problem naming why a form can't be
// offered.
package issueform

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"go.yaml.in/yaml/v3"
)

// Limits of a form that can be offered.
const (
	// MaxElements and MaxPages bound what a member is asked for.
	MaxElements = 40
	MaxPages    = 10
	// maxNodes bounds the YAML nodes of a file, aliases followed.
	maxNodes = 5000
)

// Type is an element's type.
type Type string

// The element types.
const (
	Markdown   Type = "markdown"
	Input      Type = "input"
	Textarea   Type = "textarea"
	Dropdown   Type = "dropdown"
	Checkboxes Type = "checkboxes"
	Upload     Type = "upload"
)

// Form is an issue form.
type Form struct {
	Name        string
	Description string
	Title       string // what the title starts with
	Labels      []string
	Assignees   []string
	IssueType   string
	Elements    []Element
}

// Element is one element of a form's body.
type Element struct {
	Type        Type
	ID          string
	Label       string
	Description string
	Placeholder string
	Value       string // a markdown element's text, a field's default
	Render      string // a textarea's code language
	Multiple    bool
	Options     []Option
	Default     int // a dropdown's preselected option, -1 none
	Required    bool
}

// Option is a choice of a dropdown or a box of a checkboxes element.
type Option struct {
	Label    string
	Required bool
}

// ProblemKind is why a form can't be offered.
type ProblemKind int

// The problems.
const (
	// Invalid is a file that isn't YAML, or not a form: no name, no fields, a field without a
	// label or options.
	Invalid ProblemKind = iota
	// UnknownType is an element of a type this package doesn't know (Name).
	UnknownType
	// RequiredUpload is an upload the form requires (Name is its label).
	RequiredUpload
	// OptionsTooLong is a checkbox group whose texts don't fit a page (Name is its label).
	OptionsTooLong
	// TooManyElements is a form of more than MaxElements elements.
	TooManyElements
	// TooManyPages is a form of more than MaxPages pages.
	TooManyPages
)

// Problem is why a form can't be offered.
type Problem struct {
	Kind ProblemKind
	Name string
}

// Error implements error.
func (p *Problem) Error() string {
	switch p.Kind {
	case UnknownType:
		return "unknown element type " + p.Name
	case RequiredUpload:
		return "required upload: " + p.Name
	case OptionsTooLong:
		return "options too long: " + p.Name
	case TooManyElements:
		return "too many elements"
	case TooManyPages:
		return "too many pages"
	default:
		return "invalid form"
	}
}

// comment is a label that is only HTML comments, which GitHub doesn't show.
var comment = regexp.MustCompile(`(?s)^\s*(?:<!--.*?-->\s*)+$`)

// Hidden reports whether e isn't asked: its label is only an HTML comment, so it keeps its default.
func (e *Element) Hidden() bool { return comment.MatchString(e.Label) }

// wire is a form file. A key it doesn't name is ignored.
type wire struct {
	Name        string        `yaml:"name"`
	Description string        `yaml:"description"`
	Title       string        `yaml:"title"`
	Labels      names         `yaml:"labels"`
	Assignees   names         `yaml:"assignees"`
	Type        string        `yaml:"type"`
	Body        []wireElement `yaml:"body"`
}

type wireElement struct {
	Type       string `yaml:"type"`
	ID         string `yaml:"id"`
	Attributes struct {
		Label       string       `yaml:"label"`
		Description string       `yaml:"description"`
		Placeholder string       `yaml:"placeholder"`
		Value       string       `yaml:"value"`
		Render      string       `yaml:"render"`
		Multiple    bool         `yaml:"multiple"`
		Options     []wireOption `yaml:"options"`
		Default     *int         `yaml:"default"`
	} `yaml:"attributes"`
	Validations struct {
		Required bool `yaml:"required"`
	} `yaml:"validations"`
}

// names is a list of names, or one string with commas between them: GitHub takes both.
type names []string

// UnmarshalYAML implements yaml.Unmarshaler.
func (n *names) UnmarshalYAML(node *yaml.Node) error {
	var list []string
	if node.Kind == yaml.ScalarNode {
		var s string
		if err := node.Decode(&s); err != nil {
			return err //nolint:wrapcheck // Parse names no cause
		}
		list = strings.Split(s, ",")
	} else if err := node.Decode(&list); err != nil {
		return err //nolint:wrapcheck // Parse names no cause
	}
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			*n = append(*n, s)
		}
	}
	return nil
}

// wireOption is a dropdown's option (a string) or a checkbox (a label and whether it is required).
type wireOption struct {
	Label    string `yaml:"label"`
	Required bool   `yaml:"required"`
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (o *wireOption) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&o.Label) //nolint:wrapcheck // Parse names no cause
	}
	type plain wireOption           // without this method
	return node.Decode((*plain)(o)) //nolint:wrapcheck // Parse names no cause
}

// Parse reads a form file. An error is a *Problem; the pages' limits are Pages'.
func Parse(src string) (*Form, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(src), &root); err != nil {
		return nil, &Problem{Kind: Invalid}
	}
	left := maxNodes
	if !bounded(&root, &left) {
		return nil, &Problem{Kind: Invalid}
	}
	var w wire
	if err := root.Decode(&w); err != nil {
		return nil, &Problem{Kind: Invalid}
	}
	if strings.TrimSpace(w.Name) == "" {
		return nil, &Problem{Kind: Invalid}
	}
	if len(w.Body) > MaxElements {
		return nil, &Problem{Kind: TooManyElements}
	}
	f := &Form{
		Name: strings.TrimSpace(w.Name), Description: strings.TrimSpace(w.Description), Title: w.Title,
		Labels: w.Labels, Assignees: w.Assignees, IssueType: strings.TrimSpace(w.Type),
		Elements: make([]Element, 0, len(w.Body)),
	}
	fields := 0
	for i := range w.Body {
		e, err := w.Body[i].element()
		if err != nil {
			return nil, err
		}
		if e.Type != Markdown {
			fields++
		}
		f.Elements = append(f.Elements, e)
	}
	if fields == 0 {
		return nil, &Problem{Kind: Invalid}
	}
	return f, nil
}

// bounded counts n's nodes down from left, an alias as what it stands for: a small file whose
// aliases expand to millions of nodes stops here. An alias to its own parent runs into the bound too.
func bounded(n *yaml.Node, left *int) bool {
	*left--
	if *left < 0 {
		return false
	}
	if n.Kind == yaml.AliasNode {
		return bounded(n.Alias, left)
	}
	for _, c := range n.Content {
		if !bounded(c, left) {
			return false
		}
	}
	return true
}

// element is w checked.
func (w *wireElement) element() (Element, error) {
	a := &w.Attributes
	e := Element{
		Type: Type(w.Type), ID: w.ID, Label: strings.TrimSpace(a.Label), Description: strings.TrimSpace(a.Description),
		Placeholder: a.Placeholder, Value: a.Value, Render: a.Render, Multiple: a.Multiple, Default: -1,
		Required: w.Validations.Required,
	}
	for _, o := range a.Options {
		e.Options = append(e.Options, Option(o))
	}
	switch e.Type {
	case Markdown:
		return e, nil
	case Input, Textarea:
	case Upload:
		if e.Required {
			return Element{}, &Problem{Kind: RequiredUpload, Name: e.Label}
		}
	case Dropdown:
		if a.Default != nil && *a.Default >= 0 && *a.Default < len(e.Options) {
			e.Default = *a.Default
		}
	case Checkboxes:
	default:
		return Element{}, &Problem{Kind: UnknownType, Name: w.Type}
	}
	if !e.complete() {
		return Element{}, &Problem{Kind: Invalid}
	}
	return e, nil
}

// complete reports whether the field e has a label and, when it is a choice, options with text.
func (e *Element) complete() bool {
	if e.Label == "" {
		return false
	}
	if (e.Type == Dropdown || e.Type == Checkboxes) && len(e.Options) == 0 {
		return false
	}
	return !slices.ContainsFunc(e.Options, func(o Option) bool { return strings.TrimSpace(o.Label) == "" })
}

// length is s's length as Discord counts it at most: UTF-16 code units.
func length(s string) int { return len(utf16.Encode([]rune(s))) }

// cut is s in at most limit UTF-16 code units, ending in … when shortened.
func cut(s string, limit int) string {
	if length(s) <= limit {
		return s
	}
	n := 0
	for i, r := range s {
		if n += utf16.RuneLen(r); n > limit-1 {
			return strings.TrimRight(s[:i], " \n") + "…"
		}
	}
	return s
}
