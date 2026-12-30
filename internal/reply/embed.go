package reply

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// Empty reports whether e shows nothing: no title, description, field, author, footer, image or
// thumbnail (a color or a link alone show nothing).
func (e *Embed) Empty() bool {
	return e.Title == "" && e.Description == "" && len(e.Fields) == 0 && e.Author == nil && e.Footer == nil &&
		e.Image == nil && e.Thumbnail == nil
}

// The parts Over names.
const (
	PartTitle       = "title"
	PartDescription = "description"
	PartFieldName   = "field_name"
	PartFieldValue  = "field_value"
	PartFooter      = "footer"
	PartAuthor      = "author"
	PartTotal       = "total"
)

// Over names the first text of e over its limit and that limit, then the whole (PartTotal) over
// MaxEmbedTotal; ok is false when every part fits.
func (e *Embed) Over() (part string, limit int, ok bool) {
	type text struct {
		s, part string
		limit   int
	}
	texts := []text{{e.Title, PartTitle, MaxEmbedTitle}, {e.Description, PartDescription, MaxEmbedDescription}}
	for _, f := range e.Fields {
		texts = append(texts, text{f.Name, PartFieldName, MaxEmbedFieldName}, text{f.Value, PartFieldValue, MaxEmbedFieldValue})
	}
	if e.Footer != nil {
		texts = append(texts, text{e.Footer.Text, PartFooter, MaxEmbedFooter})
	}
	if e.Author != nil {
		texts = append(texts, text{e.Author.Name, PartAuthor, MaxEmbedAuthor})
	}
	total := 0
	for _, t := range texts {
		n := discordfmt.Units(t.s)
		if n > t.limit {
			return t.part, t.limit, true
		}
		total += n
	}
	if total > MaxEmbedTotal {
		return PartTotal, MaxEmbedTotal, true
	}
	return "", 0, false
}

// Links are e's links that are set.
func (e *Embed) Links() []string {
	var out []string
	add := func(s string) {
		if s != "" {
			out = append(out, s)
		}
	}
	add(e.URL)
	if e.Author != nil {
		add(e.Author.URL)
		add(e.Author.IconURL)
	}
	if e.Footer != nil {
		add(e.Footer.IconURL)
	}
	if e.Image != nil {
		add(e.Image.URL)
	}
	if e.Thumbnail != nil {
		add(e.Thumbnail.URL)
	}
	return out
}

// Texts are e's texts and links, which placeholders may fill; none for nil.
func (e *Embed) Texts() []string {
	if e == nil {
		return nil
	}
	out := append([]string{e.Title, e.Description}, e.Links()...)
	for _, f := range e.Fields {
		out = append(out, f.Name, f.Value)
	}
	if e.Footer != nil {
		out = append(out, e.Footer.Text)
	}
	if e.Author != nil {
		out = append(out, e.Author.Name)
	}
	return out
}

// LinkOK reports whether a stored link may be saved: http:// or https:// (in any case), or one of
// placeholders first, with no white space, at most MaxEmbedURL bytes.
func LinkOK(s string, placeholders ...string) bool {
	if len(s) > MaxEmbedURL || strings.ContainsFunc(s, isSpace) {
		return false
	}
	if l := strings.ToLower(s); strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") {
		return true
	}
	for _, p := range placeholders {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func isSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' }

// sentLink reports whether a filled-in link is one Discord takes: an http(s) URL that parses,
// with a host, no white space and no backslash (escaped or not), at most MaxEmbedURL bytes. A
// link Discord would refuse fails the whole message, so Render drops it instead.
func sentLink(s string) bool {
	l := strings.ToLower(s)
	if len(s) > MaxEmbedURL || strings.ContainsFunc(s, isSpace) || strings.Contains(s, `\`) ||
		strings.Contains(l, "%5c") {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.Hostname() != ""
}

// Fill is what fills an embed's texts: Text those Discord shows Markdown in, Plain the author's name
// and the footer's text, which show none, Link its links.
type Fill struct {
	Text, Plain, Link func(string) string
}

// Render is e (nil: none) as sent: its texts filled by fill and cut to Discord's limits, each to
// its own and to what is left of the 6,000 total, in the order title, author, footer, fields,
// description (fields stop once the total is spent), its links filled and dropped when they make no
// link Discord takes, a field or part filled with nothing left out; nil when nothing is left
// (Discord refuses an empty embed).
func Render(e *Embed, fill Fill) *discord.Embed {
	if e == nil {
		return nil
	}
	f := &filler{Fill: fill, left: MaxEmbedTotal}
	out := &discord.Embed{Title: f.cut(e.Title, MaxEmbedTitle), URL: f.link(e.URL), Color: e.Color}
	out.Author = f.author(e.Author)
	out.Footer = f.footer(e.Footer)
	out.Fields = f.fields(e.Fields)
	out.Description = f.cut(e.Description, MaxEmbedDescription)
	out.Image, out.Thumbnail = f.image(e.Image), f.image(e.Thumbnail)
	if blank(out) {
		return nil
	}
	return out
}

// filler fills an embed's texts and links for Render, keeping the units left of the embed's
// total (MaxEmbedTotal): each text is cut to its own limit or what is left, whichever is less,
// in the order Render fills them (title, author, footer, fields, description).
type filler struct {
	Fill
	left int
}

// cut is s filled as a text with Markdown, and fitted.
func (f *filler) cut(s string, n int) string { return f.fit(f.Text, s, n) }

// fit is s filled by fill and cut to n units or what is left of the total; "" once nothing is.
func (f *filler) fit(fill func(string) string, s string, n int) string {
	n = min(n, f.left)
	if n <= 0 {
		return ""
	}
	out := discordfmt.Cut(fill(s), n, func(s string) string { return s })
	f.left -= discordfmt.Units(out)
	return out
}

// link is s filled, or "" when that is no link Discord takes.
func (f *filler) link(s string) string {
	if s == "" {
		return ""
	}
	if out := f.Link(s); sentLink(out) {
		return out
	}
	return ""
}

// fields are in as sent: those filled with nothing left out, and none once the total is spent
// (a field's name is never cut to nothing while its value shows).
func (f *filler) fields(in []EmbedField) []discord.EmbedField {
	var out []discord.EmbedField
	for _, fl := range in {
		if f.left < 2 {
			break
		}
		save := f.left
		name := f.cut(fl.Name, MaxEmbedFieldName)
		value := f.cut(fl.Value, MaxEmbedFieldValue)
		if strings.TrimSpace(name) == "" || strings.TrimSpace(value) == "" {
			f.left = save
			continue
		}
		inline := fl.Inline
		out = append(out, discord.EmbedField{Name: name, Value: value, Inline: &inline})
	}
	return out
}

// author is a as sent; nil when its name fills with nothing.
func (f *filler) author(a *EmbedAuthor) *discord.EmbedAuthor {
	if a == nil {
		return nil
	}
	save := f.left
	name := f.fit(f.Plain, a.Name, MaxEmbedAuthor)
	if strings.TrimSpace(name) == "" {
		f.left = save
		return nil
	}
	return &discord.EmbedAuthor{Name: name, URL: f.link(a.URL), IconURL: f.link(a.IconURL)}
}

// footer is ft as sent; nil when its text fills with nothing.
func (f *filler) footer(ft *EmbedFooter) *discord.EmbedFooter {
	if ft == nil {
		return nil
	}
	save := f.left
	text := f.fit(f.Plain, ft.Text, MaxEmbedFooter)
	if strings.TrimSpace(text) == "" {
		f.left = save
		return nil
	}
	return &discord.EmbedFooter{Text: text, IconURL: f.link(ft.IconURL)}
}

// image is img as sent; nil when its link fills to none.
func (f *filler) image(img *EmbedImage) *discord.EmbedResource {
	if img == nil {
		return nil
	}
	if u := f.link(img.URL); u != "" {
		return &discord.EmbedResource{URL: u}
	}
	return nil
}

// blank reports whether a rendered embed shows nothing.
func blank(out *discord.Embed) bool {
	return strings.TrimSpace(out.Title) == "" && strings.TrimSpace(out.Description) == "" && len(out.Fields) == 0 &&
		out.Author == nil && out.Footer == nil && out.Image == nil && out.Thumbnail == nil
}

// linkPattern is a link Discord would preview in a message's text, with the <…> around it if any, or code, whose
// links it shows as text.
var linkPattern = regexp.MustCompile("(?is)```.+?```|``.+?``|`[^`]+`|<?https?://[^\\s<>]+>?")

// WrapLinks puts every link of s in <…>, so Discord shows no preview of it, while the message's
// embeds stay (where SUPPRESS_EMBEDS would hide them); one already wrapped stays as it is.
func WrapLinks(s string) string { return WrapNewLinks(s, "") }

// WrapNewLinks is WrapLinks for the links of s that template, the text s was made from, doesn't
// hold.
func WrapNewLinks(s, template string) string {
	var own []string
	eachLink(template, func(_, link string, _ bool) { own = append(own, link) })
	var b strings.Builder
	b.WriteString(eachLink(s, func(before, link string, wrapped bool) {
		b.WriteString(before)
		if !wrapped && !slices.Contains(own, link) {
			link = "<" + link + ">"
		}
		b.WriteString(link)
	}))
	return b.String()
}

// eachLink calls f with each link of s outside code, <…> included when it is wrapped, and the text between it and
// the one before. A < or > right at a link that isn't one of a pair is dropped. It returns the text after the last.
func eachLink(s string, f func(before, link string, wrapped bool)) (rest string) {
	done, from := 0, 0 // what f was given, and where to search on
	for {
		at := linkPattern.FindStringIndex(s[from:])
		if at == nil {
			return s[done:]
		}
		start, end := from+at[0], from+at[1]
		m := s[start:end]
		switch {
		case m[0] == '`':
			from = end
			continue
		case strings.HasPrefix(m, "<") && strings.HasSuffix(m, ">"):
			f(s[done:start], m, true)
		default:
			m = strings.TrimPrefix(m, "<")
			link := linkAt(s[:start], strings.TrimSuffix(m, ">"))
			f(s[done:start], link, false)
			if m != link+">" {
				end -= len(m) - len(link)
			}
		}
		done, from = end, end
	}
}

// linkAt is the link m starts with, m being without a space and before what stands ahead of it, as Discord
// has it: in [text](link) all up to the closing bracket; else without punctuation at its end, a closing bracket it
// didn't open, and marks of emphasis: those that begin right before it, and any *, as hardly an address ends in one.
func linkAt(before, m string) string {
	if strings.HasSuffix(before, "](") {
		if end := unopened(m); end >= 0 {
			return m[:end]
		}
	}
	m, _, _ = strings.Cut(m, "](") // a link as the text of another
	marks := []byte(before[len(strings.TrimRight(before, "*_~|")):])
	slices.Reverse(marks)
	for {
		was := m
		m = strings.TrimRight(m, `.,:;"']*`)
		if strings.HasSuffix(m, ")") && strings.Count(m, ")") > strings.Count(m, "(") {
			m = m[:len(m)-1]
		}
		for n := len(marks); n > 0; n-- {
			if cut, ok := strings.CutSuffix(m, string(marks[:n])); ok {
				m, marks = cut, marks[n:]
				break
			}
		}
		if m == was {
			return m
		}
	}
}

// unopened is where the first closing bracket is that m doesn't open; -1 for none.
func unopened(m string) int {
	open := 0
	for i, r := range m {
		switch r {
		case '(':
			open++
		case ')':
			open--
			if open < 0 {
				return i
			}
		}
	}
	return -1
}

// Shown is what a message of text and e (nil: none) shows, for a reader of plain text: the text, then the
// embed's title, description and fields, a part a line.
func Shown(text string, e *discord.Embed) string {
	parts := []string{text}
	if e != nil {
		parts = append(parts, e.Title, e.Description)
		for _, f := range e.Fields {
			parts = append(parts, f.Name, f.Value)
		}
	}
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "\n")
}
