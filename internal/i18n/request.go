package i18n

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/language"

	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// maxAcceptLanguage bounds the Accept-Language header read, in bytes: a browser sends a few
// tags, the dashboard's app one.
const maxAcceptLanguage = 512

// AcceptLanguage is the tags of an Accept-Language header in the reader's order of preference
// (highest q first, ties in header order), for Printer: the dashboard renders its server text
// in the first shipped one (ADR 0007 §6). Each entry is read on its own, so a malformed one is
// skipped and the rest kept; "*" and q=0 are skipped too. An empty or oversized header gives
// none, so the printer falls back to English.
func AcceptLanguage(header string) []language.Tag {
	if header == "" || len(header) > maxAcceptLanguage {
		return nil
	}
	valid := make([]string, 0, strings.Count(header, ",")+1)
	for entry := range strings.SplitSeq(header, ",") {
		if _, _, err := language.ParseAcceptLanguage(entry); err == nil && strings.TrimSpace(entry) != "" {
			valid = append(valid, entry)
		}
	}
	// ParseAcceptLanguage orders by q, keeping the header's order among equals.
	tags, q, err := language.ParseAcceptLanguage(strings.Join(valid, ","))
	if err != nil {
		return nil
	}
	anyTag := language.Make("mul") // what "*" parses to
	out := make([]language.Tag, 0, len(tags))
	for i, tag := range tags {
		if q[i] > 0 && tag != language.Und && tag != anyTag {
			out = append(out, tag)
		}
	}
	return out
}

// sentenceEnds are the marks that already end a sentence, in the scripts the bot may ship.
const sentenceEnds = ".!?…。！？．"

// Sentence is text, a message this printer rendered, ended as a sentence in the printer's
// locale: trailing white space trimmed, then as it is when empty or ending with sentence
// punctuation, else common.sentence around it (English: a final period), with text passed on as
// Rendered.
func (p *Printer) Sentence(text string) string {
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	if last, _ := utf8.DecodeLastRuneInString(text); text == "" || strings.ContainsRune(sentenceEnds, last) {
		return text
	}
	m := MsgSentence(text)
	return p.Render(string(m.ID), m.Pattern, []msgfmt.Arg{{Name: "text", Value: Rendered(text)}})
}

// Locales picks the printer for each reader of the server's text (ADR 0007 §2, §6). Create it
// with NewLocales; safe for concurrent use.
type Locales struct {
	c *Catalog
}

// NewLocales is the locale picker over c.
func NewLocales(c *Catalog) *Locales {
	return &Locales{c: c}
}

// ForRequest is the printer of a dashboard request: the shipped locales its Accept-Language
// header names (AcceptLanguage), in its order, then English. The pseudo-locale is never picked.
func (l *Locales) ForRequest(r *http.Request) *Printer {
	return l.c.Printer(AcceptLanguage(r.Header.Get("Accept-Language"))...)
}
