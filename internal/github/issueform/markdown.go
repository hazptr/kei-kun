package issueform

import (
	"bytes"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// newParser is a parser of the Markdown that may stay in an answer: fenced code, headings and links.
// Parsers differ on the rest, code spans, tables and tags among it, so nothing here depends on it.
func newParser() parser.Parser {
	return parser.NewParser(
		parser.WithBlockParsers(parser.DefaultBlockParsers()...),
		parser.WithInlineParsers(
			util.Prioritized(placedLinks{parser.NewLinkParser()}, 200),
			util.Prioritized(parser.NewAutoLinkParser(), 300),
		),
	)
}

// The attributes placedLinks sets on a link: where its text's "]" is, and its destination.
const (
	attrClose       = "close"
	attrDestination = "destination"
)

// placedLinks is goldmark's link parser, noting where a link's destination is.
type placedLinks struct{ parser.InlineParser }

// Parse implements parser.InlineParser.
func (l placedLinks) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, at := block.PeekLine()
	number, start := block.Position()
	n := l.InlineParser.Parse(parent, block, pc)
	if n == nil || line[0] != ']' {
		return n
	}
	n.SetAttributeString(attrClose, at.Start)
	var destination []byte
	switch link := n.(type) {
	case *ast.Link:
		destination = link.Destination
	case *ast.Image:
		destination = link.Destination
	}
	afterNumber, after := block.Position()
	block.SetPosition(number, start)
	block.Advance(len("]("))
	block.SkipSpaces()
	_, at = block.Position()
	block.SetPosition(afterNumber, after)
	from, source := at.Start, block.Source()
	if from >= 0 && from < len(source) && source[from] == '<' {
		from++
	}
	// Unplaced, the link is no link.
	if from >= 0 && len(destination) > 0 && bytes.HasPrefix(source[min(from, len(source)):], destination) {
		n.SetAttributeString(attrDestination, span{from, from + len(destination)})
	}
	return n
}

// CloseBlock implements parser.CloseBlocker.
func (l placedLinks) CloseBlock(parent ast.Node, block text.Reader, pc parser.Context) {
	if c, ok := l.InlineParser.(parser.CloseBlocker); ok {
		c.CloseBlock(parent, block, pc)
	}
}

// bareEnd is where the address without markup at i of s ends, i when GitHub links none there: it runs to
// the next space or "<", whatever is in it. It ends earlier here at what may end it in a table, in code
// or in brackets.
func bareEnd(s string, i int) int {
	address, host := s[i:], 0
	for _, scheme := range []string{"http://", "https://", "ftp://"} {
		if startsWith(address, scheme) {
			host = len(scheme)
		}
	}
	if host == 0 && (!startsWith(address, "www.") || (i > 0 && strings.IndexByte(" \t\n*_~(", s[i-1]) < 0)) {
		return i
	}
	if (i > 0 && isLetter(s[i-1])) || host >= len(address) || !isAlnum(address[host]) || !linkedHost(address[host:]) {
		return i
	}
	end := host
	for end < len(address) && strings.IndexByte(" \t\n<|`]", address[end]) < 0 {
		end++
	}
	return i + trimmed(address[:end])
}

// linkedHost reports whether GitHub links the host s starts with: none with an underscore in its last
// two labels.
func linkedHost(s string) bool {
	before, last, dots := false, false, 0
	for i, r := range s {
		switch {
		case r == '_':
			last = true
		case r == '.':
			before, last = last, false
			dots++
		case i > 0 && r != '-' && (util.IsSpaceRune(r) || util.IsPunctRune(r)):
			return !before && !last || dots > 10
		}
	}
	return !before && !last || dots > 10
}

// trimmed is the length of address without the punctuation after it that GitHub leaves out.
func trimmed(address string) int {
	end := len(address)
	for end > 0 {
		switch c := address[end-1]; {
		case strings.IndexByte(`?!.,:*_~'"`, c) >= 0:
			end--
		case c == ';':
			i := end - 2
			for i > 0 && isLetter(address[i]) {
				i--
			}
			if i >= 0 && i < end-2 && address[i] == '&' {
				end = i
			} else {
				end--
			}
		case c == ')' && strings.Count(address[:end], "(") < strings.Count(address[:end], ")"):
			end--
		default:
			return end
		}
	}
	return end
}
