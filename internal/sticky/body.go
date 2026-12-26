package sticky

import (
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// A sticky's body and fields: the checks on save and the messages built from them (pure).

// The bounds of a sticky's quiet time.
const (
	minQuiet = 5 * time.Second
	maxQuiet = 10 * time.Minute
)

// body is what a sticky posts: a text, or an embed (Content "").
type body reply.Body

func (b body) sum() string             { return reply.Body(b).Sum() }
func (b body) embeds() []discord.Embed { return reply.Body(b).Embeds() }
func (b body) match() string           { return reply.Body(b).Match() }
func (b body) preview() string         { return reply.Body(b).Preview() }

// create is the body's post: it notifies nobody.
func (b body) create(nonce string) discord.MessageCreate {
	m := reply.Body(b).Create(nonce)
	m.Flags = discord.MessageFlagSuppressNotifications
	return m
}

// update is the edit that makes a copy show the body, whichever kind it showed before.
func (b body) update() discord.MessageUpdate { return reply.Body(b).Update() }

// isCopy reports whether m is a post of the bot's (self) that the body hashed as want made, and no
// other message with the same text: an answer to a message or an interaction, or another feature's
// post, which isn't silent.
func isCopy(m *discord.Message, self snowflake.ID, want string) bool {
	return reply.IsPost(m, self) && m.Flags.Has(discord.MessageFlagSuppressNotifications) &&
		reply.Match(m.Content, m.Embeds) == want
}

// kind is what the body posts.
func (b body) kind() Kind {
	if b.Embed != nil {
		return KindEmbed
	}
	return KindText
}

// fields are what an editor sets on a sticky.
type fields struct {
	body    body
	quiet   time.Duration
	every   int
	enabled bool
}

// The fields a refusal names, as CreateSticky and Input have them on the wire.
const (
	fieldChannel = "channelId"
	fieldKind    = "kind"
	fieldContent = "content"
	fieldEmbed   = "embed"
	fieldQuiet   = "quiet"
	fieldEvery   = "every"
)

// clean is in as saved, with every refusal of its fields.
func clean(in *Input) (fields, webapi.Refusals) {
	f := fields{every: in.Every, enabled: in.Enabled}
	var bad webapi.Refusals
	f.body = cleanBody(in, &bad)
	d, err := duration.Parse(strings.TrimSpace(in.Quiet))
	if err != nil || d < minQuiet || d > maxQuiet || d%time.Second != 0 {
		bad.Add(fieldQuiet, msgQuietInvalid(minQuiet, maxQuiet))
	}
	f.quiet = d
	if in.Every < MinEvery || in.Every > MaxEvery {
		bad.Add(fieldEvery, msgEveryInvalid(MinEvery, MaxEvery))
	}
	return f, bad
}

// cleanBody is what in posts; the other kind's field is refused rather than dropped.
func cleanBody(in *Input, bad *webapi.Refusals) body {
	var b body
	switch in.Kind {
	case KindText:
		b.Content = reply.CleanText(in.Content)
		switch {
		case strings.TrimSpace(b.Content) == "":
			bad.Add(fieldContent, msgContentEmpty())
		case discordfmt.Units(b.Content) > MaxContent:
			bad.Add(fieldContent, msgContentLong(MaxContent))
		}
		if in.Embed != nil {
			bad.Add(fieldEmbed, msgEmbedUnused())
		}
	case KindEmbed:
		if in.Content != "" {
			bad.Add(fieldContent, msgContentUnused())
		}
		e, msg := reply.CleanEmbed(in.Embed)
		bad.Add(fieldEmbed, msg)
		// A link CleanEmbed takes can still be one Render drops, leaving nothing to post.
		if b.Embed = e; len(*bad) == 0 && len(b.embeds()) == 0 {
			bad.Add(fieldEmbed, msgEmbedEmpty())
		}
	default:
		bad.Add(fieldKind, msgKindInvalid())
	}
	return b
}
