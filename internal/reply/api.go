package reply

// The embed a reply may carry (ADR 0016 amendment tags-carl): its wire type, shared by the modules
// that store one and their dashboard sections. tygo turns this file into web/src/api/gen/reply.ts
// (tygo.yaml); it holds only types and constants that go on the wire.

// An embed's limits (Discord's), in UTF-16 code units.
const (
	MaxEmbedTitle       = 256
	MaxEmbedDescription = 4096
	MaxEmbedFields      = 25
	MaxEmbedFieldName   = 256
	MaxEmbedFieldValue  = 1024
	MaxEmbedFooter      = 2048
	MaxEmbedAuthor      = 256
	// MaxEmbedTotal bounds the title, description, field names and values, footer and author
	// together.
	MaxEmbedTotal = 6000
	// MaxEmbedURL is a link's length in bytes.
	MaxEmbedURL = 2048
	// MaxEmbedColor is the largest color, 0xFFFFFF.
	MaxEmbedColor = 0xFFFFFF
)

// Embed is a stored embed: a subset of Discord's embed object, under its names. Its texts and
// links may hold the module's placeholders; a link is http:// or https://, or starts with a
// placeholder. Color 0 is Discord's default.
type Embed struct {
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	URL         string       `json:"url,omitempty"`
	Color       int          `json:"color,omitempty"`
	Fields      []EmbedField `json:"fields,omitempty"`
	Author      *EmbedAuthor `json:"author,omitempty"`
	Footer      *EmbedFooter `json:"footer,omitempty"`
	Image       *EmbedImage  `json:"image,omitempty"`
	Thumbnail   *EmbedImage  `json:"thumbnail,omitempty"`
}

// EmbedField is one field of an Embed: a name and a value, both required.
type EmbedField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

// EmbedAuthor is an Embed's author line: a name (required), its link and icon.
type EmbedAuthor struct {
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"`
	IconURL string `json:"icon_url,omitempty"`
}

// EmbedFooter is an Embed's footer: a text (required) and its icon.
type EmbedFooter struct {
	Text    string `json:"text"`
	IconURL string `json:"icon_url,omitempty"`
}

// EmbedImage is an Embed's image or thumbnail.
type EmbedImage struct {
	URL string `json:"url"`
}
