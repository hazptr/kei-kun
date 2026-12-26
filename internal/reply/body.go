package reply

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// maxPreview is how many characters of a body a list row carries.
const maxPreview = 200

// Body is a post staff wrote: a text, an embed, or both. It pings nobody and nothing in it is
// filled in. The JSON keys are part of what Sum hashes, which is stored.
type Body struct {
	Content string `json:"content,omitempty"`
	Embed   *Embed `json:"embed,omitempty"`
}

// Sum identifies the body: two bodies with the same sum post the same.
func (b Body) Sum() string {
	raw, err := json.Marshal(b)
	if err != nil { // strings, numbers and booleans always encode
		return ""
	}
	return hash(string(raw))
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}

// Embeds are the body's embeds as sent; empty for a text.
func (b Body) Embeds() []discord.Embed {
	same := func(s string) string { return s }
	e := Render(b.Embed, Fill{Text: same, Plain: same, Link: same})
	if e == nil {
		return []discord.Embed{}
	}
	return []discord.Embed{*e}
}

// Create is the body's post: it pings nobody, and Discord answers a second post with the same
// nonce within its window with the first one's message.
func (b Body) Create(nonce string) discord.MessageCreate {
	return discord.MessageCreate{
		Content: b.Content, Embeds: b.Embeds(), AllowedMentions: &discord.AllowedMentions{},
		Nonce: nonce, EnforceNonce: true,
	}
}

// Update is the edit that makes a post show the body, whatever it showed before.
func (b Body) Update() discord.MessageUpdate {
	content, embeds := b.Content, b.Embeds()
	return discord.MessageUpdate{Content: &content, Embeds: &embeds, AllowedMentions: &discord.AllowedMentions{}}
}

// customEmoji matches a custom emoji in a text.
var customEmoji = regexp.MustCompile(`<a?:(\w+):\d+>`)

// Match identifies a posted body by what Discord gives back: a text by itself, as its embeds are
// its links' previews, some of them of the type rich; an embed by its texts and its pictures'
// links without their query, which Discord signs anew. White space, which Discord trims, is left
// out, and a custom emoji is its name: one the bot can't use comes back as ":name:".
func Match(content string, embeds []discord.Embed) string {
	var parts []string
	add := func(s ...string) {
		for _, s := range s {
			s = customEmoji.ReplaceAllString(s, ":$1:")
			parts = append(parts, strings.Join(strings.Fields(s), ""))
		}
	}
	add(content)
	if content != "" {
		embeds = nil
	}
	for i := range embeds {
		e := &embeds[i]
		if e.Type != discord.EmbedTypeRich && e.Type != "" {
			continue // none of the body's: those are rich
		}
		add(e.Title, e.Description)
		for _, f := range e.Fields {
			add(f.Name, f.Value)
		}
		if e.Author != nil {
			add(e.Author.Name)
		}
		if e.Footer != nil {
			add(e.Footer.Text)
		}
		for _, r := range []*discord.EmbedResource{e.Image, e.Thumbnail} {
			if r != nil {
				add(withoutQuery(r.URL))
			}
		}
	}
	return hash(strings.Join(parts, "\x00"))
}

func withoutQuery(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	return u.Host + u.Path
}

// Match is Match of the body as sent.
func (b Body) Match() string { return Match(b.Content, b.Embeds()) }

// IsPost reports whether m is a message the bot (self) posted by itself: no answer to a message or
// an interaction, and no webhook's.
func IsPost(m *discord.Message, self snowflake.ID) bool {
	return m.Author.ID == self && m.Type == discord.MessageTypeDefault && m.MessageReference == nil &&
		m.WebhookID == nil && m.InteractionMetadata == nil
}

// Preview is the body's first text on one line, the title aside: the content, else the
// description, the first field, the author, the footer or a picture's link.
func (b Body) Preview() string {
	texts := []string{b.Content}
	if e := b.Embed; e != nil {
		texts = append(texts, e.Description)
		for _, f := range e.Fields {
			texts = append(texts, f.Name+": "+f.Value)
		}
		if e.Author != nil {
			texts = append(texts, e.Author.Name)
		}
		if e.Footer != nil {
			texts = append(texts, e.Footer.Text)
		}
		for _, img := range []*EmbedImage{e.Image, e.Thumbnail} {
			if img != nil {
				texts = append(texts, img.URL)
			}
		}
	}
	for _, s := range texts {
		if s = strings.Join(strings.Fields(s), " "); s != "" {
			return discordfmt.Truncate(s, maxPreview)
		}
	}
	return ""
}
