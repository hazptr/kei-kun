package discordtest

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
)

// The message corpus (ADR 0014 G9): gateway payloads at Discord's limits, as JSON objects to
// decode the way disgo does. The host's estimator tests measure them against the heap; anti-spam
// sizes its actions from the worst of them (G9c).
//
// The JSON decoder interns strings of up to 256 bytes in a cache that outlives one call, so
// decoding the same payload twice shares its short strings. Copies that stand for different
// messages are decoded from payloads generated with different text (each Corpus its own seed).

// Obj is one JSON object of a payload.
type Obj = map[string]any

// Limits the corpus fills.
const (
	Emoji = "😀" // 4 bytes of UTF-8, one character
	// MentionChars is what one mention takes of a message's text: "<@" + 19 digits + "> ".
	MentionChars = 23
	MaxContent   = 4000 // a Nitro member's message
	MaxBotText   = 2000
)

// Corpus builds corpus payloads. Its text is random letters, so no two strings of a payload,
// or of two payloads, are equal (the decoder would share them).
type Corpus struct{ r *rand.Rand }

// NewCorpus returns a Corpus whose text follows from seed.
func NewCorpus(seed uint64) *Corpus {
	return &Corpus{r: rand.New(rand.NewPCG(seed, 2))} //nolint:gosec // test text, not a secret
}

// ASCII is n random lowercase letters.
func (c *Corpus) ASCII(n int) string {
	b := make([]byte, n)
	var x uint64
	for i := range b {
		if i%8 == 0 {
			x = c.r.Uint64()
		}
		b[i] = 'a' + byte(x%26)
		x >>= 8
	}
	return string(b)
}

// CorpusID is a realistic snowflake: 19 digits, as its JSON string.
func CorpusID(n int) string { return fmt.Sprint(1_300_000_000_000_000_000 + n) }

// User is a user with every optional field filled.
func (c *Corpus) User(n int) Obj {
	return Obj{
		"id": CorpusID(n), "username": c.ASCII(20), "discriminator": "0", "global_name": c.ASCII(24),
		"avatar": "a_" + c.ASCII(32), "banner": c.ASCII(32), "accent_color": 16711680, "public_flags": 4194304,
		"avatar_decoration_data": Obj{"asset": "a_" + c.ASCII(32), "sku_id": CorpusID(n + 1)},
		"collectibles": Obj{"nameplate": Obj{
			"sku_id": CorpusID(n + 2), "asset": "nameplates/nameplates/" + c.ASCII(20), "label": c.ASCII(40), "palette": c.ASCII(8),
		}},
		"primary_guild": Obj{"identity_guild_id": CorpusID(n + 3), "identity_enabled": true, "tag": c.ASCII(4), "badge": c.ASCII(32)},
	}
}

// Member is a member with roles roles and every optional field filled.
func (c *Corpus) Member(roles int) Obj {
	r := make([]string, roles)
	for i := range r {
		r[i] = CorpusID(10_000 + i)
	}
	return Obj{
		"nick": c.ASCII(32), "avatar": c.ASCII(32), "banner": c.ASCII(32), "roles": r,
		"joined_at": "2024-01-02T03:04:05.123456+00:00", "premium_since": "2024-05-06T07:08:09.123456+00:00",
		"flags": 2, "pending": false, "communication_disabled_until": nil,
		"avatar_decoration_data": Obj{"asset": c.ASCII(34), "sku_id": CorpusID(9)},
	}
}

func (c *Corpus) mentions(n int) []Obj {
	out := make([]Obj, n)
	for i := range out {
		u := c.User(1000 + i)
		u["member"] = c.Member(3) // Discord adds a partial member; disgo drops it
		out[i] = u
	}
	return out
}

// MentionText is the text of n mentions.
func MentionText(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("<@" + CorpusID(1000+i) + "> ")
	}
	return b.String()
}

func (c *Corpus) attachments(n, alt int) []Obj {
	out := make([]Obj, n)
	for i := range out {
		a := Obj{
			"id": CorpusID(2000 + i), "filename": "IMG_" + c.ASCII(60) + ".png", "title": c.ASCII(60), "size": 7_654_321,
			"url":          "https://cdn.discordapp.com/attachments/" + CorpusID(1) + "/" + CorpusID(2000+i) + "/IMG_" + c.ASCII(60) + ".png?ex=" + c.ASCII(8) + "&is=" + c.ASCII(8) + "&hm=" + c.ASCII(64) + "&",
			"proxy_url":    "https://media.discordapp.net/attachments/" + CorpusID(1) + "/" + CorpusID(2000+i) + "/IMG_" + c.ASCII(60) + ".png?ex=" + c.ASCII(8) + "&is=" + c.ASCII(8) + "&hm=" + c.ASCII(64) + "&",
			"content_type": "image/png", "width": 4032, "height": 3024, "placeholder": c.ASCII(28), "placeholder_version": 1, "flags": 0,
		}
		if alt > 0 {
			a["description"] = c.ASCII(alt)
		}
		out[i] = a
	}
	return out
}

// Embeds is n rich embeds at every limit.
func (c *Corpus) Embeds(n int) []Obj {
	out := make([]Obj, n)
	for i := range out {
		fields := make([]Obj, 25)
		for j := range fields {
			fields[j] = Obj{"name": c.ASCII(256), "value": c.ASCII(1024), "inline": true}
		}
		res := func() Obj {
			return Obj{"url": "https://example.com/" + c.ASCII(200), "proxy_url": "https://images-ext-1.discordapp.net/external/" + c.ASCII(200), "width": 1280, "height": 720}
		}
		out[i] = Obj{
			"type": "rich", "title": c.ASCII(256), "description": c.ASCII(4096), "url": "https://example.com/" + c.ASCII(100),
			"timestamp": "2026-12-13T10:00:00.000000+00:00", "color": 5793266,
			"footer": Obj{"text": c.ASCII(2048), "icon_url": "https://example.com/" + c.ASCII(100), "proxy_icon_url": "https://example.com/" + c.ASCII(100)},
			"image":  res(), "thumbnail": res(), "video": res(),
			"provider": Obj{"name": c.ASCII(100), "url": "https://example.com/" + c.ASCII(100)},
			"author":   Obj{"name": c.ASCII(256), "url": "https://example.com/" + c.ASCII(100), "icon_url": "https://example.com/" + c.ASCII(100)},
			"fields":   fields,
		}
	}
	return out
}

// Message is message n in this server by a member, with text, mentioned mentions, atts
// attachments and alt characters of alt text on each.
func (c *Corpus) Message(n int, content string, mentioned, atts, alt int) Obj {
	return Obj{
		"id": CorpusID(n), "channel_id": CorpusID(1), "guild_id": GuildID.String(), "type": 0, "flags": 0,
		"author": c.User(n + 50), "member": c.Member(3), "content": content, "timestamp": "2026-12-13T10:00:00.000000+00:00",
		"edited_timestamp": nil, "tts": false, "mention_everyone": false, "mention_roles": []string{}, "pinned": false,
		"mentions": c.mentions(mentioned), "attachments": c.attachments(atts, alt), "embeds": []Obj{}, "components": []Obj{},
		"nonce": CorpusID(n + 7),
	}
}

// FullText is a message's text at MaxContent characters: mentioned mentions, the rest emoji.
func (c *Corpus) FullText(mentioned int) string {
	return MentionText(mentioned) + strings.Repeat(Emoji, MaxContent-mentioned*MentionChars)
}

// Reply makes m, as message n, a reply to referenced.
func (c *Corpus) Reply(n int, m, referenced Obj) Obj {
	m["type"] = 19
	m["message_reference"] = Obj{"type": 0, "message_id": referenced["id"], "channel_id": CorpusID(1), "guild_id": GuildID.String()}
	m["referenced_message"] = referenced
	m["id"] = CorpusID(n)
	return m
}

// BotMessage is message n by a bot, MaxBotText characters long.
func (c *Corpus) BotMessage(n int) Obj {
	m := c.Message(n, c.ASCII(MaxBotText), 0, 0, 0)
	delete(m, "member")
	author := c.User(n + 50)
	author["bot"] = true
	m["author"] = author
	return m
}

// RaidReply is a member's reply with 10 attachments and 90 mentions on both sides, the rest of
// the text emoji (166 KiB of heap, 174 KiB estimated at G9's implementation).
func (c *Corpus) RaidReply(n int) Obj {
	return c.Reply(n, c.Message(n, c.FullText(90), 90, 10, 0), c.Message(n+1, c.FullText(90), 90, 10, 0))
}

// AltReply is RaidReply with 1024 characters of alt text on every attachment.
func (c *Corpus) AltReply(n int) Obj {
	return c.Reply(n, c.Message(n, c.FullText(90), 90, 10, 1024), c.Message(n+1, c.FullText(90), 90, 10, 1024))
}

// EmbedReply is the corpus's worst message: AltReply's text and attachments, replying to a bot
// message with 10 embeds (500 KiB of heap, 523 KiB estimated at G9's implementation).
func (c *Corpus) EmbedReply(n int) Obj {
	ref := c.BotMessage(n + 1)
	ref["embeds"] = c.Embeds(10)
	return c.Reply(n, c.Message(n, c.FullText(90), 90, 10, 1024), ref)
}

// DecodeMessage decodes a MESSAGE_CREATE's message from v's JSON as disgo's handler leaves it.
func DecodeMessage(tb testing.TB, v any) discord.Message {
	tb.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		tb.Fatalf("marshal: %v", err)
	}
	var m discord.Message
	if err := json.Unmarshal(b, &m); err != nil {
		tb.Fatalf("decode message: %v", err)
	}
	if m.Member != nil {
		m.Member.User = m.Author
	}
	return m
}
