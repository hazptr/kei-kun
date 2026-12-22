package reply

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// CleanText is a text as saved: invalid UTF-8 replaced, NUL removed (Postgres refuses it in
// text), trailing white space trimmed.
func CleanText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	return strings.TrimRightFunc(strings.ReplaceAll(s, "\x00", ""), unicode.IsSpace)
}

// CleanEmbed is e as saved, or the refusal (the zero Msg: none): every text cleaned (CleanText),
// the links trimmed, empty parts dropped (a field without name and value, an author without a
// name, a footer without a text, an image without a link), nil when nothing shows. Refused: a
// field missing its name or its value, more than MaxEmbedFields fields, a text or the whole over
// its limit, a link that is neither http(s) nor starts with one of placeholders, a color past
// MaxEmbedColor.
func CleanEmbed(e *Embed, placeholders ...string) (*Embed, core.Msg) {
	if e == nil {
		return nil, core.Msg{}
	}
	c := Embed{
		Title: CleanText(e.Title), Description: CleanText(e.Description), URL: strings.TrimSpace(e.URL),
		Color: e.Color,
	}
	if c.Color < 0 || c.Color > MaxEmbedColor {
		return nil, msgEmbedColor()
	}
	fields, r := cleanFields(e.Fields)
	if refused(r) {
		return nil, r
	}
	c.Fields = fields
	if a := e.Author; a != nil && CleanText(a.Name) != "" {
		c.Author = &EmbedAuthor{Name: CleanText(a.Name), URL: strings.TrimSpace(a.URL), IconURL: strings.TrimSpace(a.IconURL)}
	}
	if f := e.Footer; f != nil && CleanText(f.Text) != "" {
		c.Footer = &EmbedFooter{Text: CleanText(f.Text), IconURL: strings.TrimSpace(f.IconURL)}
	}
	c.Image, c.Thumbnail = cleanImage(e.Image), cleanImage(e.Thumbnail)
	if c.Empty() {
		return nil, core.Msg{}
	}
	if part, limit, over := c.Over(); over {
		return nil, msgEmbedLong(part, limit)
	}
	for _, link := range c.Links() {
		if !LinkOK(link, placeholders...) {
			return nil, msgEmbedLink(discordfmt.Truncate(link, 100))
		}
	}
	return &c, core.Msg{}
}

// cleanFields are the fields as saved (texts cleaned, empty ones dropped), or the refusal: more
// than MaxEmbedFields, or one with a name and no value or the other way round.
func cleanFields(in []EmbedField) ([]EmbedField, core.Msg) {
	if len(in) > MaxEmbedFields {
		return nil, msgEmbedFieldsFull(MaxEmbedFields)
	}
	var out []EmbedField
	for i, f := range in {
		f = EmbedField{Name: CleanText(f.Name), Value: CleanText(f.Value), Inline: f.Inline}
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
func cleanImage(img *EmbedImage) *EmbedImage {
	if img == nil || strings.TrimSpace(img.URL) == "" {
		return nil
	}
	return &EmbedImage{URL: strings.TrimSpace(img.URL)}
}

func refused(m core.Msg) bool { return m.ID != "" || m.Pattern != "" }

// EncodeEmbed is e as a JSONB column stores it; nil for none.
func EncodeEmbed(e *Embed) ([]byte, error) {
	if e == nil {
		return nil, nil
	}
	b, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("encode embed: %w", err)
	}
	return b, nil
}

// DecodeEmbed is a stored embed (EncodeEmbed); nil for none or one that doesn't read, which the
// owner's CHECK and its own writes rule out.
func DecodeEmbed(raw []byte) *Embed {
	if len(raw) == 0 {
		return nil
	}
	var e Embed
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil
	}
	return &e
}
