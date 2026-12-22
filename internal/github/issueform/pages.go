package issueform

import (
	"regexp"
	"strconv"
	"strings"
)

// Discord's limits of a modal and its components.
const (
	maxPlaces      = 5    // top-level components of a modal
	maxShown       = 4000 // characters of all of a modal's text displays, labels counted with them
	maxLabel       = 45
	maxDescription = 100 // also an option's label
	maxBoxes       = 10  // options of a checkbox group
	maxChoices     = 25  // options of a select
	// maxMarkdown cuts a markdown element.
	maxMarkdown = 500
)

// PartKind is what a part of a page is in Discord.
type PartKind int

// The parts.
const (
	Show   PartKind = iota // a text display: Text
	Title                  // the issue's title, a short text
	Line                   // a short text
	Text                   // a paragraph
	Select                 // a string select over all the element's options
	Typed                  // a short text that names one or more options
	Boxes                  // a checkbox group: Count options, starting at From
)

// Part is one of a page's at most five places.
type Part struct {
	Kind PartKind
	// Element is the index of the form's element; -1 for the title.
	Element     int
	From, Count int
	Label       string
	Description string
	Text        string
}

// Page is one modal.
type Page []Part

// link is a Markdown link or a bare URL: an option holding one is shown in full above its group,
// since an option's own text links nothing.
var link = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)|https?://\S+`)

// tag is an HTML comment.
var tag = regexp.MustCompile(`(?s)<!--.*?-->`)

// plain is s on one line, links as their text, HTML comments dropped.
func plain(s string) string {
	s = tag.ReplaceAllString(s, "")
	s = link.ReplaceAllStringFunc(s, func(m string) string {
		if sub := link.FindStringSubmatch(m); sub[1] != "" {
			return sub[1]
		}
		return m
	})
	return strings.Join(strings.Fields(s), " ")
}

// Pages lays f out: the title first, then the elements in order, as many on a page as Discord's
// limits allow. An option's text is never cut. url is the form on GitHub, linked where a markdown
// element is cut. An error is a *Problem.
func (f *Form) Pages(url string) ([]Page, error) {
	var p packer
	p.add(Part{Kind: Title, Element: -1})
	for i := range f.Elements {
		e := &f.Elements[i]
		if e.Hidden() || e.Type == Upload {
			continue
		}
		if err := p.element(e, i, url); err != nil {
			return nil, err
		}
	}
	if len(p.pages) > MaxPages {
		return nil, &Problem{Kind: TooManyPages}
	}
	return p.pages, nil
}

// packer fills pages in order.
type packer struct {
	pages []Page
	shown int // of the last page
}

// weight is what a part counts against maxShown.
func (p *Part) weight() int { return length(p.Text) + length(p.Label) }

// add puts parts, which belong together, on the last page, or on a new one when they don't fit.
func (p *packer) add(parts ...Part) {
	w := 0
	for i := range parts {
		w += parts[i].weight()
	}
	last := len(p.pages) - 1
	if last < 0 || len(p.pages[last])+len(parts) > maxPlaces || p.shown+w > maxShown {
		p.pages, p.shown = append(p.pages, nil), 0
		last++
	}
	p.pages[last] = append(p.pages[last], parts...)
	p.shown += w
}

// element adds e, element i of the form.
func (p *packer) element(e *Element, i int, url string) error {
	switch e.Type {
	case Markdown:
		text := strings.TrimSpace(tag.ReplaceAllString(e.Value, ""))
		if text == "" {
			return nil
		}
		if length(text) > maxMarkdown {
			text = cut(text, maxMarkdown) + "\n" + url
		}
		p.add(Part{Kind: Show, Element: i, Text: text})
		return nil
	case Checkboxes:
		return p.boxes(e, i)
	default:
		kind := map[Type]PartKind{Input: Line, Textarea: Text, Dropdown: Select}[e.Type]
		if e.Type == Dropdown && !selectable(e) {
			kind = Typed
		}
		field := Part{Kind: kind, Element: i, Label: cut(plain(e.Label), maxLabel)}
		p.add(described(field, e.Description, maxShown-length(field.Label))...)
		return nil
	}
}

// selectable reports whether e's options fit a string select.
func selectable(e *Element) bool {
	if len(e.Options) > maxChoices {
		return false
	}
	for _, o := range e.Options {
		if length(o.Label) > maxDescription {
			return false
		}
	}
	return true
}

// described is field with its description, or a text display of at most room characters above it
// when that is too long for one.
func described(field Part, description string, room int) []Part {
	d := plain(description)
	if length(d) <= maxDescription {
		field.Description = d
		return []Part{field}
	}
	text := strings.TrimSpace(tag.ReplaceAllString(description, ""))
	return []Part{{Kind: Show, Element: field.Element, Text: cut(text, room)}, field}
}

// boxes adds e's checkbox groups of at most ten. An option too long for its box, or holding a
// link, is numbered and shown in full above its group.
func (p *packer) boxes(e *Element, i int) error {
	for first := 0; first < len(e.Options); first += maxBoxes {
		group := e.Options[first:min(first+maxBoxes, len(e.Options))]
		field := Part{Kind: Boxes, Element: i, From: first, Count: len(group), Label: cut(plain(e.Label), maxLabel)}
		var full []string
		for n, o := range group {
			if o.Shown() {
				full = append(full, strconv.Itoa(first+n+1)+". "+strings.TrimSpace(o.Label))
			}
		}
		room := maxShown - length(field.Label)
		text := strings.Join(full, "\n")
		if length(text) > room {
			return &Problem{Kind: OptionsTooLong, Name: e.Label}
		}
		parts := []Part{field}
		if first == 0 { // the description goes with the first group, cut to what the options leave
			parts = described(field, e.Description, max(room-length(text)-1, 1))
		}
		if text != "" {
			if parts[0].Kind == Show {
				parts[0].Text += "\n" + text
			} else {
				parts = append([]Part{{Kind: Show, Element: i, Text: text}}, parts...)
			}
		}
		p.add(parts...)
	}
	return nil
}

// Shown reports whether a checkbox's text is numbered and shown in full above its group: it is too
// long for the box, or holds a link.
func (o Option) Shown() bool { return length(o.Label) > maxDescription || link.MatchString(o.Label) }
