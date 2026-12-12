package i18n

import (
	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// Printer renders messages for one reader: in the first locale of its chain that has each
// message, so a partly translated locale mixes in the next language rather than failing. Safe
// for concurrent use.
type Printer struct {
	chain   []*messages
	english *msgfmt.Locale
}

// Printer is the printer whose chain is tags, each matched to a shipped locale (Match) and
// skipped when none is, then English: Printer(reader, server) gives the reader's locale, then
// the server's, then English (ADR 0007 §2).
func (c *Catalog) Printer(tags ...language.Tag) *Printer {
	p := &Printer{english: c.byTag["en"].format}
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

// Render renders the message id with args in the first locale of the chain that has it. When
// none has it, pattern (the English source text, as code carries it) renders in English; when
// pattern is empty or doesn't parse, the result is pattern, or id when that is empty too.
// Never fails; missing and extra arguments render as msgfmt.Locale.Format says.
func (p *Printer) Render(id, pattern string, args []msgfmt.Arg) string {
	for _, m := range p.chain {
		if msg, ok := m.byID[id]; ok {
			return m.format.Format(msg, args)
		}
	}
	if pattern == "" {
		return id
	}
	msg, err := msgfmt.Parse(pattern)
	if err != nil {
		return pattern
	}
	return p.english.Format(msg, args)
}
