package issueform

import (
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// GitHub's limits of an issue.
const (
	maxTitle = 256
	maxBody  = 65536
)

// noResponse is what GitHub writes for an empty answer.
const noResponse = "_No response_"

// TitleField is the title's place in Missing, as in Part.Element.
const TitleField = -1

// Refusals of Write.
var (
	// ErrMissing is a report with an answer that Missing names.
	ErrMissing = errors.New("answers missing")
	// ErrTitleTooLong is a title over 256 characters as it would be written.
	ErrTitleTooLong = errors.New("title too long")
	// ErrBodyTooLong is a body over 65,536 characters as it would be written.
	ErrBodyTooLong = errors.New("body too long")
)

// Answer is what a member entered for one element: Text for an input or textarea, Picked, indexes of
// Options, for a dropdown or checkboxes.
type Answer struct {
	Text   string `json:"text,omitempty"`
	Picked []int  `json:"picked,omitempty"`
}

// Mark is the random value that tells a filing's issue from any other.
type Mark [16]byte

// Line is the first line of the filing's issue, which no answer can hold.
func (m Mark) Line() string { return "<!-- filing:" + hex.EncodeToString(m[:]) + " -->" }

// Report is what a member files.
type Report struct {
	Title    string
	Answers  []Answer // by element of the form; those past its end are empty
	Mark     Mark
	Number   int64 // of the filing, shown as F-<n>
	Reporter Reporter
}

// Reporter is the member to show; none without a Username.
type Reporter struct {
	Name     string // as the server shows them
	Username string
	ID       uint64 // their Discord user ID
}

// Issue is what GitHub gets.
type Issue struct{ Title, Body string }

// Written is an issue as Write gives it. Answered is its body to show to the member before it is sent: without the
// elements that aren't asked, the mark, and the line that says it was filed, which would read as if it were.
type Written struct {
	Issue
	Answered string
}

// Missing are the elements, by index and TitleField for the title, whose answer is missing or isn't
// one the form takes. An element that isn't asked is never among them.
func (f *Form) Missing(title string, answers []Answer) []int {
	var missing []int
	t := strings.TrimSpace(oneLine(clean(title)))
	if blank(strings.TrimPrefix(t, strings.TrimSpace(f.Title))) || length(t) > maxTitle {
		missing = append(missing, TitleField)
	}
	for i := range f.Elements {
		if e := &f.Elements[i]; e.Asked() && !e.takes(answer(answers, i)) {
			missing = append(missing, i)
		}
	}
	return missing
}

// answer is answers' for element i.
func answer(answers []Answer, i int) Answer {
	if i < len(answers) {
		return answers[i]
	}
	return Answer{}
}

// takes reports whether a is an answer e takes.
func (e *Element) takes(a Answer) bool {
	picked := func(n int) bool { return slices.Contains(a.Picked, n) }
	switch e.Type {
	case Input, Textarea:
		return length(a.Text) <= maxText && (!e.Required || !blank(a.Text))
	case Dropdown:
		return e.has(a.Picked) && (e.Multiple || len(a.Picked) <= 1) && (!e.Required || len(a.Picked) > 0)
	case Checkboxes:
		for i, o := range e.Options {
			if o.Required && !picked(i) {
				return false
			}
		}
		return e.has(a.Picked)
	default:
		return true
	}
}

// has reports whether picked are options of e, each once.
func (e *Element) has(picked []int) bool {
	seen := make(map[int]bool, len(picked))
	for _, n := range picked {
		if n < 0 || n >= len(e.Options) || seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}

// Heading is what the heading of e's section in a body says; "" for an element without one.
func (e *Element) Heading() string {
	if e.Type == Markdown {
		return ""
	}
	return oneLine(e.Label)
}

// Write is r as the issue GitHub gets: the text its own form would write, below the mark and where the
// report came from, with everything the member typed neutralised (docs/filing.md, Text). An error is
// ErrMissing, ErrTitleTooLong or ErrBodyTooLong.
func (f *Form) Write(r Report) (Written, error) {
	if len(f.Missing(r.Title, r.Answers)) > 0 {
		return Written{}, ErrMissing
	}
	n := newNeutraliser(f)
	issue := Written{Issue: Issue{Title: n.title(r.Title)}}
	if length(issue.Title) > maxTitle {
		return Written{}, ErrTitleTooLong
	}
	d := f.document(n, &r, n.answer)
	if !d.sound(n) {
		d = f.document(n, &r, n.flat)
	}
	issue.Body, issue.Answered = d.text.String(), d.answered()
	if length(issue.Body) > maxBody {
		return Written{}, ErrBodyTooLong
	}
	return issue, nil
}

// document is a body with where its parts are.
type document struct {
	text  strings.Builder
	heads []int  // where each section's label starts
	typed []span // the members' answers that aren't in a code block of the form's
	unask []span // what stands above the first section, and the sections that aren't asked
}

// answered is the text without what isn't asked.
func (d *document) answered() string {
	var out strings.Builder
	at, text := 0, d.text.String()
	for _, s := range d.unask {
		out.WriteString(text[at:s.from])
		at = s.to
	}
	return strings.TrimPrefix(out.String()+text[at:], "\n\n")
}

// document writes r, with safe neutralising each Markdown answer.
func (f *Form) document(n *neutraliser, r *Report, safe func(string) string) *document {
	d := &document{}
	d.text.WriteString(r.Mark.Line() + "\n_Filed from Discord")
	d.text.WriteString(n.reporter(&r.Reporter))
	d.text.WriteString(" (F-" + strconv.FormatInt(r.Number, 10) + ")._")
	d.unask = append(d.unask, span{0, d.text.Len()})
	for i := range f.Elements {
		e := &f.Elements[i]
		if e.Type == Markdown {
			continue
		}
		section := d.text.Len()
		d.text.WriteString("\n\n### ")
		d.heads = append(d.heads, d.text.Len())
		d.text.WriteString(e.Heading() + "\n\n")
		if e.Hidden() || e.Confirmed {
			d.text.WriteString(e.write(e.preset(), strings.TrimSpace))
			d.unask = append(d.unask, span{section, d.text.Len()})
			continue
		}
		a := answer(r.Answers, i)
		if e.Type != Input && e.Type != Textarea {
			d.text.WriteString(e.write(a, nil))
			continue
		}
		from := d.text.Len()
		d.text.WriteString(e.write(a, func(s string) string {
			if e.Render != "" {
				return n.rendered(s, e.Render)
			}
			return safe(s)
		}))
		if e.Render == "" {
			d.typed = append(d.typed, span{from, d.text.Len()})
		}
	}
	return d
}

// sound reports whether the whole body reads as its parts do: each label is a heading of the page, and
// each answer still has nothing to break. The form's own text decides too what is code.
func (d *document) sound(n *neutraliser) bool {
	r := n.read(d.text.String())
	for _, at := range d.heads {
		if !slices.Contains(r.heads, at) {
			return false
		}
	}
	for _, e := range append(r.breaks(), r.fixes...) {
		if slices.ContainsFunc(d.typed, func(s span) bool { return s.from <= e.from && e.from <= s.to }) {
			return false
		}
	}
	return true
}

// preset is the answer of an element that isn't asked: its default. A box is ticked only where sending the
// issue confirms it.
func (e *Element) preset() Answer {
	a := Answer{Text: e.Value}
	if e.Confirmed {
		for i := range e.Options {
			a.Picked = append(a.Picked, i)
		}
	}
	if e.Type == Dropdown && e.Default >= 0 {
		a.Picked = []int{e.Default}
	}
	return a
}

// write is a as GitHub's form writes it, with safe applied to a text.
func (e *Element) write(a Answer, safe func(string) string) string {
	switch e.Type {
	case Input, Textarea:
		text := lines(clean(a.Text))
		if e.Type == Input {
			text = strings.TrimSpace(oneLine(text))
		}
		if e.Render != "" {
			return fenced(safe(text), e.Render)
		}
		if blank(text) {
			return noResponse
		}
		return safe(text)
	case Dropdown:
		if len(a.Picked) == 0 {
			return noResponse
		}
		var picked []string
		for i, o := range e.Options {
			if slices.Contains(a.Picked, i) {
				picked = append(picked, o.Label)
			}
		}
		return strings.Join(picked, ", ")
	case Checkboxes:
		boxes := make([]string, len(e.Options))
		for i, o := range e.Options {
			box := "- [ ] "
			if slices.Contains(a.Picked, i) {
				box = "- [x] "
			}
			boxes[i] = box + o.Label
		}
		return strings.Join(boxes, "\n")
	default:
		return noResponse
	}
}

// fenced is text in a code block of language, its fence longer than any in the text.
func fenced(text, language string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + oneLine(language) + "\n" + text + "\n" + fence
}

// clean is text from Discord with line feeds as its only line ends, among them those a script takes
// for one, and without what isn't visible (discordfmt.Invisible). A line of spaces is empty: parsers
// differ on how far it indents what follows.
func clean(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n").
		Replace(strings.ToValidUTF8(s, "\uFFFD"))
	return spaces.ReplaceAllString(strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && discordfmt.Invisible(r) {
			return -1
		}
		return r
	}, s), "")
}

var spaces = regexp.MustCompile(`(?m)^[ \t]+$`)

// blank reports whether s shows nothing: spaces, and letters that are blank or not shown.
func blank(s string) bool {
	return !strings.ContainsFunc(clean(s), shows)
}

// shows reports whether r is anything but a space, or a letter that is blank or not shown.
func shows(r rune) bool {
	return !unicode.IsSpace(r) && r != '\u2800' &&
		!unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// lines is s without empty lines around it; the first line keeps its indentation.
func lines(s string) string {
	s = strings.TrimRight(s, " \t\n")
	for {
		first, rest, more := strings.Cut(s, "\n")
		if !more || strings.TrimSpace(first) != "" {
			return s
		}
		s = rest
	}
}

// oneLine is s with its line ends as spaces.
func oneLine(s string) string { return strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", " ") }

// Excerpt is the start of an issue's body to show, in at most limit UTF-16 code units, and whether anything
// is left out: the message then attaches the body whole. A code block that is cut is closed.
func Excerpt(body string, limit int) (shown string, more bool) {
	shown = prefix(body, limit)
	if shown == body {
		return body, false
	}
	for {
		fence := openFence(shown)
		closing := "\n" + fence
		if fence == "" {
			return shown, true
		}
		if length(shown+closing) <= limit {
			return shown + closing, true
		}
		shown = prefix(body, limit-length(closing)) // shorter than before, so it ends
	}
}

// prefix is the start of s in at most limit UTF-16 code units.
func prefix(s string, limit int) string {
	units := 0
	for i, r := range s {
		if units += length(string(r)); units > limit {
			return s[:i]
		}
	}
	return s
}

var fenceLine = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")

// openFence is what closes the code block text ends in; "" outside one.
func openFence(text string) string {
	open := ""
	for line := range strings.SplitSeq(text, "\n") {
		m := fenceLine.FindStringSubmatch(line)
		switch {
		case m == nil:
		case open == "":
			if m[1][0] == '~' || !strings.Contains(m[2], "`") {
				open = m[1]
			}
		case strings.HasPrefix(m[1], open) && strings.TrimSpace(m[2]) == "":
			open = ""
		}
	}
	return open
}
