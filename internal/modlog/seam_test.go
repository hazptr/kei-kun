package modlog

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// TestHandlersNeverCallDiscord is the seam test of ADR 0014 §2: with no jobs started, every event
// type the module subscribes to, with its cache-miss variants, and the host's drop notice
// (EventsDropped, ADR 0014 G17) are handled without a REST call.
// modlog has no REST client of its own: its calls could only come from logpost, built on the same
// discordtest.Rest. The log posts are queued; after the window the test sends them and settles
// what is still parked, and checks what was posted where.
func TestHandlersNeverCallDiscord(t *testing.T) {
	t.Parallel()
	const (
		joiner    = snowflake.ID(1215000000000000023)
		leaver    = snowflake.ID(1215000000000000024) // leaves, then is banned: in the recently left list
		cachedMem = snowflake.ID(1215000000000000025) // kicked while in the member cache
		parkedBan = snowflake.ID(1215000000000000026) // banned in neither, then leaves: the leave takes the parked ban
		parkedKck = snowflake.ID(1215000000000000027) // kicked in neither, never leaves: evicted when parking is full
		unbanned  = snowflake.ID(1215000000000000028) // unbanned, not cached: posted at once without a name
		byTheBot  = snowflake.ID(1215000000000000029) // banned by the bot: not posted, not parked
		evictA    = snowflake.ID(1215000000000000030) // kicked in neither: settled after the window
		evictB    = snowflake.ID(1215000000000000031) // banned in neither: parking it evicts parkedKck
	)
	h := newHarness(t, baseConfig())
	c := h.client
	user := func(id snowflake.ID) discord.User { return discord.User{ID: id, Username: authorName} }
	member := func(id snowflake.ID, nick string, roles ...snowflake.ID) discord.Member {
		return discord.Member{User: user(id), Nick: &nick, RoleIDs: roles}
	}
	edited := func(m discord.Message, content string) discord.Message {
		at := clock()
		m.Content, m.EditedTimestamp = content, &at
		return m
	}
	auditBy := func(n int, action discord.AuditLogEvent, target, moderator snowflake.ID, changes ...discord.AuditLogChange) bot.Event {
		return discordtest.AuditLogEntry(c, guildID, discord.AuditLogEntry{
			ID: snowflake.New(sentAt(n)), ActionType: action, UserID: moderator, TargetID: &target, Reason: strPtr("rule 1"),
			Changes: changes,
		})
	}
	audit := func(n int, action discord.AuditLogEvent, target snowflake.ID, changes ...discord.AuditLogChange) bot.Event {
		return auditBy(n, action, target, moderatorID, changes...)
	}
	timeoutTo := func(v string) discord.AuditLogChange {
		return discord.AuditLogChange{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: json.RawMessage(v)}
	}
	h.client.Caches.AddMember(discord.Member{User: user(cachedMem), GuildID: guildID})
	h.svc.m.parkWait = time.Hour           // nothing settles inside the window
	h.svc.m.pending = newPendingActions(2) // parking a third evicts the oldest
	until := fmt.Sprintf("%q", clock().Add(time.Hour).Format(time.RFC3339))

	evs := []bot.Event{
		discordtest.GuildMessage(c, message(1, chanA, "first message here")),
		discordtest.GuildMessage(c, message(2, threadA, "in a thread")),
		discordtest.GuildMessage(c, message(3, uncachedCh, "in a channel not in the cache")),
		discordtest.GuildMessage(c, message(7, ignoredCh, "in an ignored channel")),
		discordtest.GuildMessage(c, message(8, threadIgn, "in a thread under an ignored channel")),
		discordtest.GuildMessageUpdate(c, edited(message(1, chanA, ""), "first message, edited"), discord.Message{}),
		discordtest.GuildMessageUpdate(c, edited(message(4, chanA, ""), "never cached, edited"), discord.Message{}),
		discordtest.GuildMessageUpdate(c, edited(message(3, uncachedCh, ""), "edited too"), discord.Message{}),
		discordtest.GuildMessageUpdate(c, edited(message(7, ignoredCh, ""), "ignored edit"), discord.Message{}),
		discordtest.GuildMessageDelete(c, guildID, chanA, messageID(1)),
		discordtest.GuildMessageDelete(c, guildID, chanA, messageID(5)), // never cached
		discordtest.GuildMessageDelete(c, guildID, uncachedCh, messageID(3)),
		discordtest.GuildMessageDelete(c, guildID, ignoredCh, messageID(7)),
		discordtest.BulkDelete(c, guildID, threadA, messageID(2), messageID(6)),
		discordtest.MemberJoin(c, guildID, discord.Member{User: user(joiner)}),
		discordtest.MemberUpdate(c, guildID, member(joiner, "old"), member(joiner, "new", roleA)),
		discordtest.MemberUpdate(c, guildID, discord.Member{}, member(joiner, "newer")), // old member not cached
		discordtest.MemberLeave(c, guildID, user(leaver), member(leaver, "gone", roleA)),
		audit(100, discord.AuditLogEventMemberBanAdd, leaver),
		audit(101, discord.AuditLogEventMemberKick, cachedMem),
		audit(102, discord.AuditLogEventMemberUpdate, cachedMem, timeoutTo(until)),
		audit(103, discord.AuditLogEventMemberUpdate, cachedMem, timeoutTo("null")),
		audit(104, discord.AuditLogEventMemberBanRemove, unbanned),
		auditBy(105, discord.AuditLogEventMemberBanAdd, byTheBot, discordtest.SelfID),
		audit(106, discord.AuditLogEventMemberBanAdd, parkedBan),
		discordtest.MemberLeave(c, guildID, user(parkedBan), discord.Member{}),
		audit(107, discord.AuditLogEventMemberKick, parkedKck),
		audit(108, discord.AuditLogEventMemberKick, evictA),
		audit(109, discord.AuditLogEventMemberBanAdd, evictB),
	}
	// A new subscription fails here until this test sends it.
	subs := &core.Subscriptions{}
	h.svc.m.Listen(subs)
	subscribed, sent := map[reflect.Type]bool{}, map[reflect.Type]bool{}
	for _, sub := range subs.List() {
		subscribed[sub.Event] = true
	}
	for _, ev := range evs {
		sent[reflect.TypeOf(ev)] = true
	}
	if !maps.Equal(subscribed, sent) {
		t.Fatalf("subscribed to %v, the test sends %v", subscribed, sent)
	}

	done := h.rest.Forbid(t)
	for _, ev := range evs {
		h.svc.host.OnEvent(ev)
	}
	// The host's drop notice (core.DropObserver) is held to the same rule: it may only enqueue.
	h.svc.m.EventsDropped(t.Context(), core.EventDrops{
		Since: clock(), Last: clock(), Events: map[string]int64{"GuildMessageDelete": 2}, Discarded: 1,
	})
	done()

	if n := len(h.rest.Calls()); n != 0 {
		t.Fatalf("%d REST calls before the posts were sent", n)
	}
	h.svc.posts.Flush(t.Context())
	h.svc.m.parkWait = 0
	h.svc.m.settle(t.Context())
	h.svc.posts.Flush(t.Context())

	got := map[snowflake.ID][]string{}
	var files int
	var named []bool // per mod log post, whether it names the member
	for _, cr := range h.rest.Calls() {
		if cr.Method != discordtest.MethodCreateMessage {
			t.Errorf("unexpected %s call", cr.Method)
			continue
		}
		for _, e := range cr.Message.Embeds {
			got[cr.ChannelID] = append(got[cr.ChannelID], e.Title)
			if cr.ChannelID == modLog && len(e.Fields) > 0 {
				named = append(named, strings.Contains(e.Fields[0].Value, authorEscaped))
			}
		}
		files += len(cr.Files)
	}
	want := map[snowflake.ID][]string{
		messagesLog: {
			"Message edited", "Message edited", "Message edited",
			"Message deleted", "Message deleted", "Message deleted", "Messages bulk deleted",
		},
		membersLog: {"Member joined", "Member left", "Member left"},
		updatesLog: {"Nickname changed", "Roles changed"}, // none for the update whose old member isn't cached
		// In handling order: the left list's ban, the cached member's kick, timeout and untimeout,
		// the uncached unban (none for the bot's own ban), the parked ban its leave named, the
		// parked kick evicted when parking was full; then, settled, the two still parked. The
		// drop notice, queued last, went ahead of them all.
		modLog: {
			"2 events missed", "Member banned", "Member kicked", "Member timed out", "Timeout removed", "Member unbanned",
			"Member banned", "Member kicked", "Member kicked", "Member banned",
		},
	}
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("posts:\n got %q\nwant %q", got, want)
	}
	wantNamed := []bool{true, true, true, true, false, true, false, false, false}
	if !slices.Equal(named, wantNamed) || files != 0 {
		t.Errorf("mod log posts named %v, files %d; want %v, 0 (the bulk transcript is short)", named, files, wantNamed)
	}
	if n := len(h.logs.Errors()); n != 0 {
		t.Errorf("%d error logs", n)
	}
}
