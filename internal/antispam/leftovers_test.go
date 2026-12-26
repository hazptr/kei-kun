package antispam

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// sentNow is message as message n seconds after the clock's time.
func sentNow(n int, channelID snowflake.ID, content string) discord.Message {
	return message(int(clock().Sub(sentAt(0))/time.Second)+n, channelID, content)
}

// sweep ends the minute after the ban and runs the job's work.
func (h *harness) sweep(tb testing.TB) {
	tb.Helper()
	h.clock.Advance(recentFor)
	h.svc.m.deleteLeftovers(tb.Context())
	h.svc.flush()
}

// gone delivers the delete event of ids in channelID: a bulk one for several.
func (h *harness) gone(channelID snowflake.ID, ids ...snowflake.ID) {
	if len(ids) == 1 {
		h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, channelID, ids[0]))
		return
	}
	h.svc.OnEvent(discordtest.BulkDelete(h.client, guildID, channelID, ids...))
}

// joinedAt is m from a member who joined at.
func joinedAt(m discord.Message, at time.Time) discord.Message {
	mem := *m.Member
	mem.JoinedAt = &at
	m.Member = &mem
	return m
}

func sorted(ids []snowflake.ID) []snowflake.ID {
	slices.Sort(ids)
	return ids
}

// TestLeftovers: a minute after the ban what no delete event named is deleted, whatever the message,
// and nothing before. Another member's messages stay.
func TestLeftovers(t *testing.T) {
	t.Parallel()
	sticker := message(3, chanB, "")
	sticker.StickerItems = []discord.MessageSticker{{ID: 1}}
	h := newHarness(t, defaultRules())
	h.send(message(1, chanA, "hi"))
	h.send(message(2, chanA, dupText))
	h.send(sticker)
	h.send(messageFrom(4, userID+1, chanA, "hi"))
	h.send(message(5, chanC, "so"))
	h.send(message(6, honeypotCh, spamText))
	h.gone(chanA, messageID(1), messageID(2))
	h.gone(honeypotCh, messageID(6))

	h.clock.Advance(recentFor - time.Second)
	h.svc.m.deleteLeftovers(t.Context())
	h.svc.flush()
	if got := deletedIDs(h); len(got) != 0 {
		t.Fatalf("deleted %v within the minute, want none", got)
	}
	h.clock.Advance(time.Second)
	h.svc.m.deleteLeftovers(t.Context())
	h.svc.flush()
	if b := h.rest.BulkDeletes(); len(b) != 0 {
		t.Errorf("bulk deletes %+v, want none: the bulk event named those messages", b)
	}
	want := []snowflake.ID{messageID(3), messageID(5)}
	if got := sorted(deletedIDs(h)); !slices.Equal(got, want) {
		t.Errorf("deleted %v, want %v", got, want)
	}
	h.sweep(t)
	if n := len(deletedIDs(h)); n != 2 {
		t.Errorf("%d deleted after another minute, want 2", n)
	}
	if n, c := len(h.rest.Created()), len(h.cases(t)); n != 1 || c != 1 {
		t.Errorf("%d alerts, %d cases; want the ban's", n, c)
	}
}

// TestLeftoversAllGone: when the ban's delete events named every message, no request is made.
func TestLeftoversAllGone(t *testing.T) {
	t.Parallel()
	h := newHarness(t, defaultRules())
	h.send(message(1, chanA, "hi"))
	h.send(message(2, chanA, "hi"))
	h.send(message(3, honeypotCh, spamText))
	h.gone(chanA, messageID(1), messageID(2))
	h.gone(honeypotCh, messageID(3))
	before := len(h.rest.Calls())
	h.sweep(t)
	if got := h.rest.Methods()[before:]; len(got) != 0 {
		t.Errorf("calls %v, want none", got)
	}
}

// TestLeftoversWhileBanWaits: messages that come while the ban is queued are noted too, and one that
// Discord deleted already is no failure.
func TestLeftoversWhileBanWaits(t *testing.T) {
	t.Parallel()
	h := newHarness(t, defaultRules())
	release := h.holdMember(t)
	for _, m := range []discord.Message{message(1, honeypotCh, spamText), message(2, chanA, "hi"), message(3, chanB, "hi")} {
		h.svc.host.OnEvent(discordtest.GuildMessage(h.client, m))
	}
	h.gonePending(chanB, messageID(3))
	release()
	h.svc.flush()
	h.rest.Fail(discordtest.MethodDeleteMessage, discordtest.ErrUnknownMessage)
	h.sweep(t)
	if n := countCalls(h.rest, discordtest.MethodDeleteMessage); n != 2 { // the honeypot message, and 2
		t.Errorf("%d deletes tried, want 2", n)
	}
	if n := failedActions(t, h.svc.m); n != 0 {
		t.Errorf("%d failed actions, want 0", n)
	}
}

// gonePending is gone while an action is held: it doesn't wait for the queue.
func (h *harness) gonePending(channelID, id snowflake.ID) {
	h.svc.host.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, channelID, id))
}

// TestAfterBan: which messages are deleted at once after the honeypot's action, and what the sweep
// deletes of the one before it.
func TestAfterBan(t *testing.T) {
	t.Parallel()
	long := sentAt(-3600)
	tests := []struct {
		name      string
		cfg       func(*Config)
		fail      error            // AddBan's answer
		landed    bool             // the failed ban was carried out
		banned    bool             // the member was banned before
		change    func(h *harness) // between the ban and the messages
		msg       func(discord.Message) discord.Message
		wantLater bool // the message after the ban is deleted at once
		wantLeft  bool // the one before it by the sweep
	}{
		{name: "ban", wantLater: true, wantLeft: true},
		{name: "softban", cfg: func(c *Config) { c.HoneypotAction = ActionSoftban }, wantLater: true, wantLeft: true},
		{name: "ban whose answer was lost", fail: discordtest.RESTError(http.StatusBadGateway, 0), landed: true, wantLater: true, wantLeft: true},
		{name: "failed ban", fail: discordtest.RESTError(http.StatusBadGateway, 0)},
		{name: "refused ban", fail: discordtest.RESTError(http.StatusForbidden, 0)},
		{name: "softban of a banned user", cfg: func(c *Config) { c.HoneypotAction = ActionSoftban }, banned: true},
		{name: "delete messages 0", cfg: func(c *Config) { c.HoneypotDeleteSpan = 0 }},
		{name: "delete messages shorter than the message's age", cfg: func(c *Config) { c.HoneypotDeleteSpan = time.Minute }, wantLater: true},
		{name: "delete messages set to 0 since", change: func(h *harness) {
			h.live.Change(func(s *Settings) { s.HoneypotDeleteSpan = 0 })
		}},
		{name: "shadow", cfg: func(c *Config) { c.Shadow = true }},
		{name: "a member for long", msg: func(m discord.Message) discord.Message { return joinedAt(m, long) }, wantLater: true, wantLeft: true},
		{
			name: "joined again", cfg: func(c *Config) { c.HoneypotAction = ActionSoftban },
			change: func(h *harness) {
				at := clock()
				h.client.Caches.AddMember(discord.Member{GuildID: guildID, User: discord.User{ID: userID}, JoinedAt: &at, RoleIDs: []snowflake.ID{plainRole}})
			},
			msg: func(m discord.Message) discord.Message { return joinedAt(m, clock()) }, wantLeft: true,
		},
		{name: "exempt since", change: func(h *harness) { h.setExempt(plainRole) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := defaultRules()
			if tt.cfg != nil {
				tt.cfg(&cfg)
			}
			h := newHarness(t, cfg)
			if tt.fail != nil {
				h.rest.Fail(discordtest.MethodAddBan, tt.fail)
			}
			if tt.banned {
				h.rest.SetBan(userID, "by hand")
			}
			h.send(message(1, chanA, "hi"))
			if tt.landed {
				h.rest.SetBan(userID, honeypotReason)
			}
			h.send(message(2, honeypotCh, spamText))
			h.gone(honeypotCh, messageID(2))
			if tt.change != nil {
				tt.change(h)
			}
			before := len(deletedIDs(h))
			later := sentNow(1, chanB, "hi again")
			if tt.msg != nil {
				later = tt.msg(later)
			}
			h.send(later)
			if got := deletedIDs(h)[before:]; tt.wantLater != slices.Contains(got, later.ID) || len(got) > 1 {
				t.Errorf("deleted at once: %v, want the later message: %v", got, tt.wantLater)
			}
			before = len(deletedIDs(h))
			h.sweep(t)
			if got := deletedIDs(h)[before:]; tt.wantLeft != slices.Contains(got, messageID(1)) || slices.Contains(got, later.ID) || len(got) > 1 {
				t.Errorf("deleted by the sweep: %v, want the earlier message: %v", got, tt.wantLeft)
			}
		})
	}
}

// TestRunAfterBan: what would be a run after the ban is deleted message by message, without another
// action, case or alert.
func TestRunAfterBan(t *testing.T) {
	t.Parallel()
	h := newHarness(t, defaultRules())
	for _, m := range append(honeypotBurst(1), textBurst(2)...) {
		h.send(m)
	}
	if a, c, p, d := len(h.memberActions()), len(h.cases(t)), len(h.rest.Created()), len(deletedIDs(h)); a != 1 || c != 1 || p != 1 || d != 5 {
		t.Errorf("%d actions, %d cases, %d alerts, %d deletes; want 1, 1, 1, 5", a, c, p, d)
	}
}

// TestAfterBanEnds: a minute after the ban the member's messages are checked as usual again.
func TestAfterBanEnds(t *testing.T) {
	t.Parallel()
	h := newHarness(t, defaultRules())
	h.send(message(1, honeypotCh, spamText))
	h.gone(honeypotCh, messageID(1))
	h.clock.Advance(recentFor)
	h.send(sentNow(60, chanA, "hi"))
	h.sweep(t)
	if got := deletedIDs(h); len(got) != 0 {
		t.Errorf("deleted %v, want none", got)
	}
}

// TestAfterBanDropped: a message deleted after the ban is dropped from the chain; others pass, also
// an app's answer to someone else's click.
func TestAfterBanDropped(t *testing.T) {
	t.Parallel()
	h := newHarness(t, defaultRules())
	h.send(message(1, honeypotCh, spamText))
	h.client.Caches.AddMember(discord.Member{GuildID: guildID, User: discord.User{ID: userID}, RoleIDs: []snowflake.ID{plainRole}})
	for _, tt := range []struct {
		name string
		msg  discord.Message
		want core.Verdict
	}{
		{"theirs", sentNow(1, chanA, "hi"), core.Drop},
		{"their app's", appMessage(3603, chanA, "hi", userID, userInstalled()), core.Drop},
		{"their app's answer to another", appMessage(3604, chanA, "hi", clicker, userInstalled()), core.Pass},
		{"another's", messageFrom(3605, userID+1, chanA, "hi"), core.Pass},
	} {
		got, err := h.svc.m.OnMessage(t.Context(), &core.Message{Event: discordtest.GuildMessage(h.client, tt.msg)})
		if err != nil || got != tt.want {
			t.Errorf("%s: %v, %v; want %v", tt.name, got, err, tt.want)
		}
	}
	h.svc.flush()
}

// TestLeftoverCap: of more than maxLeftovers messages the latest are deleted, in bulk per channel.
func TestLeftoverCap(t *testing.T) {
	t.Parallel()
	h := newHarness(t, defaultRules())
	for i := range maxLeftovers + 10 {
		h.send(message(i, chanA, fmt.Sprint(i)))
	}
	hit := message(200, honeypotCh, spamText)
	h.send(hit)
	h.sweep(t)
	got := deletedIDs(h)
	for _, b := range h.rest.BulkDeletes() {
		got = append(got, b.MessageIDs...)
	}
	if len(got) != maxLeftovers || slices.Contains(got, messageID(10)) || !slices.Contains(got, messageID(11)) || !slices.Contains(got, hit.ID) {
		t.Errorf("deleted %d messages %v, want the last %d", len(got), got, maxLeftovers)
	}
	if n := len(h.rest.BulkDeletes()); n != 1 {
		t.Errorf("%d bulk deletes, want 1", n)
	}
}

// TestLeftoverCapWhileBanWaits: the list stays within maxLeftovers, the latest kept, while a flood
// comes behind a waiting ban.
func TestLeftoverCapWhileBanWaits(t *testing.T) {
	t.Parallel()
	r := newRecent()
	d := NewDetector(DupConfig{Channels: 3, Copies: 5, Window: time.Minute})
	token, _ := r.claimHoneypot(userID, clock())
	r.watch(d, userID, token, MessageRef{ChannelID: honeypotCh, MessageID: messageID(0)})
	const flood = 3 * maxLeftovers
	for i := range flood {
		p := Post{UserID: userID, ChannelID: chanA, MessageID: messageID(i + 1), At: sentAt(i + 1)}
		r.observe(d, p, clock(), func(Verdict) string { return "" })
	}
	got := r.users[userID].honeypot.left.msgs
	if len(got) != maxLeftovers || got[0].MessageID != messageID(flood-maxLeftovers+1) || got[len(got)-1].MessageID != messageID(flood) {
		t.Errorf("%d messages noted, %v; want the last %d", len(got), got, maxLeftovers)
	}
}

// TestAfterBanJoinedAgainUncached: an app's message for someone who joined again, whom the member cache
// lacks, stays: the action fetches them and looks at the join time again. Not joined again, it goes.
func TestAfterBanJoinedAgainUncached(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		joined time.Time
		want   int
	}{"joined again": {clock(), 0}, "joined long ago": {sentAt(-3600), 1}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, defaultRules())
			h.send(message(1, honeypotCh, spamText))
			h.rest.SetMember(discord.Member{GuildID: guildID, User: discord.User{ID: userID}, JoinedAt: &tt.joined, RoleIDs: []snowflake.ID{plainRole}})
			h.send(appMessage(3601, chanA, "hi", userID, userInstalled()))
			if n := countCalls(h.rest, discordtest.MethodGetMember); n != 1 {
				t.Errorf("%d member fetches, want 1", n)
			}
			if got := deletedIDs(h); len(got) != tt.want {
				t.Errorf("deleted %v, want %d", got, tt.want)
			}
		})
	}
}

// TestLeftoverJob: the module's jobs delete what is due, within a tick of it.
func TestLeftoverJob(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &fakeREST{}
		tc := clocktest.New(clock())
		m, _ := fakeModule(r, nil, tc.Now)
		ctx, cancel := context.WithCancel(t.Context())
		for _, j := range m.Jobs() {
			go func() { _ = j.Run(ctx) }()
		}
		hit(t, m, 1, userID)
		synctest.Wait()
		if got := r.deletedIDs(); len(got) != 0 {
			t.Errorf("deleted %v at the ban, want none", got)
		}
		tc.Advance(recentFor)
		time.Sleep(leftoverTick)
		synctest.Wait()
		if got := r.deletedIDs(); !slices.Equal(got, []snowflake.ID{messageID(1)}) {
			t.Errorf("deleted %v, want the honeypot message", got)
		}
		cancel()
		if err := m.Drain(t.Context()); err != nil {
			t.Error(err)
		}
	})
}

// TestLeftoversConcurrent: while members' bans run, their messages, the delete events and the sweep
// come from other goroutines. Each of their messages is deleted, by a delete event or the bot, and no
// bystander's.
func TestLeftoversConcurrent(t *testing.T) {
	t.Parallel()
	const members = 20
	r := &fakeREST{}
	tc := clocktest.New(clock())
	m, _, _ := fakeModuleClient(r, nil, tc.Now)
	ctx := t.Context()
	go func() { _ = m.queue.Job().Run(ctx) }()
	done := make(chan struct{})
	send := func(msg discord.Message) {
		if _, err := m.OnMessage(ctx, &core.Message{Event: discordtest.GuildMessage(nil, msg)}); err != nil {
			t.Error(err)
		}
	}
	id := func(member, n int) int { return 3000 + 10*member + n } // of member's message n
	for i := range members {
		user := userID + snowflake.ID(1000+i)
		go func() {
			send(messageFrom(id(i, 0), user, chanA, "a"))
			send(messageFrom(id(i, 1), user, honeypotCh, spamText))
			for n := 2; n < 8; n++ {
				send(messageFrom(id(i, n), user, chanB, "b"))
				send(messageFrom(id(i, n)+5000, user+5000, chanB, "b"))
			}
			done <- struct{}{}
		}()
		go func() {
			if err := m.onDelete(ctx, discordtest.GuildMessageDelete(nil, guildID, chanA, messageID(id(i, 0)))); err != nil {
				t.Error(err)
			}
			m.deleteLeftovers(ctx)
			done <- struct{}{}
		}()
	}
	for range 2 * members {
		waitFor(t, done, "the messages")
	}
	waitFor(t, m.queue.Settled(), "the bans")
	tc.Advance(recentFor)
	m.deleteLeftovers(ctx)
	waitFor(t, m.queue.Settled(), "the deletes")
	got := r.deletedIDs()
	for i := range members {
		for n := 1; n < 8; n++ {
			if !slices.Contains(got, messageID(id(i, n))) {
				t.Errorf("member %d's message %d is still up", i, n)
			}
			if slices.Contains(got, messageID(id(i, n)+5000)) {
				t.Errorf("a bystander's message %d was deleted", n)
			}
		}
	}
}
