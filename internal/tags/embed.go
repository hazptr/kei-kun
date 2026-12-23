package tags

import (
	"reflect"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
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

// cleanEmbed is reply.CleanEmbed for a tag, whose links may start with a placeholder
// that can fill in a whole link.
func cleanEmbed(e *Embed) (*Embed, core.Msg) {
	return reply.CleanEmbed(e, phAvatar, phArgs, openArgs, openRandom)
}

// equalEmbed reports whether a and b are the same embed (both cleaned; nil is none).
func equalEmbed(a, b *Embed) bool {
	return reflect.DeepEqual(a, b)
}
