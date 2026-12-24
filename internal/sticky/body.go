package sticky

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/reply"
)

// A sticky's body and fields: the checks on save and the messages built from them (pure).

// The bounds of a sticky's quiet time.
const (
	minQuiet = 5 * time.Second
	maxQuiet = 10 * time.Minute
)

// maxPreview is how many characters of a body a list row carries.
const maxPreview = 200

// body is what a sticky posts: a text, or an embed (Content "").
type body struct {
	Content string       `json:"content,omitempty"`
	Embed   *reply.Embed `json:"embed,omitempty"`
}

// sum identifies the body: two bodies with the same sum post the same.
func (b body) sum() string {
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

// embeds are the body's embeds as sent; empty for a text. No placeholder is filled: a sticky
// answers nobody.
func (b body) embeds() []discord.Embed {
	same := func(s string) string { return s }
	e := reply.Render(b.Embed, reply.Fill{Text: same, Plain: same, Link: same})
	if e == nil {
		return []discord.Embed{}
	}
	return []discord.Embed{*e}
}

// create is the body's post: it pings nobody and notifies nobody, and Discord answers a second
// post with the same nonce within its window with the first one's message.
func (b body) create(nonce string) discord.MessageCreate {
	return discord.MessageCreate{
		Content: b.Content, Embeds: b.embeds(), AllowedMentions: &discord.AllowedMentions{},
		Flags: discord.MessageFlagSuppressNotifications, Nonce: nonce, EnforceNonce: true,
	}
}

// update is the edit that makes a copy show the body, whichever kind it showed before.
func (b body) update() discord.MessageUpdate {
	content, embeds := b.Content, b.embeds()
	return discord.MessageUpdate{Content: &content, Embeds: &embeds, AllowedMentions: &discord.AllowedMentions{}}
}

// match identifies a posted body by what Discord gives back: a text by itself, as its embeds are
// its links' previews, some of them of the type rich; an embed by its texts and its pictures'
// links without their query, which Discord signs anew. White space, which Discord trims, is left
// out.
func match(content string, embeds []discord.Embed) string {
	var parts []string
	add := func(s ...string) {
		for _, s := range s {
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

func (b body) match() string { return match(b.Content, b.embeds()) }

// isCopy reports whether m is a post of the bot's (self) that the body hashed as want made, and no
// other message with the same text: an answer to a message or an interaction, or another feature's
// post, which isn't silent.
func isCopy(m *discord.Message, self snowflake.ID, want string) bool {
	return m.Author.ID == self && m.Type == discord.MessageTypeDefault && m.MessageReference == nil &&
		m.WebhookID == nil && m.InteractionMetadata == nil && m.Flags.Has(discord.MessageFlagSuppressNotifications) &&
		match(m.Content, m.Embeds) == want
}

// kind is what the body posts.
func (b body) kind() Kind {
	if b.Embed != nil {
		return KindEmbed
	}
	return KindText
}

// preview is the body's first text on one line, the title aside: the content, else the
// description, the first field, the author, the footer or a picture's link.
func (b body) preview() string {
	texts := []string{b.Content}
	if e := b.Embed; e != nil {
		texts = []string{e.Description}
		for _, f := range e.Fields {
			texts = append(texts, f.Name+": "+f.Value)
		}
		if e.Author != nil {
			texts = append(texts, e.Author.Name)
		}
		if e.Footer != nil {
			texts = append(texts, e.Footer.Text)
		}
		for _, img := range []*reply.EmbedImage{e.Image, e.Thumbnail} {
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

// refusal is why a sticky can't be saved: the field ("" for the whole) and the reason.
type refusal struct {
	field string
	msg   core.Msg
}

// refusals is the error of a change with at least one refusal.
type refusals []refusal

func (r refusals) Error() string { return "sticky refused: " + r[0].msg.English() }

// add appends msg for field, if it is one.
func (r *refusals) add(field string, msg core.Msg) {
	if msg.ID != "" || msg.Pattern != "" {
		*r = append(*r, refusal{field: field, msg: msg})
	}
}

// clean is in as saved, with every refusal of its fields.
func clean(in *Input) (fields, refusals) {
	f := fields{every: in.Every, enabled: in.Enabled}
	var bad refusals
	switch in.Kind {
	case KindText:
		f.body.Content = reply.CleanText(in.Content)
		switch {
		case strings.TrimSpace(f.body.Content) == "":
			bad.add(fieldContent, msgContentEmpty())
		case discordfmt.Units(f.body.Content) > MaxContent:
			bad.add(fieldContent, msgContentLong(MaxContent))
		}
	case KindEmbed:
		e, msg := reply.CleanEmbed(in.Embed)
		bad.add(fieldEmbed, msg)
		// A link CleanEmbed takes can still be one Render drops, leaving nothing to post.
		if f.body.Embed = e; len(bad) == 0 && len(f.body.embeds()) == 0 {
			bad.add(fieldEmbed, msgEmbedEmpty())
		}
	default:
		bad.add(fieldKind, msgKindInvalid())
	}
	d, err := duration.Parse(strings.TrimSpace(in.Quiet))
	if err != nil || d < minQuiet || d > maxQuiet || d%time.Second != 0 {
		bad.add(fieldQuiet, msgQuietInvalid(minQuiet, maxQuiet))
	}
	f.quiet = d
	if in.Every < MinEvery || in.Every > MaxEvery {
		bad.add(fieldEvery, msgEveryInvalid(MinEvery, MaxEvery))
	}
	return f, bad
}
