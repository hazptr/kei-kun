package tags

import (
	"reflect"
	"slices"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// A tag's embed (ADR 0016 §7): one per tag, reply.Embed, validated against
// Discord's limits on save; the placeholders fill its texts and links as they fill the body
// (render).

// Embed is a tag's embed.
type Embed = reply.Embed

// Body is what a tag posts: its text and its embed (nil: none). One of the two is set.
type Body struct {
	Content string
	Embed   *Embed
}

// cleanFields is b and o as saved, or what refuses them: the rules a new tag and an edit share.
func cleanFields(b Body, o Options, guild snowflake.ID) (Body, Options, webapi.Refusals) {
	b, bad := cleanBody(b)
	o, r := cleanOptions(o, guild)
	bad.Add(fieldRoles, r)
	return b, o, bad
}

// withName is bad after the refusal of a new tag's name, if any: a tag is refused for its name first.
func withName(bad webapi.Refusals, name string) webapi.Refusals {
	if r := nameRefusal(name); refused(r) {
		return slices.Insert(bad, 0, webapi.Refusal{Field: fieldName, Msg: r})
	}
	return bad
}

// cleanBody is b as saved, or what refuses it: the embed cleaned (cleanEmbed) and the content
// (cleanContent), which may be empty only with an embed.
func cleanBody(b Body) (Body, webapi.Refusals) {
	var bad webapi.Refusals
	embed, r := cleanEmbed(b.Embed)
	bad.Add(fieldEmbed, r)
	b = Body{Content: cleanContent(b.Content), Embed: embed}
	if strings.TrimSpace(b.Content) != "" || embed == nil && len(bad) == 0 {
		bad.Add(fieldContent, contentRefusal(b.Content))
	} else {
		b.Content = ""
	}
	return b, bad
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
