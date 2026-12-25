// Package msgtext reads the text of a Discord message as it looks there: paragraphs of plain, struck
// and covered text, emoji and other people's quoted words, without the signs of the markup and with
// mentions as names (docs/cards.md#quotes). It is pure: names come from the Names it is given. What a
// spoiler hides never leaves the package, only that something is covered and about how long it is.
package msgtext

import (
	"slices"
	"strings"
	"unicode"

	"github.com/disgoorg/snowflake/v2"
)

const (
	// MaxEmoji is the most custom emoji of a text that are shown as pictures.
	MaxEmoji = 20
	// maxCovered is the longest a spoiler is told to be, in characters: about a line.
	maxCovered = 24
)

// Text is a message's text: its lines, without empty ones at the ends and never two in a row.
type Text []Paragraph

// Paragraph is a line of a message, empty for a blank one.
type Paragraph struct {
	// Quoted: the line was quoted with ">", so it may be someone else's words.
	Quoted bool
	Spans  []Span
}

// Span is a piece of a line in one look.
type Span struct {
	// Text is what the piece says; a custom emoji's is ":name:", covered text's is empty.
	Text string
	// Emoji is the custom emoji the piece is, 0 for text.
	Emoji  snowflake.ID
	Struck bool
	// Covered is how many characters a spoiler hides here, maxCovered at most; 0 for a piece in the open.
	Covered int
}

// Names finds what mentions name, false for what the reader of the text may not know or isn't there.
type Names interface {
	User(id snowflake.ID) (string, bool)
	Role(id snowflake.ID) (string, bool)
	Channel(id snowflake.ID) (string, bool)
}

// Words are the names Discord itself gives, in the language of the text's reader.
type Words struct {
	Unknown string // a mention without a name, after its "@" or "#"
	// The server's own pages: "Channels & Roles" and so on, after their "#".
	Customize, Browse, Guide, LinkedRoles string
}

// Emoji are the custom emoji to show as pictures: the first MaxEmoji different ones in the open.
func (t Text) Emoji() []snowflake.ID {
	var out []snowflake.ID
	for _, p := range t {
		for _, s := range p.Spans {
			if s.Emoji != 0 && !slices.Contains(out, s.Emoji) {
				if out = append(out, s.Emoji); len(out) == MaxEmoji {
					return out
				}
			}
		}
	}
	return out
}

// Describe is t in plain characters, for those who can't see it drawn: spoiler stands for covered
// text, struck and quoted text keep their signs, without which they would say something else.
func (t Text) Describe(spoiler string) string {
	var b strings.Builder
	for i, p := range t {
		if i > 0 {
			b.WriteByte('\n')
		}
		if p.Quoted {
			b.WriteString("> ")
		}
		for _, s := range p.Spans {
			text := s.Text
			if s.Covered > 0 {
				text = spoiler
			}
			if s.Struck {
				text = "~~" + text + "~~"
			}
			b.WriteString(text)
		}
	}
	return b.String()
}

// Blank reports a character that shows nothing but takes room: white space and the fillers used for
// empty names.
func Blank(r rune) bool {
	switch r {
	case 0x115f, 0x1160, 0x2800, 0x3164, 0xffa0:
		return true
	}
	return unicode.IsSpace(r)
}

// Direction reports a character that shows nothing but sets the direction of those beside, after or inside it.
func Direction(r rune) bool { return unicode.Is(unicode.Bidi_Control, r) }

// empty reports whether p shows nothing.
func (p *Paragraph) empty() bool {
	return !slices.ContainsFunc(p.Spans, func(s Span) bool {
		return s.Covered > 0 || s.Emoji != 0 ||
			strings.ContainsFunc(s.Text, func(r rune) bool { return !Blank(r) && !unicode.In(r, unicode.M, unicode.C) })
	})
}

// tidy is t without blank lines at its ends or in a row.
func (t Text) tidy() Text {
	out := t[:0]
	for _, p := range t {
		if p.empty() {
			if len(out) == 0 || out[len(out)-1].Spans == nil {
				continue
			}
			p.Spans = nil
		}
		out = append(out, p)
	}
	if n := len(out); n > 0 && out[n-1].Spans == nil {
		out = out[:n-1]
	}
	return out
}
