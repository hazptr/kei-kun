// Package msgfmt parses and renders the subset of ICU MessageFormat 1 that kei-kun's catalogs use
// (ADR 0007 §4), with CLDR plural rules and number formatting from golang.org/x/text:
//
//   - placeholders "{name}" and "{n, number}";
//   - "{n, plural, =0 {…} one {…} other {…}}" with "#" for the number, "other" required;
//   - "{x, select, a {…} other {…}}", "other" required;
//   - no tags: "<" and ">" are text, so Discord markup ("<t:123:R>", "<@1>") is plain text;
//   - apostrophes as ICU's default mode: two apostrophes are one; one starts quoted text only
//     before "{", "}", "<", ">" (and "#" directly in a plural), up to the next single apostrophe;
//     any other is text, so "don't" needs no escaping;
//   - argument names [A-Za-z_][A-Za-z0-9_]*, select keys [A-Za-z0-9_]+, exact plural cases "=N"
//     with N an integer written without "+" or leading zeros.
//
// Where the subset allows a pattern, it reads as FormatJS's parser reads it with ignoreTag, so a
// message means the same in Go and in the dashboard; numbers follow golang.org/x/text's CLDR 32
// data (ADR 0007, amendments). It is a leaf: it knows no catalog and no other kei-kun package.
package msgfmt

import (
	"strconv"
	"strings"
)

// Message is a parsed pattern. Its zero value is the empty message. A Message is immutable and
// safe for concurrent use.
type Message struct {
	parts []part
}

// Arg is one named argument of a message. How Value renders: a string as it is; an integer or
// float in a "{name}" placeholder in plain decimal, in "{name, number}" and a plural's "#" with
// the locale's digits and grouping; anything else as fmt prints it. The caller turns values that
// need a catalog (durations, quoted text, nested messages) into strings first.
type Arg struct {
	Name  string
	Value any
}

type kind uint8

const (
	kindText   kind = iota // text: literal text
	kindArg                // {name}
	kindNumber             // {name, number}
	kindPlural             // {name, plural, …}
	kindSelect             // {name, select, …}
	kindPound              // # directly inside a plural's case
)

// part is one element of a message: literal text, a placeholder or "#".
type part struct {
	kind  kind
	text  string // the literal for kindText, the argument's name otherwise
	cases []branch
}

// branch is one case of a plural or select.
type branch struct {
	key   string // "one", "other", a select key; "=N" for an exact plural match
	exact int64  // N of "=N"
	msg   []part
}

// String is the message as a pattern in canonical form: no optional whitespace, apostrophes
// quoting only what needs it. Parse(m.String()) gives m back.
func (m *Message) String() string {
	if m == nil {
		return ""
	}
	var b strings.Builder
	writeParts(&b, m.parts, kindText)
	return b.String()
}

func writeParts(b *strings.Builder, parts []part, parent kind) {
	for _, p := range parts {
		switch p.kind {
		case kindText:
			writeText(b, p.text, parent)
		case kindArg:
			b.WriteString("{" + p.text + "}")
		case kindNumber:
			b.WriteString("{" + p.text + ", number}")
		case kindPound:
			b.WriteByte('#')
		case kindPlural, kindSelect:
			b.WriteString("{" + p.text)
			if p.kind == kindPlural {
				b.WriteString(", plural,")
			} else {
				b.WriteString(", select,")
			}
			for _, c := range p.cases {
				b.WriteString(" " + c.key + " {")
				writeParts(b, c.msg, p.kind)
				b.WriteByte('}')
			}
			b.WriteByte('}')
		}
	}
}

// writeText writes literal text, quoting runs of syntax characters and doubling every
// apostrophe, so the text can't start a quote or an argument however it is followed.
func writeText(b *strings.Builder, s string, parent kind) {
	quoted := false
	for i := range len(s) {
		c := s[i]
		special := c == '{' || c == '}' || (c == '#' && parent == kindPlural)
		switch {
		case c == '\'':
			b.WriteString("''")
		case special && !quoted:
			b.WriteByte('\'')
			b.WriteByte(c)
			quoted = true
		case special:
			b.WriteByte(c)
		default:
			if quoted {
				b.WriteByte('\'')
				quoted = false
			}
			b.WriteByte(c)
		}
	}
	if quoted {
		b.WriteByte('\'')
	}
}

// pluralKeyword reports whether s is one of CLDR's plural categories, the keys a plural may
// use besides "=N".
func pluralKeyword(s string) bool {
	switch s {
	case "zero", "one", "two", "few", "many", "other":
		return true
	}
	return false
}

func exactKey(n int64) string { return "=" + strconv.FormatInt(n, 10) }

// Kind is how a placeholder uses its argument.
type Kind uint8

// The kinds of placeholder.
const (
	Plain  Kind = iota + 1 // {name}
	Number                 // {name, number}
	Plural                 // {name, plural, …}
	Select                 // {name, select, …}
)

// Placeholder is one use of an argument in a message.
type Placeholder struct {
	Name  string
	Kind  Kind
	Cases []string // a plural's or select's case keys ("=0", "one", "other", …), in pattern order
}

// Placeholders lists m's placeholders in pattern order, each plural or select before those
// nested in its cases; a name used twice is listed twice.
func (m *Message) Placeholders() []Placeholder {
	var out []Placeholder
	var walk func(parts []part)
	walk = func(parts []part) {
		for _, p := range parts {
			ph := Placeholder{Name: p.text}
			switch p.kind {
			case kindArg:
				ph.Kind = Plain
			case kindNumber:
				ph.Kind = Number
			case kindPlural, kindSelect:
				ph.Kind = Select
				if p.kind == kindPlural {
					ph.Kind = Plural
				}
				for _, c := range p.cases {
					ph.Cases = append(ph.Cases, c.key)
				}
			default:
				continue
			}
			out = append(out, ph)
			for _, c := range p.cases {
				walk(c.msg)
			}
		}
	}
	if m != nil {
		walk(m.parts)
	}
	return out
}

// MapText returns a copy of m whose literal text is passed through f, keeping every placeholder,
// plural, select and "#" as it is. f is called once per sequence of parts (the message, then each
// case of a plural or select, outermost first) with the texts between that sequence's
// placeholders: texts[0] before the first, texts[len-1] after the last, "" where two are
// adjacent, so len(texts) is one more than the placeholders in the sequence. Missing results
// count as "" and extra ones are ignored.
func (m *Message) MapText(f func(texts []string) []string) *Message {
	if m == nil {
		return &Message{}
	}
	return &Message{parts: mapText(m.parts, f)}
}

// Surround returns a copy of m with before and after added as literal text around it.
func (m *Message) Surround(before, after string) *Message {
	var parts []part
	if m != nil {
		parts = m.parts
	}
	out := make([]part, 0, len(parts)+2)
	out = appendText(out, before)
	for _, p := range parts {
		if p.kind == kindText {
			out = appendText(out, p.text)
		} else {
			out = append(out, p)
		}
	}
	return &Message{parts: appendText(out, after)}
}

// appendText adds text to parts, joined to a text part that ends them, as Parse would read it.
func appendText(parts []part, text string) []part {
	switch {
	case text == "":
		return parts
	case len(parts) > 0 && parts[len(parts)-1].kind == kindText:
		parts[len(parts)-1].text += text
		return parts
	default:
		return append(parts, part{kind: kindText, text: text})
	}
}

func mapText(parts []part, f func([]string) []string) []part {
	texts := []string{""}
	for _, p := range parts {
		if p.kind == kindText {
			texts[len(texts)-1] += p.text
		} else {
			texts = append(texts, "")
		}
	}
	mapped := f(texts)
	text := func(i int) []part {
		if i < len(mapped) && mapped[i] != "" {
			return []part{{kind: kindText, text: mapped[i]}}
		}
		return nil
	}
	out := text(0)
	i := 0
	for _, p := range parts {
		if p.kind == kindText {
			continue
		}
		if p.cases != nil {
			cases := make([]branch, len(p.cases))
			for j, c := range p.cases {
				cases[j] = branch{key: c.key, exact: c.exact, msg: mapText(c.msg, f)}
			}
			p.cases = cases
		}
		i++
		out = append(out, p)
		out = append(out, text(i)...)
	}
	return out
}
