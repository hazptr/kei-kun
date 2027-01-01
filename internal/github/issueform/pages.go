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
	// maxMarkdown cuts a markdown element, maxName a form's name and one a problem names.
	maxMarkdown = 500
	maxName     = 100
	// maxEnd cuts the first and last option a select's label names.
	maxEnd = 10
)

// PartKind is what a part of a page is in Discord.
type PartKind int

// The parts.
const (
	Show   PartKind = iota // a text display: Text
	Title                  // the issue's title, a short text
	Line                   // a short text
	Text                   // a paragraph
	Select                 // a string select: Count options, starting at From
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

// link is a Markdown link or a bare URL: a checkbox holding one is shown in full above its group,
// since its own text links nothing. Neither half of a Markdown link takes a "[", so a search ends at
// the next one: text full of opened links takes linear time.
var link = regexp.MustCompile(`\[([^\[\]]*)\]\([^)\[]*\)|https?://\S+`)

// plain is s on one line, links as their text, HTML comments dropped.
func plain(s string) string {
	s = link.ReplaceAllStringFunc(uncommented(s), func(m string) string {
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
	p := packer{pages: []Page{{{Kind: Title, Element: -1}}}}
	for i := range f.Elements {
		e := &f.Elements[i]
		if e.Type != Markdown && !e.Asked() {
			continue
		}
		if err := p.element(e, i, url); err != nil {
			return nil, err
		}
	}
	return p.pages, nil
}

// packer fills pages in order.
type packer struct {
	pages []Page // at least one
	shown int    // of the last page
}

// weight is what a part counts against maxShown.
func (p *Part) weight() int { return length(p.Text) + length(p.Label) }

// add puts parts, which belong together, on the last page, or on a new one when they don't fit. It
// refuses the page past MaxPages, so no more is laid out.
func (p *packer) add(parts ...Part) error {
	w := 0
	for i := range parts {
		w += parts[i].weight()
	}
	last := len(p.pages) - 1
	if len(p.pages[last])+len(parts) > maxPlaces || p.shown+w > maxShown {
		if len(p.pages) == MaxPages {
			return &Problem{Kind: TooManyPages}
		}
		p.pages, p.shown = append(p.pages, nil), 0
		last++
	}
	p.pages[last] = append(p.pages[last], parts...)
	p.shown += w
	return nil
}

// element adds e, element i of the form.
func (p *packer) element(e *Element, i int, url string) error {
	switch e.Type {
	case Markdown:
		text := e.Value
		if text == "" {
			return nil
		}
		if length(text) > maxMarkdown {
			text = cut(text, maxMarkdown) + "\n" + url
		}
		return p.add(Part{Kind: Show, Element: i, Text: text})
	case Checkboxes:
		return p.boxes(e, i)
	case Dropdown:
		return p.selects(e, i)
	default:
		kind := map[Type]PartKind{Input: Line, Textarea: Text}[e.Type]
		field := Part{Kind: kind, Element: i, Label: cut(plain(e.Label), maxLabel)}
		return p.field(e, e.Description, "", field)
	}
}

// selects adds e's selects of at most 25 options, all on one page: with several, one choice is
// made across them.
func (p *packer) selects(e *Element, i int) error {
	var fields []Part
	for first := 0; first < len(e.Options); first += maxChoices {
		n := min(maxChoices, len(e.Options)-first)
		fields = append(fields, Part{Kind: Select, Element: i, From: first, Count: n, Label: selectLabel(e, first, n)})
	}
	return p.field(e, e.Description, e.numbered(0, len(e.Options)), fields...)
}

// selectLabel is the label of e's select of n options from first: with several selects it names the
// first and last option of each.
func selectLabel(e *Element, first, n int) string {
	label := plain(e.Label)
	if n == len(e.Options) {
		return cut(label, maxLabel)
	}
	end := func(n int) string { return cut(plain(e.Options[n].Label), maxEnd) }
	ends := " (" + end(first) + "–" + end(first+n-1) + ")"
	return cut(label, maxLabel-length(ends)) + ends
}

// boxes adds e's checkbox groups of at most ten.
func (p *packer) boxes(e *Element, i int) error {
	description := e.Description
	for first := 0; first < len(e.Options); first += maxBoxes {
		n := min(maxBoxes, len(e.Options)-first)
		field := Part{Kind: Boxes, Element: i, From: first, Count: n, Label: cut(plain(e.Label), maxLabel)}
		if err := p.field(e, description, e.numbered(first, n), field); err != nil {
			return err
		}
		description = "" // the first group has it
	}
	return nil
}

// field adds fields, e's own. description is on the first of them, or in a text display above when
// it is too long for that, cut to the room there; options, the full texts of numbered options, are
// above too and never cut.
func (p *packer) field(e *Element, description, options string, fields ...Part) error {
	above := options
	d := plain(description)
	long := length(d) > maxDescription
	if !long {
		fields[0].Description = d
	} else if options != "" {
		above = "\n" + options
	}
	room := maxShown - length(above)
	for i := range fields {
		room -= length(fields[i].Label)
	}
	if room < 0 || (long && room == 0) {
		return problem(OptionsTooLong, e.Label)
	}
	if long {
		above = cut(description, room) + above
	}
	if above != "" {
		fields = append([]Part{{Kind: Show, Element: fields[0].Element, Text: above}}, fields...)
	}
	return p.add(fields...)
}

// numbered are the full texts of those of e's n options from first that are Numbered, a line each.
func (e *Element) numbered(first, n int) string {
	var full []string
	for i := first; i < first+n; i++ {
		if e.Numbered(i) {
			full = append(full, strconv.Itoa(i+1)+". "+strings.TrimSpace(e.Options[i].Label))
		}
	}
	return strings.Join(full, "\n")
}

// Numbered reports whether option n's text is numbered and shown in full above its group: it is too
// long for an option, or a checkbox that holds a link.
func (e *Element) Numbered(n int) bool {
	label := e.Options[n].Label
	return length(label) > maxDescription || (e.Type == Checkboxes && link.MatchString(label))
}
