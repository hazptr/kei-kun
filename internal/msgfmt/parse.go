package msgfmt

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// maxDepth caps how deeply plurals and selects nest, so a hostile pattern can't exhaust the
	// stack.
	maxDepth = 16
	// maxExact is the largest "=N" magnitude: JavaScript's largest safe integer, as FormatJS has it.
	maxExact = 1<<53 - 1
)

// Error is a pattern that doesn't parse: what is wrong and the byte offset where it was found.
// Unsupported marks valid ICU MessageFormat (as FormatJS reads it) outside the subset: another
// argument type, a number style, offset, a plural category CLDR doesn't have, a name or key
// outside [A-Za-z0-9_], an exact case written "=+1", "=01" or "=-0", nesting beyond 16 levels.
type Error struct {
	Offset      int
	Reason      string
	Unsupported bool
}

func (e *Error) Error() string {
	return "msgfmt: at byte " + strconv.Itoa(e.Offset) + ": " + e.Reason
}

// Parse parses pattern; a pattern it can't is an *Error.
func Parse(pattern string) (*Message, error) {
	p := parser{s: pattern}
	parts, err := p.message(0, kindText)
	if err != nil {
		return nil, err
	}
	return &Message{parts: parts}, nil
}

type parser struct {
	s string
	i int
}

func (p *parser) errorf(format string, args ...any) *Error {
	return &Error{Offset: p.i, Reason: fmt.Sprintf(format, args...)}
}

func unsupported(at int, format string, args ...any) *Error {
	return &Error{Offset: at, Reason: fmt.Sprintf(format, args...), Unsupported: true}
}

func (p *parser) eof() bool { return p.i >= len(p.s) }

// message parses elements up to the end of the pattern or, nested (depth > 0), up to the "}"
// that closes it, which it leaves for the caller. parent is the enclosing plural or select.
func (p *parser) message(depth int, parent kind) ([]part, error) {
	var parts []part
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			parts = append(parts, part{kind: kindText, text: text.String()})
			text.Reset()
		}
	}
	for !p.eof() {
		c := p.s[p.i]
		switch {
		case c == '{':
			flush()
			arg, err := p.argument(depth)
			if err != nil {
				return nil, err
			}
			parts = append(parts, arg)
		case c == '}' && depth > 0:
			flush()
			return parts, nil
		case c == '#' && parent == kindPlural:
			flush()
			p.i++
			parts = append(parts, part{kind: kindPound})
		case c == '\'':
			p.quote(&text, parent)
		default:
			text.WriteByte(c)
			p.i++
		}
	}
	flush()
	return parts, nil
}

// quote reads an apostrophe at p.i: two are one apostrophe; before a syntax character one
// starts quoted text up to the next single apostrophe (or the end); otherwise it is text.
func (p *parser) quote(text *strings.Builder, parent kind) {
	p.i++
	if p.eof() {
		text.WriteByte('\'')
		return
	}
	switch c := p.s[p.i]; {
	case c == '\'':
		text.WriteByte('\'')
		p.i++
		return
	case c == '{' || c == '}' || c == '<' || c == '>' || (c == '#' && parent == kindPlural):
	default:
		text.WriteByte('\'')
		return
	}
	text.WriteByte(p.s[p.i])
	p.i++
	for !p.eof() {
		c := p.s[p.i]
		p.i++
		if c != '\'' {
			text.WriteByte(c)
			continue
		}
		if p.eof() || p.s[p.i] != '\'' {
			return
		}
		text.WriteByte('\'')
		p.i++
	}
}

// argument parses "{name}", "{name, number}", or a plural or select, starting at its "{".
func (p *parser) argument(depth int) (part, error) {
	start := p.i
	p.i++
	p.space()
	nameAt := p.i
	name := p.word()
	switch {
	case name == "":
		return part{}, p.errorf("expected an argument name")
	case !validName(name):
		return part{}, unsupported(nameAt, "argument name %q is not [A-Za-z_][A-Za-z0-9_]*", name)
	}
	p.space()
	if p.consume('}') {
		return part{kind: kindArg, text: name}, nil
	}
	if !p.consume(',') {
		return part{}, p.errorf("expected \"}\" or \",\" after argument %s", name)
	}
	p.space()
	typeAt := p.i
	switch typ := p.word(); typ {
	case "number":
		p.space()
		if p.consume(',') {
			return part{}, unsupported(p.i-1, "number styles are not supported")
		}
		if !p.consume('}') {
			return part{}, p.errorf("expected \"}\" after number")
		}
		return part{kind: kindNumber, text: name}, nil
	case "plural", "select":
		if depth+1 > maxDepth {
			return part{}, unsupported(start, "nested too deeply")
		}
		k := kindPlural
		if typ == "select" {
			k = kindSelect
		}
		p.space()
		if !p.consume(',') {
			return part{}, p.errorf("expected \",\" after %s", typ)
		}
		cases, err := p.cases(start, depth, k)
		if err != nil {
			return part{}, err
		}
		return part{kind: k, text: name, cases: cases}, nil
	case "date", "time", "selectordinal":
		return part{}, unsupported(typeAt, "argument type %s is not supported", typ)
	default:
		p.i = typeAt
		return part{}, p.errorf("unknown argument type %q", typ)
	}
}

// cases parses a plural's or select's cases and the "}" closing the argument, which starts at
// byte start.
func (p *parser) cases(start, depth int, k kind) ([]branch, error) {
	var cases []branch
	seen := map[string]bool{}
	for {
		p.space()
		if p.consume('}') {
			break
		}
		at := p.i
		b, err := p.selector(k, len(cases) == 0)
		if err != nil {
			return nil, err
		}
		if seen[b.key] {
			return nil, &Error{Offset: at, Reason: "duplicate case " + b.key}
		}
		seen[b.key] = true
		p.space()
		if !p.consume('{') {
			return nil, p.errorf("expected \"{\" after case %s", b.key)
		}
		b.msg, err = p.message(depth+1, k)
		if err != nil {
			return nil, err
		}
		if !p.consume('}') {
			return nil, p.errorf("unclosed case %s", b.key)
		}
		cases = append(cases, b)
	}
	if !seen["other"] {
		return nil, &Error{Offset: start, Reason: "missing case other"}
	}
	return cases, nil
}

// selector parses a case key: "=N" or a CLDR category in a plural, a word in a select. A plural's
// first word may be ICU's "offset:".
func (p *parser) selector(k kind, first bool) (branch, error) {
	if k == kindPlural && p.consume('=') {
		return p.exact()
	}
	at := p.i
	key := p.word()
	switch {
	case key == "":
		return branch{}, p.errorf("expected a case key")
	case k == kindPlural && first && key == "offset":
		if p.consume(':') {
			return branch{}, unsupported(at, "offset is not supported")
		}
		return branch{}, p.errorf("expected \":\" after offset")
	case k == kindPlural && !pluralKeyword(key):
		return branch{}, unsupported(at, "unknown plural category %q", key)
	case k == kindSelect && !validKey(key):
		return branch{}, unsupported(at, "select key %q is not [A-Za-z0-9_]+", key)
	}
	return branch{key: key}, nil
}

// exact parses the N of a plural's "=N" case: an optional "-", then digits without a leading
// zero.
func (p *parser) exact() (branch, error) {
	start := p.i
	if !p.eof() && (p.s[p.i] == '-' || p.s[p.i] == '+') {
		p.i++
	}
	digitsAt := p.i
	for !p.eof() && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
		p.i++
	}
	text, digits := p.s[start:p.i], p.s[digitsAt:p.i]
	if digits == "" {
		return branch{}, p.errorf("expected an integer after \"=\"")
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n > maxExact || n < -maxExact {
		return branch{}, &Error{Offset: start, Reason: "exact case out of range"}
	}
	if text[0] == '+' || (len(digits) > 1 && digits[0] == '0') || text == "-0" {
		return branch{}, unsupported(start, "exact case =%s is not written as =%d", text, n)
	}
	return branch{key: exactKey(n), exact: n}, nil
}

// word reads an identifier as ICU and FormatJS do: a run of characters that are neither
// White_Space nor Pattern_Syntax.
func (p *parser) word() string {
	start := p.i
	for !p.eof() {
		r, n := utf8.DecodeRuneInString(p.s[p.i:])
		if unicode.Is(unicode.White_Space, r) || unicode.Is(unicode.Pattern_Syntax, r) {
			break
		}
		p.i += n
	}
	return p.s[start:p.i]
}

// space skips Pattern_White_Space, as ICU does between the tokens of an argument.
func (p *parser) space() {
	for !p.eof() {
		r, n := utf8.DecodeRuneInString(p.s[p.i:])
		if !unicode.Is(unicode.Pattern_White_Space, r) {
			return
		}
		p.i += n
	}
}

func (p *parser) consume(c byte) bool {
	if !p.eof() && p.s[p.i] == c {
		p.i++
		return true
	}
	return false
}

// validName reports whether s is an argument name: [A-Za-z_][A-Za-z0-9_]*.
func validName(s string) bool {
	return s != "" && (s[0] < '0' || s[0] > '9') && validKey(s)
}

// validKey reports whether s is a select key: [A-Za-z0-9_]+.
func validKey(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool {
		return r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) < 0
}
