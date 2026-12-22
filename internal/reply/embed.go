package reply

import (
	"regexp"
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

// sentLink reports whether a filled-in link is one Discord takes: http(s) with a host part, no
// white space, at most MaxEmbedURL bytes.
func sentLink(s string) bool {
	l := strings.ToLower(s)
	return (strings.HasPrefix(l, "https://") && len(s) > len("https://") ||
		strings.HasPrefix(l, "http://") && len(s) > len("http://")) &&
		len(s) <= MaxEmbedURL && !strings.ContainsFunc(s, isSpace)
}

// Render is e (nil: none) as sent: its texts filled by fill and cut to Discord's limits (the
// description last, so the whole fits), its links filled by fill and dropped when they make no
// link Discord takes, a field or part filled with nothing left out; nil when nothing is left
// (Discord refuses an empty embed).
func Render(e *Embed, fill func(string) string) *discord.Embed {
	if e == nil {
		return nil
	}
	f := filler(fill)
	out := &discord.Embed{Title: f.cut(e.Title, MaxEmbedTitle), URL: f.link(e.URL), Color: e.Color}
	var n [3]int
	out.Fields, n[0] = f.fields(e.Fields)
	out.Author, n[1] = f.author(e.Author)
	out.Footer, n[2] = f.footer(e.Footer)
	out.Image, out.Thumbnail = f.image(e.Image), f.image(e.Thumbnail)
	used := discordfmt.Units(out.Title) + n[0] + n[1] + n[2]
	out.Description = f.cut(e.Description, min(MaxEmbedDescription, max(MaxEmbedTotal-used, 0)))
	if blank(out) {
		return nil
	}
	return out
}

// filler fills an embed's texts and links for Render.
type filler func(string) string

// cut is s filled and cut to n units.
func (f filler) cut(s string, n int) string {
	return discordfmt.Cut(f(s), n, func(s string) string { return s })
}

// link is s filled, or "" when that is no link Discord takes.
func (f filler) link(s string) string {
	if s == "" {
		return ""
	}
	if out := f(s); sentLink(out) {
		return out
	}
	return ""
}

// fields are in as sent, those filled with nothing left out, and their units.
func (f filler) fields(in []EmbedField) ([]discord.EmbedField, int) {
	var (
		out  []discord.EmbedField
		used int
	)
	for _, fl := range in {
		name, value := f.cut(fl.Name, MaxEmbedFieldName), f.cut(fl.Value, MaxEmbedFieldValue)
		if strings.TrimSpace(name) == "" || strings.TrimSpace(value) == "" {
			continue
		}
		inline := fl.Inline
		out = append(out, discord.EmbedField{Name: name, Value: value, Inline: &inline})
		used += discordfmt.Units(name) + discordfmt.Units(value)
	}
	return out, used
}

// author is a as sent (nil when its name fills with nothing), and its units.
func (f filler) author(a *EmbedAuthor) (*discord.EmbedAuthor, int) {
	if a == nil {
		return nil, 0
	}
	name := f.cut(a.Name, MaxEmbedAuthor)
	if strings.TrimSpace(name) == "" {
		return nil, 0
	}
	return &discord.EmbedAuthor{Name: name, URL: f.link(a.URL), IconURL: f.link(a.IconURL)}, discordfmt.Units(name)
}

// footer is ft as sent (nil when its text fills with nothing), and its units.
func (f filler) footer(ft *EmbedFooter) (*discord.EmbedFooter, int) {
	if ft == nil {
		return nil, 0
	}
	text := f.cut(ft.Text, MaxEmbedFooter)
	if strings.TrimSpace(text) == "" {
		return nil, 0
	}
	return &discord.EmbedFooter{Text: text, IconURL: f.link(ft.IconURL)}, discordfmt.Units(text)
}

// image is img as sent; nil when its link fills to none.
func (f filler) image(img *EmbedImage) *discord.EmbedResource {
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

// linkPattern is a link Discord would preview in a message's text, with the <…> around it if any.
var linkPattern = regexp.MustCompile(`(?i)<?https?://[^\s<>]+>?`)

// WrapLinks puts every link of s in <…>, so Discord shows no preview of it, while the message's
// embeds stay (where SUPPRESS_EMBEDS would hide them); one already wrapped stays as it is.
func WrapLinks(s string) string {
	return linkPattern.ReplaceAllStringFunc(s, func(m string) string {
		if strings.HasPrefix(m, "<") && strings.HasSuffix(m, ">") {
			return m
		}
		return "<" + strings.TrimSuffix(strings.TrimPrefix(m, "<"), ">") + ">"
	})
}
