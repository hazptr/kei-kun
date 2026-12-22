package tags

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/reply"
)

// A tag's embed (ADR 0016 amendment tags-carl): one per tag, reply.Embed, validated against
// Discord's limits on save; the placeholders fill its texts and links as they fill the body
// (render).

// Embed is a tag's embed.
type Embed = reply.Embed

// Body is what a tag posts: its text and its embed (nil: none). One of the two is set.
type Body struct {
	Content string
	Embed   *Embed
}

// cleanBody is b as saved, or the refusal: the content cleaned (cleanContent), the embed cleaned
// (cleanEmbed), and content that may be empty only with an embed.
func cleanBody(b Body) (Body, core.Msg) {
	b.Content = cleanContent(b.Content)
	e, r := cleanEmbed(b.Embed)
	if refused(r) {
		return Body{}, r
	}
	b.Embed = e
	if e != nil && strings.TrimSpace(b.Content) == "" {
		return Body{Embed: e}, core.Msg{}
	}
	if r := contentRefusal(b.Content); refused(r) {
		return Body{}, r
	}
	return b, core.Msg{}
}

// cleanEmbed is e as saved, or the refusal: every text cleaned as a body is (trailing white
// space trimmed, NUL removed), the links trimmed, empty parts dropped (a field without name and
// value, an author without a name, a footer without a text, an image without a link), nil when
// nothing shows. Refused: a field missing its name or its value, more than MaxEmbedFields
// fields, a text or the whole over its limit, a link that is neither http(s) nor starts with
// {avatar} or {args}, a color past 0xFFFFFF.
func cleanEmbed(e *Embed) (*Embed, core.Msg) {
	if e == nil {
		return nil, core.Msg{}
	}
	c := Embed{
		Title: cleanContent(e.Title), Description: cleanContent(e.Description), URL: strings.TrimSpace(e.URL),
		Color: e.Color,
	}
	if c.Color < 0 || c.Color > reply.MaxEmbedColor {
		return nil, msgEmbedColor()
	}
	fields, r := cleanFields(e.Fields)
	if refused(r) {
		return nil, r
	}
	c.Fields = fields
	if a := e.Author; a != nil && cleanContent(a.Name) != "" {
		c.Author = &reply.EmbedAuthor{Name: cleanContent(a.Name), URL: strings.TrimSpace(a.URL), IconURL: strings.TrimSpace(a.IconURL)}
	}
	if f := e.Footer; f != nil && cleanContent(f.Text) != "" {
		c.Footer = &reply.EmbedFooter{Text: cleanContent(f.Text), IconURL: strings.TrimSpace(f.IconURL)}
	}
	c.Image, c.Thumbnail = cleanImage(e.Image), cleanImage(e.Thumbnail)
	if c.Empty() {
		return nil, core.Msg{}
	}
	if part, limit, over := c.Over(); over {
		return nil, msgEmbedLong(part, limit)
	}
	for _, link := range c.Links() {
		if !reply.LinkOK(link, phAvatar, phArgs) {
			return nil, msgEmbedLink(discordfmt.Truncate(link, 100))
		}
	}
	return &c, core.Msg{}
}

// cleanFields are the fields as saved (texts cleaned, empty ones dropped), or the refusal: more
// than MaxEmbedFields, or one with a name and no value or the other way round.
func cleanFields(in []reply.EmbedField) ([]reply.EmbedField, core.Msg) {
	if len(in) > reply.MaxEmbedFields {
		return nil, msgEmbedFieldsFull(reply.MaxEmbedFields)
	}
	var out []reply.EmbedField
	for i, f := range in {
		f = reply.EmbedField{Name: cleanContent(f.Name), Value: cleanContent(f.Value), Inline: f.Inline}
		if f.Name == "" && f.Value == "" {
			continue
		}
		if f.Name == "" || f.Value == "" {
			return nil, msgEmbedFieldEmpty(i + 1)
		}
		out = append(out, f)
	}
	return out, core.Msg{}
}

// cleanImage is an image or thumbnail as saved: nil without a link.
func cleanImage(img *reply.EmbedImage) *reply.EmbedImage {
	if img == nil || strings.TrimSpace(img.URL) == "" {
		return nil
	}
	return &reply.EmbedImage{URL: strings.TrimSpace(img.URL)}
}

// equalEmbed reports whether a and b are the same embed (both cleaned; nil is none).
func equalEmbed(a, b *Embed) bool {
	return reflect.DeepEqual(a, b)
}

// embedJSON is e as the database stores it; nil for none.
func embedJSON(e *Embed) ([]byte, error) {
	if e == nil {
		return nil, nil
	}
	b, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("encode embed: %w", err)
	}
	return b, nil
}

// storedEmbed is a stored embed; nil for none or one that doesn't read (the CHECK keeps it an
// object, and only this package writes it).
func storedEmbed(raw []byte) *Embed {
	if len(raw) == 0 {
		return nil
	}
	var e Embed
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil
	}
	return &e
}
