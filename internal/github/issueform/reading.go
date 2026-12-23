package issueform

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// sentinel is a heading put after a text: where it isn't one, the text runs on into what follows it.
const sentinel = "\n\n# x"

// reading is a text as GitHub's Markdown reads it.
type reading struct {
	src   string
	code  []span   // fenced: nothing links there
	math  []span   // of blocks that GitHub shows as formulas: no code, and no address links there
	kept  []span   // addresses that stay as typed or as anew has them
	anew  []edit   // references written anew
	fixes []edit   // what the text's structure needs before the rest can be decided
	heads []int    // where the page's own headings start: not those in a list or quote
	keys  []string // the form's headings
}

// read parses s.
func (n *neutraliser) read(s string) *reading {
	r := &reading{src: s + sentinel, keys: n.keys}
	doc := n.parser.Parse(text.NewReader([]byte(r.src)))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) { // node never fails
		if entering {
			r.node(node)
		}
		return ast.WalkContinue, nil
	})
	ended := r.end(doc.LastChild(), len(s))
	r.src = s
	r.fixes = append(r.fixes, r.contained()...)
	r.fixes = append(r.fixes, r.loose()...)
	if !ended && len(r.fixes) == 0 {
		r.fixes = []edit{insert(len(s))} // nothing known helps: the text ends up flat
	}
	return r
}

// merged is spans in order, those that touch as one.
func merged(spans []span) []span {
	slices.SortFunc(spans, func(a, b span) int { return cmp.Compare(a.from, b.from) })
	var out []span
	for _, s := range spans {
		if last := len(out) - 1; last >= 0 && s.from <= out[last].to {
			out[last].to = max(out[last].to, s.to)
		} else {
			out = append(out, s)
		}
	}
	return out
}

// end closes a code block still open where the text ends, at size, so that no later section is in it.
// It reports whether the text ended there.
func (r *reading) end(last ast.Node, size int) bool {
	if h, ok := last.(*ast.Heading); ok && h.Lines().Len() > 0 && h.Lines().At(0).Start >= size {
		return true
	}
	if _, ok := last.(*ast.FencedCodeBlock); ok {
		// A fence as long as the longest run closes it, whichever opened it.
		longest := map[byte]int{}
		for _, m := range fenceRun.FindAllString(r.src, -1) {
			longest[m[0]] = max(longest[m[0]], len(m))
		}
		at := last.Pos()
		for at < size && r.src[at] != '`' && r.src[at] != '~' {
			at++
		}
		r.fixes = append(r.fixes, edit{span{size, size}, "\n" + strings.Repeat(r.src[at:at+1], longest[r.src[at]])})
	}
	return false
}

var fenceRun = regexp.MustCompile("`{3,}|~{3,}")

// node notes what a node of the page is.
func (r *reading) node(node ast.Node) {
	switch n := node.(type) {
	case *ast.FencedCodeBlock:
		// Parsers differ on whether an indented fence is still in the list before it.
		if line := strings.LastIndexByte(r.src[:n.Pos()], '\n') + 1; n.Parent().Kind() == ast.KindDocument && line < n.Pos() {
			r.fixes = append(r.fixes, edit{span{line, n.Pos()}, ""})
		}
		in := &r.code
		if n.Info != nil && isMath(string(n.Info.Segment.Value([]byte(r.src)))) {
			in = &r.math
		}
		for i := range n.Lines().Len() {
			line := n.Lines().At(i)
			*in = append(*in, span{line.Start, line.Stop})
		}
	case *ast.Heading:
		r.heading(n)
	case *ast.AutoLink:
		r.autoLink(n)
	case *ast.Link, *ast.Image:
		r.link(node)
	}
}

// heading notes where n is, and breaks it when a line of it reads as one of the form's. One made by the
// line under it is left to loose.
func (r *reading) heading(n *ast.Heading) {
	if n.Lines().Len() == 0 {
		return
	}
	at := n.Lines().At(0).Start
	if n.Parent().Kind() == ast.KindDocument {
		r.heads = append(r.heads, at)
	}
	for at > 0 && (r.src[at-1] == ' ' || r.src[at-1] == '\t') {
		at--
	}
	if at > 0 && r.src[at-1] == '#' && slices.ContainsFunc([]string{r.shown(n, false), r.shown(n, true)}, func(s string) bool {
		return slices.ContainsFunc(r.keys, func(k string) bool { return strings.HasPrefix(headingKey(s), k) })
	}) {
		r.fixes = append(r.fixes, insert(at))
	}
}

// shown is the text of n as the page shows it; alt says with that of its images, which stands for one
// that doesn't load.
func (r *reading) shown(n ast.Node, alt bool) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) { // node never fails
		if !entering {
			return ast.WalkContinue, nil
		}
		switch c := c.(type) {
		case *ast.Image:
			if !alt {
				return ast.WalkSkipChildren, nil
			}
		case *ast.Text:
			b.WriteString(r.src[c.Segment.Start:c.Segment.Stop])
		case *ast.AutoLink:
			b.Write(c.Label([]byte(r.src)))
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// autoLink keeps n, an address in angle brackets, or writes it anew; an email or other scheme is text.
func (r *reading) autoLink(n *ast.AutoLink) {
	from := n.Pos() + len("<")
	at := span{from, from + len(n.Label([]byte(r.src)))}
	if n.AutoLinkType != ast.AutoLinkURL || !r.address(at, false) {
		r.fixes = append(r.fixes, insert(from))
	}
}

// address keeps the address at, or writes it anew; false when it is neither, and must not link. A "|"
// may end it in a table, a backtick in code.
func (r *reading) address(at span, escapes bool) bool {
	typed := r.src[at.from:at.to]
	where, anew := lookUp(typed, escapes)
	if where == unsafe || strings.ContainsAny(typed, "|`") {
		return false
	}
	r.kept = append(r.kept, at)
	if at.from > 0 && r.src[at.from-1] == '<' {
		r.kept = append(r.kept, span{at.from - 1, at.from})
	}
	if where == reference && anew != typed {
		r.anew = append(r.anew, edit{at, anew})
	}
	return true
}

// link handles a link or image: to anywhere but a web page, or by an address parsers may read
// differently, it is text.
func (r *reading) link(n ast.Node) {
	if at, ok := n.AttributeString(attrDestination); ok {
		if at, ok := at.(span); ok && simple(r.src[at.from:at.to]) && r.address(at, true) {
			return
		}
	}
	if at, ok := n.AttributeString(attrClose); ok {
		if at, ok := at.(int); ok {
			r.fixes = append(r.fixes, insert(at+1))
		}
	}
}

// simple reports whether every parser ends the destination d where this one does.
func simple(d string) bool {
	depth := 0
	for i := range len(d) {
		switch c := d[i]; {
		case c <= ' ' || c == '<' || c == '>':
			return false
		case c == '(':
			depth++
		case c == ')':
			depth--
		}
		if depth < 0 || depth > 8 {
			return false
		}
	}
	return depth == 0
}

var (
	// container is what puts a line in lists and quotes.
	container = regexp.MustCompile(`(?m)^(?:[ \t>]|(?:[-+*]|\d{1,9}[.)])(?:[ \t]|$))+`)
	// emptyItem is a line that leaves a list item empty, but perhaps for a box.
	emptyItem = regexp.MustCompile(`^[ \t>]*(?:(?:[-+*]|\d{1,9}[.)])[ \t]+)*(?:[-+*]|\d{1,9}[.)])(?:[ \t]+\[[ \txX]\])?[ \t]*$`)
	rule      = regexp.MustCompile(`(?:(?:-[ \t]*){3}|(?:\*[ \t]*){3})$`)
)

// contained are the edits after which parsers agree on what a line is in: no tab before its text, and a
// gap for content in an empty list item.
func (r *reading) contained() []edit {
	var edits []edit
	code := slices.Concat(r.code, r.math)
	for _, m := range container.FindAllStringIndex(r.src, -1) {
		line, _, _ := strings.Cut(r.src[m[0]:], "\n")
		if slices.ContainsFunc(code, func(s span) bool { return s.from < m[1] && m[0] < s.to }) {
			continue
		}
		column := 0
		for i := m[0]; i < m[1]; i++ {
			width := 1
			if r.src[i] == '\t' {
				width = 4 - column%4
				edits = append(edits, edit{span{i, i + 1}, strings.Repeat(" ", width)})
			}
			column += width
		}
		if emptyItem.MatchString(line) && !rule.MatchString(line) {
			end := m[0] + len(line)
			edits = append(edits, edit{span{end, end}, " " + gap})
		}
	}
	return edits
}

// loose are the breaks of what outside code and links could still make structure: a tag, the definition
// of a link or footnote, which would take its line off the page, and a line that makes a heading of
// what is above it, when that is one of the form's labels or has a link, which hides part of it. No
// parser is asked: they differ on where a list ends before it.
func (r *reading) loose() []edit {
	var edits []edit
	b := breaker{src: r.src}
	for _, s := range r.plain() {
		for i := s.from; i < s.to; i++ {
			next := b.at(i + 1)
			if (r.src[i] == '<' && opensTag(next)) || (r.src[i] == ']' && next == ':') {
				edits = append(edits, insert(i+1))
			} else if (r.src[i] == '-' || r.src[i] == '=') && b.opens(i) {
				above := b.above(i)
				key := headingKey(above)
				if strings.Contains(above, "](") || slices.ContainsFunc(r.keys, func(k string) bool { return strings.Contains(key, k) }) {
					edits = append(edits, insert(i))
				}
			}
		}
	}
	return edits
}

// plain are the ranges that are neither in a block of code or a formula nor kept.
func (r *reading) plain() []span {
	var out []span
	at := 0
	for _, s := range merged(slices.Concat(r.code, r.math, r.kept)) {
		if s.from > at {
			out = append(out, span{at, min(s.from, len(r.src))})
		}
		at = s.to
	}
	if at < len(r.src) {
		out = append(out, span{at, len(r.src)})
	}
	return out
}

// breaks are the edits that leave nothing live in the text, once its structure is settled.
func (r *reading) breaks() []edit {
	edits := slices.Clone(r.anew)
	b := breaker{src: r.src}
	for _, s := range r.plain() {
		edits = append(edits, b.text(s.from, s.to)...)
	}
	b.linkless = true
	for _, s := range r.math {
		edits = append(edits, b.text(s.from, min(s.to, len(r.src)))...) // an open block holds the sentinel too
	}
	return edits
}
