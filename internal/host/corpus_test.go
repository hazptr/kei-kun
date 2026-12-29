package host_test

import (
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/memsize"
)

// The estimator's corpus (ADR 0014 G9): gateway payloads at Discord's limits (the message
// builders in discordtest's corpus, shared with anti-spam's item tests), decoded and wrapped the
// way disgo dispatches them. Copies that stand for different messages are decoded from payloads
// generated with different text (payload with its own corp).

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

type (
	obj  = discordtest.Obj
	corp = discordtest.Corpus
)

const emoji, maxContent = discordtest.Emoji, discordtest.MaxContent

func newCorp() *corp { return newCorpSeed(1) }

func newCorpSeed(seed uint64) *corp { return discordtest.NewCorpus(seed) }

func id(n int) string { return discordtest.CorpusID(n) }

func componentsV2(c *corp, n int) obj {
	m := c.BotMessage(n)
	m["content"] = ""
	m["flags"] = 1 << 15 // IS_COMPONENTS_V2
	items := make([]obj, 10)
	for i := range items {
		items[i] = obj{"media": obj{"url": "https://example.com/" + c.ASCII(200)}, "description": c.ASCII(256)}
	}
	button := func(i int) obj {
		return obj{"type": 2, "style": 1, "label": c.ASCII(80), "custom_id": c.ASCII(100), "id": i}
	}
	// 40 components in all, the text displays sharing the 4000 characters.
	inner := make([]obj, 0, 12)
	inner = append(inner,
		obj{"type": 12, "id": 2, "items": items},
		obj{"type": 14, "id": 3, "divider": true, "spacing": 2})
	for i := range 8 {
		inner = append(inner, obj{
			"type": 9, "id": 10 + i*3,
			"components": []obj{{"type": 10, "id": 11 + i*3, "content": c.ASCII(maxContent / 10)}},
			"accessory":  obj{"type": 11, "id": 12 + i*3, "media": obj{"url": "https://example.com/" + c.ASCII(200)}, "description": c.ASCII(256)},
		})
	}
	inner = append(inner,
		obj{"type": 10, "id": 40, "content": c.ASCII(maxContent / 5)},
		obj{"type": 1, "id": 41, "components": []obj{button(42), button(43), button(44), button(45), button(46)}})
	m["components"] = []obj{{"type": 17, "id": 1, "accent_color": 5793266, "spoiler": false, "components": inner}}
	return m
}

func poll(c *corp, n int) obj {
	m := c.Message(n, "", 0, 0, 0)
	answers := make([]obj, 10)
	counts := make([]obj, 10)
	for i := range answers {
		answers[i] = obj{"answer_id": i + 1, "poll_media": obj{"text": c.ASCII(55), "emoji": obj{"id": id(3000 + i), "name": c.ASCII(32), "animated": true}}}
		counts[i] = obj{"id": i + 1, "count": 1000 + i, "me_voted": false}
	}
	m["poll"] = obj{
		"question": obj{"text": c.ASCII(300)}, "answers": answers, "expiry": "2026-12-20T10:00:00.000000+00:00",
		"allow_multiselect": true, "layout_type": 1, "results": obj{"is_finalized": false, "answer_counts": counts},
	}
	return m
}

func forward(c *corp, n int) obj {
	m := c.Message(n, "", 0, 0, 0)
	m["message_reference"] = obj{"type": 1, "message_id": id(n + 1), "channel_id": id(2), "guild_id": discordtest.GuildID.String()}
	snap := c.Message(n+1, c.FullText(90), 90, 10, 1024)
	for _, k := range []string{"id", "channel_id", "guild_id", "author", "member", "tts", "mention_everyone", "pinned", "nonce"} {
		delete(snap, k)
	}
	snap["embeds"] = c.Embeds(2)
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
func typical(c *corp, n int) obj { return c.Message(n, c.ASCII(80), 0, 0, 0) }

// typicalShape is a typical message (1.8 KiB of heap, 2.4 KiB estimated); the raid reply is a
// reply with 10 attachments and 90 mentions on both sides (166 KiB of heap, 174 KiB estimated;
// the amendment's table had ~94 KiB).
func typicalShape() shape {
	return createShape("80 characters, member with 3 roles", typicalOne)
}

func raidReplyShape() shape {
	return createShape("reply, 10 attachments and 90 mentions both sides", raidOne)
}

func typicalOne(c *corp) obj { return typical(c, 1) }
func raidOne(c *corp) obj    { return c.RaidReply(1) }

func messageShapes() []shape {
	return []shape{
		typicalShape(),
		createShape("2000 ASCII characters", func(c *corp) obj { return c.Message(1, c.ASCII(2000), 0, 0, 0) }),
		createShape("4000 emoji", func(c *corp) obj { return c.Message(1, strings.Repeat(emoji, maxContent), 0, 0, 0) }),
		createShape("10 attachments", func(c *corp) obj { return c.Message(1, c.ASCII(80), 0, 10, 0) }),
		createShape("100 mentions", func(c *corp) obj { return c.Message(1, discordtest.MentionText(100), 100, 0, 0) }),
		raidReplyShape(),
		createShape("the same with 1024-character alt text", func(c *corp) obj { return c.AltReply(1) }),
		createShape("reply to a bot message with 10 embeds", func(c *corp) obj { return c.EmbedReply(1) }),
		createShape("forward with a snapshot", func(c *corp) obj { return forward(c, 1) }),
		createShape("Components V2 at 4000 characters", func(c *corp) obj { return componentsV2(c, 1) }),
		createShape("poll", func(c *corp) obj { return poll(c, 1) }),
	}
}

func fullMember(c *corp, n int) obj {
	m := obj{"user": c.User(n)}
	for k, v := range c.Member(250) {
		m[k] = v
	}
	return m
}

func auditEntry(c *corp) obj {
	roles := func() []obj {
		out := make([]obj, 250)
		for i := range out {
			out[i] = obj{"id": id(10_000 + i), "name": c.ASCII(100)}
		}
		return out
	}
	return obj{
		"id": id(4), "user_id": id(5), "target_id": id(6), "action_type": 25, "reason": c.ASCII(512),
		"changes": []obj{{"key": "$add", "new_value": roles()}, {"key": "$remove", "new_value": roles()}},
	}
}

func guild(c *corp) obj {
	features := make([]string, 60)
	for i := range features {
		features[i] = c.ASCII(24)
	}
	welcome := make([]obj, 5)
	for i := range welcome {
		welcome[i] = obj{"channel_id": id(i), "description": c.ASCII(42), "emoji_id": id(i + 10), "emoji_name": c.ASCII(32)}
	}
	return obj{
		"id": discordtest.GuildID.String(), "name": c.ASCII(100), "icon": "a_" + c.ASCII(32), "splash": c.ASCII(32),
		"discovery_splash": c.ASCII(32), "owner_id": id(1), "afk_channel_id": id(2), "afk_timeout": 300,
		"features": features, "description": c.ASCII(120), "banner": "a_" + c.ASCII(32), "preferred_locale": "en-US",
		"vanity_url_code": c.ASCII(32), "rules_channel_id": id(3), "system_channel_id": id(4),
		"public_updates_channel_id": id(5), "safety_alerts_channel_id": id(6),
		"welcome_screen": obj{"description": c.ASCII(140), "welcome_channels": welcome},
		"joined_at":      "2024-01-02T03:04:05.123456+00:00",
		"incidents_data": obj{"invites_disabled_until": "2026-12-14T10:00:00.000000+00:00", "dms_disabled_until": "2026-12-14T10:00:00.000000+00:00"},
		"member_count":   50000, "large": true,
	}
}

func thread(c *corp) obj {
	tags := make([]string, 5)
	for i := range tags {
		tags[i] = id(20 + i)
	}
	return obj{
		"id": id(1), "type": 11, "guild_id": discordtest.GuildID.String(), "parent_id": id(2), "owner_id": id(3), "name": c.ASCII(100),
		"last_message_id": id(4), "applied_tags": tags, "message_count": 50, "member_count": 50, "total_message_sent": 5000,
		"thread_metadata": obj{"archived": false, "auto_archive_duration": 1440, "archive_timestamp": "2026-12-14T10:00:00.000000+00:00", "locked": false},
	}
}

// forum is a forum channel with every tag, the longest topic and 1000 permission overwrites.
func forum(c *corp) obj {
	tags := make([]obj, 20)
	for i := range tags {
		tags[i] = obj{"id": id(20 + i), "name": c.ASCII(20), "moderated": false, "emoji_name": emoji}
	}
	over := make([]obj, 1000)
	for i := range over {
		over[i] = obj{"id": id(1000 + i), "type": 0, "allow": "1024", "deny": "2048"}
	}
	return obj{
		"id": id(1), "type": 15, "guild_id": discordtest.GuildID.String(), "parent_id": id(2), "name": c.ASCII(100), "position": 1,
		"topic": c.FullText(0), "available_tags": tags, "permission_overwrites": over,
	}
}

// guildShape is a GUILD_CREATE or GUILD_DELETE: disgo hands the event the CacheGuild, without
// channels, roles or members.
func guildShape(event string, wrap func(g discord.CacheGuild) bot.Event) shape {
	return shape{
		name: event, event: event, gen: func(c *corp) any { return guild(c) },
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

// superReaction is what a super reaction carries of its emoji.
type superReaction struct {
	Emoji  discord.PartialEmoji `json:"emoji"`
	Colors []string             `json:"colors"`
}

func reactionEmoji(c *corp) obj {
	colors := make([]string, 5)
	for i := range colors {
		colors[i] = "#" + c.ASCII(6)
	}
	return obj{"emoji": obj{"id": id(7), "name": c.ASCII(32), "animated": true}, "colors": colors}
}

// worstShapes is the worst instance of each supported event other than a create, with the
// caches the bot runs (no message cache, so deletes carry no message and an edit's old message
// is zero; members cached, so a leave and an update carry the cached member).
func worstShapes() []shape {
	g := discordtest.GuildID
	return []shape{
		{
			"edit of the bot-embed reply", "GuildMessageUpdate", func(c *corp) any { return c.EmbedReply(1) },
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
			"super reaction, 250 roles", "GuildMessageReactionAdd",
			func(c *corp) any { return obj{"a": reactionEmoji(c), "b": fullMember(c, 5)} },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				p := decode[pair[superReaction, discord.Member]](tb, b)
				ev := discordtest.ReactionAdd(nil, g, 1, 2, p.B, p.A.Emoji)
				author := snowflake.ID(3)
				ev.BurstColors, ev.Burst, ev.MessageAuthorID = p.A.Colors, true, &author
				return ev
			},
		},
		{
			"reaction removed", "GuildMessageReactionRemove", func(c *corp) any { return reactionEmoji(c) },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				// Without a super reaction's colors: strings of 7 bytes weigh twice their estimate under -race.
				return discordtest.ReactionRemove(nil, g, 1, 2, 3, decode[superReaction](tb, b).Emoji)
			},
		},
		{
			"an emoji's reactions removed", "GuildMessageReactionRemoveEmoji", func(c *corp) any { return reactionEmoji(c) },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				return discordtest.ReactionRemoveEmoji(nil, g, 1, 2, decode[superReaction](tb, b).Emoji)
			},
		},
		{
			"every reaction removed", "GuildMessageReactionRemoveAll", func(*corp) any { return obj{} },
			func(testing.TB, []byte) bot.Event { return discordtest.ReactionRemoveAll(nil, g, 1, 2) },
		},
		{
			"delete of a cached forum post", "ThreadDelete", func(c *corp) any { return thread(c) },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				return discordtest.ThreadDelete(nil, g, 2, 1, decode[discord.GuildThread](tb, b))
			},
		},
		{
			"delete of a forum, 1000 overwrites", "GuildChannelDelete", func(c *corp) any { return forum(c) },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				return discordtest.ChannelDelete(nil, g, 1, decode[discord.GuildForumChannel](tb, b))
			},
		},
		{
			"join, 250 roles", "GuildMemberJoin", func(c *corp) any { return fullMember(c, 5) },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				return discordtest.MemberJoin(nil, g, decode[discord.Member](tb, b))
			},
		},
		{
			"leave, 250 roles cached", "GuildMemberLeave", func(c *corp) any { return obj{"a": c.User(5), "b": fullMember(c, 5)} },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				p := decode[pair[discord.User, discord.Member]](tb, b)
				return discordtest.MemberLeave(nil, g, p.A, p.B)
			},
		},
		{
			"member update, 250 roles both sides", "GuildMemberUpdate",
			func(c *corp) any { return obj{"a": fullMember(c, 5), "b": fullMember(c, 5)} },
			func(tb testing.TB, b []byte) bot.Event {
				tb.Helper()
				p := decode[pair[discord.Member, discord.Member]](tb, b)
				return discordtest.MemberUpdate(nil, g, p.B, p.A)
			},
		},
		{
			"audit entry, 250 roles added and removed", "GuildAuditLogEntryCreate", func(c *corp) any { return auditEntry(c) },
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
		guildShape("GuildAvailable", func(cg discord.CacheGuild) bot.Event {
			ev := discordtest.GuildAvailable(nil, g)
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

// measuredHeap is the heap one event of s holds: n decoded copies kept alive, HeapAlloc
// after GC, divided by n.
func measuredHeap(tb testing.TB, s shape, n int) float64 {
	tb.Helper()
	payloads := make([][]byte, n+1)
	c := newCorpSeed(7)
	for i := range payloads {
		payloads[i] = s.payload(tb, c)
	}
	keep := make([]bot.Event, n)
	var before, after runtime.MemStats
	// The decoder's state is pooled and survives one collection: a decode of the same size
	// first, so it is alive on both sides of the measurement instead of on one.
	s.wrap(tb, payloads[n])
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range keep {
		keep[i] = s.wrap(tb, payloads[i])
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(keep)
	runtime.KeepAlive(payloads) // freed in between, they would count against the copies
	return float64(int64(after.HeapAlloc)-int64(before.HeapAlloc)) / float64(n)
}

//nolint:paralleltest // measures the heap: a parallel test's allocations would count
func TestEstimateAgainstHeap(t *testing.T) {
	size := host.Sizer()
	for _, s := range corpus() {
		est := float64(size(s.build(t)))
		// Enough copies of a small event too: over 300 of 150 B, 5 KiB freed or taken elsewhere are a tenth.
		n := min(max(32, int(2<<20/max(est, 1))), 5000)
		heap := measuredHeap(t, s, n)
		if r := est / heap; r < 0.9 || r > 1.5 {
			// Memory another goroutine frees meanwhile (an earlier test's hosts winding down,
			// under -count) skews one measurement: take the median of three.
			m := []float64{heap, measuredHeap(t, s, n), measuredHeap(t, s, n)}
			slices.Sort(m)
			heap = m[1]
		}
		ratio := est / heap
		t.Logf("%-55s %-26s est %9.0f heap %9.0f ratio %.2f", s.name, s.event, est, heap, ratio)
		if ratio < 0.9 || ratio > 1.5 {
			t.Errorf("%s: estimate %.0f B, heap %.0f B: ratio %.2f, want 0.9 to 1.5", s.name, est, heap, ratio)
		}
	}
}

// TestEventMaxCoversTheCorpus: each supported event's largest estimate, which Register checks
// every owner's shards against (so the real registrations can't take an event too big for an
// empty shard), covers the event's worst instance in the corpus.
func TestEventMaxCoversTheCorpus(t *testing.T) {
	t.Parallel()
	size := host.Sizer()
	worst := make(map[string]int64)
	for _, s := range corpus() {
		worst[s.event] = max(worst[s.event], size(s.build(t)))
	}
	for event, limit := range host.EventMax() {
		if worst[event] == 0 {
			t.Errorf("no %s in the corpus", event)
		}
		if worst[event] > limit {
			t.Errorf("the worst %s is %d B, past its largest estimate %d B", event, worst[event], limit)
		}
		t.Logf("%-25s worst %7.1f KiB of %4d KiB", event, float64(worst[event])/kib, limit/kib)
	}
}

// BenchmarkEstimate is the estimate of the raid reply, 166 KiB of heap and 174 KiB estimated
// at implementation (ADR 0014 G9); TestScaleEstimateSpeed holds it under 100 µs.
func BenchmarkEstimate(b *testing.B) {
	size := host.Sizer()
	ev := raidReplyShape().build(b)
	size(ev) // the type cache
	b.ReportAllocs()
	for b.Loop() {
		size(ev)
	}
}

// TestCorpusWithinVisitBudget: every corpus event takes a small part of the visit budget, so
// the budget cuts no real event's estimate short.
func TestCorpusWithinVisitBudget(t *testing.T) {
	t.Parallel()
	for _, s := range corpus() {
		if n := host.Visits(s.build(t)); n > memsize.MaxVisits/10 {
			t.Errorf("%s: %d visits, more than a tenth of the budget (%d)", s.name, n, memsize.MaxVisits)
		}
	}
}
