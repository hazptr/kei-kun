package host_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

// The estimator's corpus (ADR 0014 G9): gateway payloads at Discord's limits, decoded and
// wrapped the way disgo dispatches them.
//
// The JSON decoder interns strings of up to 256 bytes in a cache that outlives one call, so
// decoding the same payload twice shares its short strings. Copies that stand for different
// messages are decoded from payloads generated with different text (payload with its own
// corp).

// shape is one corpus entry.
type shape struct {
	name  string
	event string // the supportedEvents row
	gen   func(c *corp) any
	wrap  func(tb testing.TB, b []byte) bot.Event
}

// payload generates one instance of s's JSON with c's text.
func (s shape) payload(tb testing.TB, c *corp) []byte {
	tb.Helper()
	return mustJSON(tb, s.gen(c))
}

// build decodes one instance of s.
func (s shape) build(tb testing.TB) bot.Event {
	tb.Helper()
	return s.wrap(tb, s.payload(tb, newCorp()))
}

type obj = map[string]any

const (
	emoji = "😀" // 4 bytes of UTF-8, one character
	// mentionChars is what one mention takes of a message's text: "<@" + 19 digits + "> ".
	mentionChars = 23
	maxContent   = 4000 // a Nitro member's message
	maxBotText   = 2000
)

func repeatTo(s string, n int) string { return strings.Repeat(s, n) }

// corp builds corpus payloads. Its text is random letters, so no two strings of a payload,
// or of two payloads, are equal (the decoder would share them).
type corp struct{ r *rand.Rand }

func newCorp() *corp { return newCorpSeed(1) }

func newCorpSeed(seed uint64) *corp {
	return &corp{r: rand.New(rand.NewPCG(seed, 2))}
}

func (c *corp) ascii(n int) string {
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

// id is a realistic snowflake: 19 digits, as its JSON string.
func id(n int) string { return fmt.Sprint(1_300_000_000_000_000_000 + n) }

func (c *corp) user(n int) obj {
	return obj{
		"id": id(n), "username": c.ascii(20), "discriminator": "0", "global_name": c.ascii(24),
		"avatar": "a_" + c.ascii(32), "banner": c.ascii(32), "accent_color": 16711680, "public_flags": 4194304,
		"avatar_decoration_data": obj{"asset": "a_" + c.ascii(32), "sku_id": id(n + 1)},
		"collectibles": obj{"nameplate": obj{
			"sku_id": id(n + 2), "asset": "nameplates/nameplates/" + c.ascii(20), "label": c.ascii(40), "palette": c.ascii(8),
		}},
		"primary_guild": obj{"identity_guild_id": id(n + 3), "identity_enabled": true, "tag": c.ascii(4), "badge": c.ascii(32)},
	}
}

func (c *corp) member(roles int) obj {
	r := make([]string, roles)
	for i := range r {
		r[i] = id(10_000 + i)
	}
	return obj{
		"nick": c.ascii(32), "avatar": c.ascii(32), "banner": c.ascii(32), "roles": r,
		"joined_at": "2024-01-02T03:04:05.123456+00:00", "premium_since": "2024-05-06T07:08:09.123456+00:00",
		"flags": 2, "pending": false, "communication_disabled_until": nil,
		"avatar_decoration_data": obj{"asset": c.ascii(34), "sku_id": id(9)},
	}
}

func (c *corp) mentions(n int) []obj {
	out := make([]obj, n)
	for i := range out {
		u := c.user(1000 + i)
		u["member"] = c.member(3) // Discord adds a partial member; disgo drops it
		out[i] = u
	}
	return out
}

func mentionText(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("<@" + id(1000+i) + "> ")
	}
	return b.String()
}

func (c *corp) attachments(n, alt int) []obj {
	out := make([]obj, n)
	for i := range out {
		a := obj{
			"id": id(2000 + i), "filename": "IMG_" + c.ascii(60) + ".png", "title": c.ascii(60), "size": 7_654_321,
			"url":          "https://cdn.discordapp.com/attachments/" + id(1) + "/" + id(2000+i) + "/IMG_" + c.ascii(60) + ".png?ex=" + c.ascii(8) + "&is=" + c.ascii(8) + "&hm=" + c.ascii(64) + "&",
			"proxy_url":    "https://media.discordapp.net/attachments/" + id(1) + "/" + id(2000+i) + "/IMG_" + c.ascii(60) + ".png?ex=" + c.ascii(8) + "&is=" + c.ascii(8) + "&hm=" + c.ascii(64) + "&",
			"content_type": "image/png", "width": 4032, "height": 3024, "placeholder": c.ascii(28), "placeholder_version": 1, "flags": 0,
		}
		if alt > 0 {
			a["description"] = c.ascii(alt)
		}
		out[i] = a
	}
	return out
}

func (c *corp) embeds(n int) []obj {
	out := make([]obj, n)
	for i := range out {
		fields := make([]obj, 25)
		for j := range fields {
			fields[j] = obj{"name": c.ascii(256), "value": c.ascii(1024), "inline": true}
		}
		res := func() obj {
			return obj{"url": "https://example.com/" + c.ascii(200), "proxy_url": "https://images-ext-1.discordapp.net/external/" + c.ascii(200), "width": 1280, "height": 720}
		}
		out[i] = obj{
			"type": "rich", "title": c.ascii(256), "description": c.ascii(4096), "url": "https://example.com/" + c.ascii(100),
			"timestamp": "2026-12-13T10:00:00.000000+00:00", "color": 5793266,
			"footer": obj{"text": c.ascii(2048), "icon_url": "https://example.com/" + c.ascii(100), "proxy_icon_url": "https://example.com/" + c.ascii(100)},
			"image":  res(), "thumbnail": res(), "video": res(),
			"provider": obj{"name": c.ascii(100), "url": "https://example.com/" + c.ascii(100)},
			"author":   obj{"name": c.ascii(256), "url": "https://example.com/" + c.ascii(100), "icon_url": "https://example.com/" + c.ascii(100)},
			"fields":   fields,
		}
	}
	return out
}

// message is a guild message by a member, with text, mentions and attachments.
func (c *corp) message(n int, content string, mentioned, atts, alt int) obj {
	return obj{
		"id": id(n), "channel_id": id(1), "guild_id": discordtest.GuildID.String(), "type": 0, "flags": 0,
		"author": c.user(n + 50), "member": c.member(3), "content": content, "timestamp": "2026-12-13T10:00:00.000000+00:00",
		"edited_timestamp": nil, "tts": false, "mention_everyone": false, "mention_roles": []string{}, "pinned": false,
		"mentions": c.mentions(mentioned), "attachments": c.attachments(atts, alt), "embeds": []obj{}, "components": []obj{},
		"nonce": id(n + 7),
	}
}

// fullText is a message's text at maxContent characters: mentioned mentions, the rest emoji.
func (c *corp) fullText(mentioned int) string {
	return mentionText(mentioned) + repeatTo(emoji, maxContent-mentioned*mentionChars)
}

func (c *corp) reply(n int, m, referenced obj) obj {
	m["type"] = 19
	m["message_reference"] = obj{"type": 0, "message_id": referenced["id"], "channel_id": id(1), "guild_id": discordtest.GuildID.String()}
	m["referenced_message"] = referenced
	m["id"] = id(n)
	return m
}

func (c *corp) botMessage(n int) obj {
	m := c.message(n, c.ascii(maxBotText), 0, 0, 0)
	delete(m, "member")
	author := c.user(n + 50)
	author["bot"] = true
	m["author"] = author
	return m
}

func (c *corp) componentsV2(n int) obj {
	m := c.botMessage(n)
	m["content"] = ""
	m["flags"] = 1 << 15 // IS_COMPONENTS_V2
	items := make([]obj, 10)
	for i := range items {
		items[i] = obj{"media": obj{"url": "https://example.com/" + c.ascii(200)}, "description": c.ascii(256)}
	}
	button := func(i int) obj {
		return obj{"type": 2, "style": 1, "label": c.ascii(80), "custom_id": c.ascii(100), "id": i}
	}
	// 40 components in all, the text displays sharing the 4000 characters.
	inner := make([]obj, 0, 12)
	inner = append(inner,
		obj{"type": 12, "id": 2, "items": items},
		obj{"type": 14, "id": 3, "divider": true, "spacing": 2})
	for i := range 8 {
		inner = append(inner, obj{
			"type": 9, "id": 10 + i*3,
			"components": []obj{{"type": 10, "id": 11 + i*3, "content": c.ascii(maxContent / 10)}},
			"accessory":  obj{"type": 11, "id": 12 + i*3, "media": obj{"url": "https://example.com/" + c.ascii(200)}, "description": c.ascii(256)},
		})
	}
	inner = append(inner,
		obj{"type": 10, "id": 40, "content": c.ascii(maxContent / 5)},
		obj{"type": 1, "id": 41, "components": []obj{button(42), button(43), button(44), button(45), button(46)}})
	m["components"] = []obj{{"type": 17, "id": 1, "accent_color": 5793266, "spoiler": false, "components": inner}}
	return m
}

func (c *corp) poll(n int) obj {
	m := c.message(n, "", 0, 0, 0)
	answers := make([]obj, 10)
	counts := make([]obj, 10)
	for i := range answers {
		answers[i] = obj{"answer_id": i + 1, "poll_media": obj{"text": c.ascii(55), "emoji": obj{"id": id(3000 + i), "name": c.ascii(32), "animated": true}}}
		counts[i] = obj{"id": i + 1, "count": 1000 + i, "me_voted": false}
	}
	m["poll"] = obj{
		"question": obj{"text": c.ascii(300)}, "answers": answers, "expiry": "2026-12-20T10:00:00.000000+00:00",
		"allow_multiselect": true, "layout_type": 1, "results": obj{"is_finalized": false, "answer_counts": counts},
	}
	return m
}

func (c *corp) forward(n int) obj {
	m := c.message(n, "", 0, 0, 0)
	m["message_reference"] = obj{"type": 1, "message_id": id(n + 1), "channel_id": id(2), "guild_id": discordtest.GuildID.String()}
	snap := c.message(n+1, c.fullText(90), 90, 10, 1024)
	for _, k := range []string{"id", "channel_id", "guild_id", "author", "member", "tts", "mention_everyone", "pinned", "nonce"} {
		delete(snap, k)
	}
	snap["embeds"] = c.embeds(2)
	m["message_snapshots"] = []obj{{"message": snap}}
	return m
}

func mustJSON(tb testing.TB, v any) []byte {
	tb.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		tb.Fatalf("marshal: %v", err)
	}
	return b
}

func decode[T any](tb testing.TB, b []byte) T {
	tb.Helper()
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		tb.Fatalf("decode %T: %v", v, err)
	}
	return v
}

// decodeMessage decodes a MESSAGE_CREATE's message as disgo's handler leaves it.
func decodeMessage(tb testing.TB, b []byte) discord.Message {
	tb.Helper()
	m := decode[discord.Message](tb, b)
	if m.Member != nil {
		m.Member.User = m.Author
	}
	return m
}

func wrapCreate(tb testing.TB, b []byte) bot.Event {
	tb.Helper()
	return discordtest.GuildMessage(nil, decodeMessage(tb, b))
}

func createShape(name string, gen func(c *corp) obj) shape {
	return shape{name: name, event: "GuildMessageCreate", gen: func(c *corp) any { return gen(c) }, wrap: wrapCreate}
}

// The message shapes of the amendment's table, plus the three it adds.
func (c *corp) typical(n int) obj { return c.message(n, c.ascii(80), 0, 0, 0) }

func (c *corp) raidShape(n int) obj {
	return c.reply(n, c.message(n, c.fullText(90), 90, 10, 0), c.message(n+1, c.fullText(90), 90, 10, 0))
}

func (c *corp) altShape(n int) obj {
	return c.reply(n, c.message(n, c.fullText(90), 90, 10, 1024), c.message(n+1, c.fullText(90), 90, 10, 1024))
}

func (c *corp) embedShape(n int) obj {
	ref := c.botMessage(n + 1)
	ref["embeds"] = c.embeds(10)
	return c.reply(n, c.message(n, c.fullText(90), 90, 10, 1024), ref)
}

// typicalShape is a typical message (1.8 KiB of heap, 2.4 KiB estimated); the raid reply is a
// reply with 10 attachments and 90 mentions on both sides (166 KiB of heap, 174 KiB estimated;
// the amendment's table had ~94 KiB).
func typicalShape() shape {
	return createShape("80 characters, member with 3 roles", (*corp).typicalOne)
}

func raidReplyShape() shape {
	return createShape("reply, 10 attachments and 90 mentions both sides", (*corp).raidOne)
}

func (c *corp) typicalOne() obj { return c.typical(1) }
func (c *corp) raidOne() obj    { return c.raidShape(1) }

func messageShapes() []shape {
	return []shape{
		typicalShape(),
		createShape("2000 ASCII characters", func(c *corp) obj { return c.message(1, c.ascii(2000), 0, 0, 0) }),
		createShape("4000 emoji", func(c *corp) obj { return c.message(1, repeatTo(emoji, maxContent), 0, 0, 0) }),
		createShape("10 attachments", func(c *corp) obj { return c.message(1, c.ascii(80), 0, 10, 0) }),
		createShape("100 mentions", func(c *corp) obj { return c.message(1, mentionText(100), 100, 0, 0) }),
		raidReplyShape(),
		createShape("the same with 1024-character alt text", func(c *corp) obj { return c.altShape(1) }),
		createShape("reply to a bot message with 10 embeds", func(c *corp) obj { return c.embedShape(1) }),
		createShape("forward with a snapshot", func(c *corp) obj { return c.forward(1) }),
		createShape("Components V2 at 4000 characters", func(c *corp) obj { return c.componentsV2(1) }),
		createShape("poll", func(c *corp) obj { return c.poll(1) }),
	}
}

func (c *corp) fullMember(n int) obj {
	m := obj{"user": c.user(n)}
	for k, v := range c.member(250) {
		m[k] = v
	}
	return m
}

func (c *corp) auditEntry() obj {
	roles := func() []obj {
		out := make([]obj, 250)
		for i := range out {
			out[i] = obj{"id": id(10_000 + i), "name": c.ascii(100)}
		}
		return out
	}
	return obj{
		"id": id(4), "user_id": id(5), "target_id": id(6), "action_type": 25, "reason": c.ascii(512),
		"changes": []obj{{"key": "$add", "new_value": roles()}, {"key": "$remove", "new_value": roles()}},
	}
}

func (c *corp) guild() obj {
	features := make([]string, 60)
	for i := range features {
		features[i] = c.ascii(24)
	}
	welcome := make([]obj, 5)
	for i := range welcome {
		welcome[i] = obj{"channel_id": id(i), "description": c.ascii(42), "emoji_id": id(i + 10), "emoji_name": c.ascii(32)}
	}
	return obj{
		"id": discordtest.GuildID.String(), "name": c.ascii(100), "icon": "a_" + c.ascii(32), "splash": c.ascii(32),
		"discovery_splash": c.ascii(32), "owner_id": id(1), "afk_channel_id": id(2), "afk_timeout": 300,
		"features": features, "description": c.ascii(120), "banner": "a_" + c.ascii(32), "preferred_locale": "en-US",
		"vanity_url_code": c.ascii(32), "rules_channel_id": id(3), "system_channel_id": id(4),
		"public_updates_channel_id": id(5), "safety_alerts_channel_id": id(6),
		"welcome_screen": obj{"description": c.ascii(140), "welcome_channels": welcome},
		"joined_at":      "2024-01-02T03:04:05.123456+00:00",
		"incidents_data": obj{"invites_disabled_until": "2026-12-14T10:00:00.000000+00:00", "dms_disabled_until": "2026-12-14T10:00:00.000000+00:00"},
		"member_count":   50000, "large": true,
	}
}

// guildShape is a GUILD_CREATE or GUILD_DELETE: disgo hands the event the CacheGuild, without
// channels, roles or members.
func guildShape(event string, wrap func(g discord.CacheGuild) bot.Event) shape {
	return shape{
		name: event, event: event, gen: func(c *corp) any { return c.guild() },
		wrap: func(tb testing.TB, b []byte) bot.Event {
			tb.Helper()
			return wrap(decode[discord.CacheGuild](tb, b))
		},
	}
}

// pair is a payload of two parts: an event's current and cached halves.
type pair[A, B any] struct {
	A A `json:"a"`
	B B `json:"b"`
}

// worstShapes is the worst instance of each supported event other than a create, with the
// caches the bot runs (no message cache, so deletes carry no message and an edit's old message
// is zero; members cached, so a leave and an update carry the cached member).
func worstShapes() []shape {
	g := discordtest.GuildID
	return []shape{
		{
			"edit of the bot-embed reply", "GuildMessageUpdate", func(c *corp) any { return c.embedShape(1) },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				return discordtest.GuildMessageUpdate(nil, decodeMessage(tb, b), discord.Message{})
			},
		},
		{
			"delete", "GuildMessageDelete", func(*corp) any { return obj{} },
			func(testing.TB, []byte) bot.Event { return discordtest.GuildMessageDelete(nil, g, 1, 2) },
		},
		{"bulk delete of 10 000 messages", "GuildMessageDeleteBulk", func(*corp) any {
			ids := make([]snowflake.ID, 10_000) // a ban's message deletion in one channel
			for i := range ids {
				ids[i] = snowflake.ID(1_300_000_000_000_000_000 + i)
			}
			return ids
		}, func(tb testing.TB, b []byte) bot.Event {
			tb.Helper()
			return discordtest.BulkDelete(nil, g, 1, decode[[]snowflake.ID](tb, b)...)
		}},
		{
			"join, 250 roles", "GuildMemberJoin", func(c *corp) any { return c.fullMember(5) },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				return discordtest.MemberJoin(nil, g, decode[discord.Member](tb, b))
			},
		},
		{
			"leave, 250 roles cached", "GuildMemberLeave", func(c *corp) any { return obj{"a": c.user(5), "b": c.fullMember(5)} },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				p := decode[pair[discord.User, discord.Member]](tb, b)
				return discordtest.MemberLeave(nil, g, p.A, p.B)
			},
		},
		{
			"member update, 250 roles both sides", "GuildMemberUpdate",
			func(c *corp) any { return obj{"a": c.fullMember(5), "b": c.fullMember(5)} },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				p := decode[pair[discord.Member, discord.Member]](tb, b)
				return discordtest.MemberUpdate(nil, g, p.B, p.A)
			},
		},
		{
			"audit entry, 250 roles added and removed", "GuildAuditLogEntryCreate", func(c *corp) any { return c.auditEntry() },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				return discordtest.AuditLogEntry(nil, g, decode[discord.AuditLogEntry](tb, b))
			},
		},
		guildShape("GuildJoin", func(cg discord.CacheGuild) bot.Event {
			ev := discordtest.GuildJoin(nil, g)
			ev.Guild = cg
			return ev
		}),
		guildShape("GuildReady", func(cg discord.CacheGuild) bot.Event {
			ev := discordtest.GuildReady(nil, g)
			ev.Guild = cg
			return ev
		}),
		guildShape("GuildLeave", func(cg discord.CacheGuild) bot.Event {
			ev := discordtest.GuildLeave(nil, g)
			ev.Guild = cg
			return ev
		}),
	}
}

func corpus() []shape { return append(messageShapes(), worstShapes()...) }
