package i18n

import (
	"slices"
	"time"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// Printer renders messages for one reader: in the first locale of its chain that has each
// message, so a partly translated locale mixes in the next language rather than failing. Safe
// for concurrent use.
type Printer struct {
	chain   []*messages
	english *msgfmt.Locale
	// formats are English's Duration formats by message ID (messages.formats).
	formats map[string]map[string]DurationFormat
}

// Printer is the printer whose chain is tags, each matched to a shipped locale (Match) and
// skipped when none is, then English: Printer(reader, server) gives the reader's locale, then
// the server's, then English (ADR 0007 §2).
func (c *Catalog) Printer(tags ...language.Tag) *Printer {
	en := c.byTag["en"]
	p := &Printer{english: en.format, formats: en.formats}
	seen := map[string]bool{}
	add := func(tag language.Tag) {
		key := tag.String()
		if !seen[key] {
			seen[key] = true
			p.chain = append(p.chain, c.byTag[key])
		}
	}
	for _, tag := range tags {
		if m, ok := c.Match(tag); ok {
			add(m)
		}
	}
	add(language.English)
	return p
}

// Tag is the printer's locale: the first of its chain.
func (p *Printer) Tag() language.Tag {
	return p.chain[0].format.Tag()
}

// Text renders m in the first locale of the chain that has it, as Render does with m's ID,
// pattern and arguments; a core.Literal is its text as it is in every locale.
func (p *Printer) Text(m core.Msg) string {
	if m.ID == "" {
		return m.Pattern
	}
	return p.Render(string(m.ID), m.Pattern, msgArgs(m.Args))
}

// List is items, texts of this printer's locale, joined by core.list; "" for none.
func (p *Printer) List(items []string) string {
	if len(items) == 0 {
		return ""
	}
	m := core.Literal(items[len(items)-1])
	for i := len(items) - 2; i >= 0; i-- {
		m = core.MsgList(core.Literal(items[i]), m)
	}
	return p.Text(m)
}

// FieldError renders e's message for an editor (core.FieldError.Render with Text): the setting,
// every other setting and each value named by name (nil: by key and value as written), a list
// of values joined by the locale's core.list, a role or channel ID of the setting named when name
// has a name for it, the result trimmed. Never fails.
func (p *Printer) FieldError(e core.FieldError, name core.Namer) string {
	return e.Render(name, p.Text)
}

// Render renders the message id with args in the first locale of the chain that has it. When
// none has it, pattern (the English source text, as code carries it) renders in English; when
// pattern is empty or doesn't parse, the result is pattern, or id when that is empty too.
// Arguments that need a catalog render from the locale that supplied the outer message on
// (English for pattern), each passed on as Rendered, so the pseudo-locale checks it as a
// message: a core.Quoted as common.quoted, its text escaped as core.Quoted.Escaped escapes it,
// so English reads as the CLI does; a nested core.Msg; a core.Ref as core.Ref.Msg(nil) names it
// (keys and values as written, a list joined by core.list); a time.Duration in its
// placeholder's format as English's metadata declares it (ADR 0007 §7): narrow and long
// through common.duration, value (and a placeholder English doesn't declare) as
// duration.Format writes it; a core.Size through common.size. Never fails; missing and extra
// arguments render as msgfmt.Locale.Format says.
func (p *Printer) Render(id, pattern string, args []msgfmt.Arg) string {
	for i, m := range p.chain {
		if msg, ok := m.byID[id]; ok {
			return m.format.Format(msg, p.argText(p.chain[i:], id, args))
		}
	}
	if pattern == "" {
		return id
	}
	msg, err := msgfmt.Parse(pattern)
	if err != nil {
		return pattern
	}
	return p.english.Format(msg, p.argText(p.chain[len(p.chain)-1:], id, args))
}

// argText is args of the message id with each argument that needs a catalog rendered to text
// in chain, passed on as Rendered: a core.Quoted as common.quoted, a nested core.Msg, a
// core.Ref, a duration and a size. args itself is left as it is.
func (p *Printer) argText(chain []*messages, id string, args []msgfmt.Arg) []msgfmt.Arg {
	var out []msgfmt.Arg
	inner := &Printer{chain: chain, english: p.english, formats: p.formats}
	for i, a := range args {
		var text string
		switch v := a.Value.(type) {
		case core.Quoted:
			text = inner.Text(MsgQuoted(v.Escaped()))
		case core.Msg:
			text = inner.Text(v)
		case core.Ref:
			text = inner.Text(v.Msg(nil))
		case time.Duration:
			text = inner.duration(v, p.formats[id][a.Name])
		case core.Size:
			text = inner.Text(sizeMsg(v))
		default:
			continue
		}
		if out == nil {
			out = slices.Clone(args)
		}
		out[i].Value = Rendered(text)
	}
	if out == nil {
		return args
	}
	return out
}

func msgArgs(args []core.Arg) []msgfmt.Arg {
	out := make([]msgfmt.Arg, len(args))
	for i, a := range args {
		out[i] = msgfmt.Arg{Name: a.Name, Value: a.Value}
	}
	return out
}
