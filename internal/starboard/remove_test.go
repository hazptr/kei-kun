package starboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

const g = discordtest.GuildID

// send hands ev to the module's handlers of its type, as the host does.
func (e *env) send(ev bot.Event) {
	e.t.Helper()
	var subs core.Subscriptions
	e.m.Listen(&subs)
	sent := false
	for _, s := range subs.List() {
		if s.Event == reflect.TypeOf(ev) {
			sent = true
			if err := s.Handle(e.t.Context(), ev); err != nil {
				e.t.Fatal(err)
			}
		}
	}
	if !sent {
		e.t.Fatalf("%T isn't listened to", ev)
	}
}

// up has a message in ch on the starboard, with 5 stars of 5 needed.
func (e *env) up(ch snowflake.ID, change func(*discord.Message)) discord.Message {
	e.t.Helper()
	e.set.Change(func(s *Settings) { s.Needed = 5 })
	m := e.message(ch, change)
	e.stars(&m, 5)
	e.after(lookAfter)
	if r, ok := e.row(&m); !ok || r.post == 0 {
		e.t.Fatalf("not posted: %+v", r)
	}
	return m
}

func (e *env) postOf(m *discord.Message) snowflake.ID {
	e.t.Helper()
	r, _ := e.row(m)
	return r.post
}

// change sets m's text, or what fn changes, as Discord has it, and is its event.
func (e *env) change(m *discord.Message, fn func(*discord.Message)) {
	e.t.Helper()
	fn(m)
	e.rest.SetMessage(*m)
	e.send(discordtest.GuildMessageUpdate(e.client, *m, discord.Message{}))
}

func (e *env) removeStars(m *discord.Message, left int) {
	e.t.Helper()
	e.rest.SetReactions(m.ID, star, discord.MessageReactionTypeNormal, users(fan, left)...)
	e.send(discordtest.ReactionRemove(e.client, g, m.ChannelID, m.ID, fan, starEmoji))
}

// hide denies everyone but the bot general, or gives it back.
func (e *env) hide(ch snowflake.ID, hidden bool) {
	e.t.Helper()
	extra := ""
	if hidden {
		extra = overwrites(overwriteJSON(g, 0, discord.PermissionViewChannel), overwriteJSON(botRole, discord.PermissionViewChannel, 0))
	}
	addChannel[discord.GuildTextChannel](e.t, e.client.Caches, ch, 0, "general", extra)
}

// TestWhenAPostGoes: each way a post goes, once with Discord answering and once with it failing at first, and
// whether more stars bring the message back.
func TestWhenAPostGoes(t *testing.T) {
	t.Parallel()
	type ways struct {
		name  string
		ch    snowflake.ID
		cause func(e *env, m *discord.Message)
		again bool // more stars post it anew
		stays bool // the post isn't the bot's to delete
	}
	del := func(e *env, m *discord.Message) {
		e.rest.RemoveMessage(m.ID)
		e.send(discordtest.GuildMessageDelete(e.client, g, m.ChannelID, m.ID))
	}
	for _, tt := range []ways{
		{name: "stars taken back", ch: general, cause: func(e *env, m *discord.Message) { e.removeStars(m, 2) }, again: true},
		{name: "reactions cleared", ch: general, cause: func(e *env, m *discord.Message) {
			e.rest.SetReactions(m.ID, star, discord.MessageReactionTypeNormal)
			e.send(discordtest.ReactionRemoveAll(e.client, g, m.ChannelID, m.ID))
		}, again: true},
		{name: "stars cleared", ch: general, cause: func(e *env, m *discord.Message) {
			e.rest.SetReactions(m.ID, star, discord.MessageReactionTypeNormal)
			e.send(discordtest.ReactionRemoveEmoji(e.client, g, m.ChannelID, m.ID, starEmoji))
		}, again: true},
		{name: "original deleted", ch: general, cause: del},
		{name: "original in a thread deleted", ch: thread, cause: del},
		{name: "original purged", ch: general, cause: func(e *env, m *discord.Message) {
			e.rest.RemoveMessage(m.ID)
			e.send(discordtest.BulkDelete(e.client, g, m.ChannelID, 1, m.ID, 2))
		}},
		{name: "its thread deleted", ch: thread, cause: func(e *env, m *discord.Message) {
			e.rest.RemoveMessage(m.ID)
			e.client.Caches.RemoveChannel(thread)
			e.send(discordtest.ThreadDelete(e.client, g, general, thread, discord.GuildThread{}))
		}},
		{name: "its channel deleted", ch: general, cause: func(e *env, m *discord.Message) {
			e.rest.RemoveMessage(m.ID)
			ch, _ := e.client.Caches.RemoveChannel(general)
			e.send(discordtest.ChannelDelete(e.client, g, general, ch))
		}},
		{name: "its thread's channel deleted", ch: thread, cause: func(e *env, m *discord.Message) {
			e.rest.RemoveMessage(m.ID)
			e.client.Caches.RemoveChannel(thread)
			ch, _ := e.client.Caches.RemoveChannel(general)
			e.send(discordtest.ChannelDelete(e.client, g, general, ch))
		}},
		{name: "text taken out", ch: general, cause: func(e *env, m *discord.Message) {
			e.change(m, func(m *discord.Message) { m.Content, m.Attachments = "", []discord.Attachment{{Filename: "a.zip"}} })
		}},
		{name: "picture flagged", ch: general, cause: func(e *env, m *discord.Message) {
			e.change(m, func(m *discord.Message) {
				m.Attachments = []discord.Attachment{{Flags: discord.AttachmentFlagContainsExplicitContent}}
			})
		}},
		{name: "picture flagged in the post", ch: general, cause: func(e *env, _ *discord.Message) {
			p := e.posts()[0]
			p.Components = scanned(t, discord.UnfurledMediaItemContentScanMetadataFlagIsGoreContent)
			e.send(discordtest.GuildMessageUpdate(e.client, p, discord.Message{}))
		}},
		{name: "channel closed", ch: general, cause: func(e *env, _ *discord.Message) {
			e.hide(general, true)
			e.after(sweepEvery)
			e.after(closedFor)
			e.hide(general, false)
		}, again: true},
		{name: "Delete data", ch: general, cause: func(e *env, _ *discord.Message) {
			if err := DeleteMember(e.t.Context(), e.pool, artist); err != nil {
				e.t.Fatal(err)
			}
		}},
		{name: "staff delete the post", ch: general, stays: true, cause: func(e *env, m *discord.Message) {
			post := e.postOf(m)
			e.rest.RemoveMessage(post)
			e.send(discordtest.GuildMessageDelete(e.client, g, board, post))
		}},
		{name: "staff purge it", ch: general, stays: true, cause: func(e *env, m *discord.Message) {
			post := e.postOf(m)
			e.rest.RemoveMessage(post)
			e.send(discordtest.BulkDelete(e.client, g, board, 1, post))
		}},
	} {
		for _, fails := range []error{nil, discordtest.RESTError(http.StatusBadGateway, 0), errLost} {
			t.Run(fmt.Sprintf("%s, first %v", tt.name, fails), func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				m := e.up(tt.ch, nil)
				e.clk.Advance(restFor)
				if fails != nil {
					e.rest.failNext(discordtest.MethodDeleteMessage, fails)
				}
				tt.cause(e, &m)
				e.after(lookAfter)
				if n := len(e.posts()); fails != nil && !tt.stays && tt.name != "channel closed" && tt.name != "Delete data" && n != 1 {
					t.Fatalf("%d posts though Discord failed", n)
				}
				e.after(sweepEvery)
				e.after(sweepEvery) // Delete data is seen by the first
				e.wantPosts("gone")
				if tt.stays && slices.Contains(e.rest.Methods(), discordtest.MethodDeleteMessage) {
					t.Error("deleted what staff had deleted")
				}
				e.stars(&m, 9)
				e.after(sweepEvery)
				if tt.again {
					e.wantPosts("again", "⭐ **9** · ")
				} else {
					e.wantPosts("for good")
				}
				if n := len(e.m.posts.off) + len(e.m.posts.wanted) + e.m.looks.due; n != 0 {
					t.Errorf("%d left to do", n)
				}
			})
		}
	}
}

// scanned are the components of a post with a picture whose scan found flags.
func scanned(tb testing.TB, flags discord.UnfurledMediaItemContentScanMetadataFlags) []discord.LayoutComponent {
	tb.Helper()
	var m discord.Message
	raw := fmt.Sprintf(`{"id":"1","components":[{"type":17,"components":[{"type":12,"items":[{"media":{"url":"https://a/b.png","content_scan_metadata":{"flags":%d}}}]}]}]}`, flags)
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		tb.Fatal(err)
	}
	return m.Components
}

// TestHalfTheStars: a post comes off under half of the stars it needed when it was posted, whatever is needed
// now.
func TestHalfTheStars(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		needed, left int
		goes         bool
	}{{5, 3, false}, {5, 2, true}, {4, 2, false}, {4, 1, true}, {2, 1, false}, {1, 0, true}} {
		e := newEnv(t)
		e.set.Change(func(s *Settings) { s.Needed = tt.needed })
		m := e.message(general, nil)
		e.stars(&m, tt.needed)
		e.after(lookAfter)
		e.set.Change(func(s *Settings) { s.Needed = 50 })
		e.removeStars(&m, tt.left)
		e.after(restFor)
		if n := len(e.posts()); (n == 0) != tt.goes {
			t.Errorf("%d of %d stars left: %d posts", tt.left, tt.needed, n)
		}
	}
}

// TestAuthorLeaves: the post stays.
func TestAuthorLeaves(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.up(general, nil)
	e.client.Caches.RemoveMember(g, artist)
	e.stars(&m, 6)
	e.after(sweepEvery)
	e.wantPosts("left", "⭐ **6** · ")
}

// TestStarboardDeleted: its posts are gone with it. The messages can be posted in the next one, but for those
// taken off for good. Missed while the bot was away, Discord says so.
func TestStarboardDeleted(t *testing.T) {
	t.Parallel()
	const next = snowflake.ID(1215000000000000059)
	for _, away := range []bool{false, true} {
		e := newEnv(t)
		m, off := e.up(general, nil), e.up(general, nil)
		post := e.postOf(&off)
		e.rest.RemoveMessage(post)
		e.send(discordtest.GuildMessageDelete(e.client, g, board, post))
		e.after(0)
		if away {
			e.start(false)
		}
		e.rest.RemoveMessage(e.postOf(&m))
		ch, _ := e.client.Caches.RemoveChannel(board)
		e.rest.gone = board
		if !away {
			e.send(discordtest.ChannelDelete(e.client, g, board, ch))
		}
		e.after(0)
		if _, ok := e.row(&m); ok {
			t.Errorf("away %v: the row stays", away)
		}
		addChannel[discord.GuildTextChannel](t, e.client.Caches, next, 0, "best-of-2", "")
		e.set.Change(func(s *Settings) { s.Channel = next })
		e.stars(&m, 6)
		e.stars(&off, 6)
		e.after(restLong)
		if r, _ := e.row(&m); r.starboard != next || r.post == 0 {
			t.Errorf("away %v: not posted in the new one: %+v", away, r)
		}
		if r, _ := e.row(&off); !r.blocked || r.post != 0 {
			t.Errorf("away %v: posted again: %+v", away, r)
		}
	}
}

// TestLostWithStarboard: a post whose answer was lost, and whose starboard was deleted since, is sent to the next
// one under a new nonce: under the old one Discord would answer with the lost post.
func TestLostWithStarboard(t *testing.T) {
	t.Parallel()
	const next = snowflake.ID(1215000000000000059)
	e := newEnv(t)
	m := e.message(general, nil)
	e.rest.loseNext = true
	e.stars(&m, 5)
	e.after(lookAfter)
	e.client.Caches.RemoveChannel(board)
	e.rest.gone = board
	addChannel[discord.GuildTextChannel](t, e.client.Caches, next, 0, "best-of-2", "")
	e.set.Change(func(s *Settings) { s.Channel = next })
	for range 3 {
		e.after(restLong)
	}
	if r, _ := e.row(&m); r.starboard != next || r.post == 0 {
		t.Errorf("not posted in the new one: %+v", r)
	}
	if c := e.rest.Created(); len(c) != 2 || c[0].Message.Nonce == c[1].Message.Nonce {
		t.Errorf("sent %d times, want twice, each with its own nonce", len(c))
	}
}

// TestNothingSure: what can't be read takes nothing off.
func TestNothingSure(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		does func(e *env)
	}{
		{"original refused", func(e *env) {
			e.rest.Fail(discordtest.MethodGetMessage, discordtest.RESTError(http.StatusForbidden, 50001))
		}},
		{"original fails", func(e *env) {
			e.rest.Fail(discordtest.MethodGetMessage, discordtest.RESTError(http.StatusInternalServerError, 0))
		}},
		{"stars fail", func(e *env) { e.rest.Fail(discordtest.MethodGetReactions, errLost) }},
		{"channel not cached", func(e *env) { e.client.Caches.RemoveChannel(general) }},
		{"starboard not cached", func(e *env) { e.client.Caches.RemoveChannel(board) }},
		{"roles not cached", func(e *env) { e.client.Caches.RemoveRolesByGuildID(g) }},
		{"server not cached", func(e *env) {
			e.client.Caches.RemoveGuild(g)
			e.client.Caches.RemoveChannelsByGuildID(g)
			e.client.Caches.RemoveRolesByGuildID(g)
			e.client.Caches.RemoveMembersByGuildID(g)
		}},
		{"members not listed", func(e *env) { e.listed.no.Store(true); e.client.Caches.RemoveMembersByGuildID(g) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			m := e.up(general, nil)
			tt.does(e)
			e.start(false)
			for range 5 {
				e.add(&m)
				e.after(restLong)
			}
			e.wantPosts(tt.name, "⭐ **5** · ")
			if r, _ := e.row(&m); r.removing || r.blocked || r.post == 0 {
				t.Errorf("row %+v", r)
			}
			if slices.Contains(e.rest.Methods(), discordtest.MethodDeleteMessage) {
				t.Error("deleted")
			}
		})
	}
}

// TestManyWhoDontCount: with more reactions than are read, too few that count aren't too few stars.
func TestManyWhoDontCount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.up(general, nil)
	e.starsBy(&m, users(1, maxPages*pageSize+5)...) // nobody here
	e.after(restFor)
	e.wantPosts("raided", "⭐ **5** · ")
}

// TestClosedChannels: the posts of a closed channel go newest first, one a second, until it is open again;
// one that stays open to those who see the starboard keeps them.
func TestClosedChannels(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var msgs [4]discord.Message
	for i := range msgs {
		msgs[i] = e.up([]snowflake.ID{general, thread, general, voice}[i], nil)
		e.clk.Advance(time.Second)
	}
	e.after(sweepEvery)
	e.hide(general, true)
	e.client.Caches.RemoveChannel(thread) // Discord takes a hidden channel's threads
	e.after(sweepEvery)
	e.after(closedFor)
	gone := func() (out []bool) {
		for i := range msgs {
			_, ok := e.row(&msgs[i])
			out = append(out, !ok)
		}
		return out
	}
	if got := gone(); !slices.Equal(got, []bool{false, false, true, false}) {
		t.Fatalf("gone %v, want the newest of the channel's", got)
	}
	e.after(closeEvery / 2)
	if got := gone(); !slices.Equal(got, []bool{false, false, true, false}) {
		t.Fatalf("gone %v half a second later", got)
	}
	e.after(closeEvery / 2)
	if got := gone(); !slices.Equal(got, []bool{false, true, true, false}) {
		t.Fatalf("gone %v a second later", got)
	}
	e.hide(general, false)
	e.after(closeEvery) // before the channels are compared again
	for range 5 {
		e.after(sweepEvery)
	}
	if got := gone(); !slices.Equal(got, []bool{false, true, true, false}) {
		t.Fatalf("gone %v after it opened", got)
	}
}

// TestClosedWhileDiscordFails: no more posts are marked while one waits, as the channel may open again.
func TestClosedWhileDiscordFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for range 3 {
		e.up(general, nil)
	}
	e.rest.Fail(discordtest.MethodDeleteMessage, discordtest.RESTError(http.StatusBadGateway, 0))
	e.hide(general, true)
	e.after(sweepEvery)
	e.after(closedFor)
	for range 20 {
		e.after(closeEvery)
	}
	if n := len(e.m.posts.off); n != 1 {
		t.Errorf("%d marked, want 1", n)
	}
}

// TestDeleteDataOff: what was deleted while the feature was off goes when it runs, also where the post's
// answer had been lost.
func TestDeleteDataOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.up(general, nil)
	e.rest.loseNext = true
	lost := e.message(general, nil)
	e.stars(&lost, 5)
	e.after(lookAfter)
	if len(e.posts()) != 2 {
		t.Fatal("not posted")
	}
	if err := DeleteMember(t.Context(), e.pool, artist); err != nil {
		t.Fatal(err)
	}
	e.clk.Advance(landWithin)
	e.start(false)
	e.after(0)
	e.wantPosts("on again")
	for _, m := range []*discord.Message{&m, &lost} {
		if r, ok := e.row(m); !ok || !r.blocked || r.removing || r.post != 0 {
			t.Errorf("row %+v %v", r, ok)
		}
	}
}

// TestNeverLanded: a post to delete that isn't there is looked for again before it is given up.
func TestNeverLanded(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	if ok, err := e.m.db.start(t.Context(), &posting{message: m.ID, channel: general, author: artist, starboard: board, stars: 5, needed: 5, at: e.clk.Now()}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := DeleteMember(t.Context(), e.pool, artist); err != nil {
		t.Fatal(err)
	}
	e.after(0)
	if r, _ := e.row(&m); !r.removing {
		t.Error("given up at once")
	}
	e.after(landWithin)
	if r, ok := e.row(&m); !ok || r.removing || !r.blocked {
		t.Errorf("row %+v %v", r, ok)
	}
}

// TestEdited: an edited original shows in its post after 5 seconds, a link's picture taken out too; one of an
// old post within 10 minutes of its last edit, though one that may no longer be shown comes off at once. What
// changes nothing edits nothing.
func TestEdited(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	gif := func(m *discord.Message) {
		m.Embeds = []discord.Embed{{Type: discord.EmbedTypeGifV, Video: &discord.EmbedResource{URL: "https://example.com/a.mp4"}}}
	}
	m := e.up(general, gif)
	e.clk.Advance(restFor)
	edits := func() int { return len(e.rest.Updated()) }
	e.change(&m, func(m *discord.Message) { m.Pinned = true })
	e.after(lookAfter)
	if n := edits(); n != 0 {
		t.Fatalf("%d edits for a pin", n)
	}
	for i, fn := range []func(*discord.Message){
		func(m *discord.Message) { m.Content = "Now with a name" },
		func(m *discord.Message) { m.Embeds = nil },
	} {
		e.clk.Advance(restFor)
		e.change(&m, fn)
		e.after(lookAfter)
		if n := edits(); n != i+1 {
			t.Fatalf("%d edits after change %d", n, i)
		}
	}
	e.clk.Advance(oldPost)
	text := func(s string) {
		e.change(&m, func(m *discord.Message) { m.Content = s })
		e.after(restFor)
	}
	text("a")
	text("b")
	if n := edits(); n != 3 {
		t.Fatalf("%d edits of an old post, want one more", n)
	}
	e.after(restLong)
	if n := edits(); n != 4 {
		t.Fatalf("%d edits 10 minutes later", n)
	}
	text("c")
	m.Attachments = []discord.Attachment{{Filename: "a.zip"}}
	text("")
	e.wantPosts("nothing to show")
}

// TestAtStart: what happened while the bot was away: originals deleted, edited, and with fewer or more stars.
// The newest first, one a second, then those posted more than 30 days ago.
func TestAtStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	old := e.up(general, nil)
	e.rest.RemoveMessage(old.ID)
	e.clk.Advance(maxAge + time.Hour)
	same, more, fewer, edited, deleted := e.up(general, nil), e.up(general, nil), e.up(general, nil), e.up(general, nil), e.up(general, nil)
	e.after(restFor)
	e.rest.RemoveMessage(deleted.ID)
	edited.Content = "Another text"
	e.rest.SetMessage(edited)
	e.rest.SetReactions(fewer.ID, star, discord.MessageReactionTypeNormal, users(fan, 1)...)
	e.rest.SetReactions(more.ID, star, discord.MessageReactionTypeNormal, users(fan, 8)...)
	e.start(false)
	e.after(0)
	if _, ok := e.row(&deleted); ok {
		t.Error("the newest wasn't first")
	}
	if n := len(e.posts()); n != 5 {
		t.Errorf("%d posts after the first look", n)
	}
	calls := e.calls(func() {
		for range 10 {
			e.after(checkEvery)
		}
	})
	e.wantPosts("checked", "⭐ **5** · ", "⭐ **8** · ", "⭐ **5** · ")
	if n := count(calls, discordtest.MethodUpdateMessage); n != 2 {
		t.Errorf("%d edits, want 2", n)
	}
	if n := count(calls, discordtest.MethodGetMessage); n != 5 {
		t.Errorf("%d originals read, want 5 (%d is the last)", n, same.ID)
	}
	e.send(discordtest.GuildReady(e.client, g)) // a new session
	if calls = e.calls(func() { e.after(restLong) }); count(calls, discordtest.MethodGetMessage) != 1 {
		t.Errorf("calls %v after a new session", calls)
	}
}

func count(list []string, s string) (n int) {
	for _, x := range list {
		if x == s {
			n++
		}
	}
	return n
}

// TestCheckOrder: after a gap the newest 500 of the last 30 days, then all others, which go on where they were
// when the next gap comes.
func TestCheckOrder(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	list := make([]listing, 2*maxChecked)
	for i := range list { // the message's ID says how old the post is
		post := snowflake.New(e.clk.Now()) - snowflake.ID(i)
		list[i] = listing{message: snowflake.ID(i + 1), at: standing{channel: general, starboard: board, post: post, stored: true}}
	}
	e.m.posts.load(list, e.clk.Now())
	next := func(n int) (first, last snowflake.ID) {
		o := &e.m.job.originals
		for i := range n {
			e.clk.Advance(checkOthers)
			before := slices.Concat(o.newest, o.others)
			if i == 0 && len(before) > 0 {
				first = before[0]
			}
			e.m.checkOriginals()
			if len(before) > 0 {
				last = before[0]
			}
			e.m.looks = newSchedule()
		}
		return first, last
	}
	e.m.checkOriginals()
	if first, last := next(maxChecked + 9); first != 2 || last != maxChecked+10 {
		t.Errorf("read %d to %d", first, last)
	}
	e.m.posts.forget(maxChecked + 11)
	e.m.missed.Store(true)
	e.clk.Advance(checkOthers)
	e.m.checkOriginals()
	if first, last := next(maxChecked); first != 2 || last != maxChecked+12 {
		t.Errorf("after a gap read %d to %d", first, last)
	}
	if first, last := next(maxChecked - 2); first != maxChecked+13 || last != maxChecked+10 {
		t.Errorf("then %d to %d", first, last)
	}
	if o := &e.m.job.originals; len(o.newest)+len(o.others) != 0 {
		t.Errorf("%d and %d left", len(o.newest), len(o.others))
	}
	e.m.missed.Store(true)
	e.m.checkOriginals()
	e.clk.Advance(checkEvery)
	e.m.job.newest = nil
	if wait := e.m.checkOriginals(); wait != checkOthers-checkEvery {
		t.Errorf("the others wait %s", wait)
	}
}

// TestEventsBeforeLoad: deletions that come before the posts are read count.
func TestEventsBeforeLoad(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	a, b, c := e.up(general, nil), e.up(thread, nil), e.up(voice, nil)
	e.start(false)
	post := e.postOf(&c)
	e.rest.RemoveMessage(post)
	e.send(discordtest.GuildMessageDelete(e.client, g, general, a.ID))
	e.send(discordtest.ThreadDelete(e.client, g, general, thread, discord.GuildThread{}))
	e.send(discordtest.GuildMessageDelete(e.client, g, board, post))
	e.after(0)
	e.wantPosts("all gone")
	if _, ok := e.row(&b); ok {
		t.Error("the thread's row stays")
	}
	if r, _ := e.row(&c); !r.blocked {
		t.Error("staff's delete isn't for good")
	}
}

// TestDeletedWhilePosted: an original deleted during its look isn't posted, or its post goes; a post deleted
// before its answer came is staff's delete.
func TestDeletedWhilePosted(t *testing.T) {
	t.Parallel()
	for _, method := range []string{discordtest.MethodGetReactions, discordtest.MethodCreateMessage} {
		e := newEnv(t)
		m := e.message(general, nil)
		e.rest.during = map[string]func(){method: func() {
			if n := e.m.posts.messagesDeleted(general, []snowflake.ID{m.ID}); n != 1 {
				t.Errorf("%s: %d noted", method, n)
			}
		}}
		e.stars(&m, 5)
		e.after(lookAfter)
		e.wantPosts(method)
		if _, ok := e.row(&m); ok {
			t.Errorf("%s: a row is left", method)
		}
	}
	e := newEnv(t)
	m := e.message(general, nil)
	e.rest.landed = func(post snowflake.ID) {
		e.rest.RemoveMessage(post)
		e.m.posts.messagesDeleted(board, []snowflake.ID{post})
	}
	e.stars(&m, 5)
	e.after(lookAfter)
	if r, _ := e.row(&m); !r.blocked {
		t.Errorf("row %+v, want staff's delete", r)
	}
	if n := len(e.m.posts.strays) + len(e.m.posts.sending); n != 0 {
		t.Errorf("%d kept", n)
	}
}

// TestOwnDeletes: the event of the bot's own delete isn't staff's, before the call's answer and after, also when
// the job runs in between.
func TestOwnDeletes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.up(general, nil)
	post := e.postOf(&m)
	own := func() {
		e.m.posts.messagesDeleted(board, []snowflake.ID{post})
		if err := e.m.storeFates(t.Context()); err != nil {
			t.Error(err)
		}
	}
	e.rest.during = map[string]func(){discordtest.MethodDeleteMessage: own}
	e.removeStars(&m, 1)
	e.after(restFor)
	own()
	e.after(0)
	if r, ok := e.row(&m); ok {
		t.Errorf("row %+v", r)
	}
}

// TestStarDuringRemoval: a star that comes while the post is being taken off counts afterwards.
func TestStarDuringRemoval(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.up(general, nil)
	e.rest.during = map[string]func(){discordtest.MethodDeleteMessage: func() { e.stars(&m, 7) }}
	e.removeStars(&m, 1)
	e.after(restFor)
	e.after(restFor)
	e.after(restFor)
	e.wantPosts("anew", "⭐ **7** · ")
}

// TestStoredFirst: what is to be deleted is in the database before Discord is asked, is stored later when that
// fails, and outlives a crash and a shutdown.
func TestStoredFirst(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.up(general, nil)
	e.rest.during = map[string]func(){discordtest.MethodDeleteMessage: func() {
		if r, _ := e.row(&m); !r.removing {
			t.Error("not marked")
		}
	}}
	e.rest.failNext(discordtest.MethodDeleteMessage, errLost)
	e.rest.RemoveMessage(m.ID)
	e.send(discordtest.GuildMessageDelete(e.client, g, general, m.ID))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	e.m.takeOffDue(ctx)
	if len(e.m.posts.wanted) != 1 {
		t.Fatal("forgotten though it wasn't stored")
	}
	e.after(0)
	e.wantPosts("Discord failed", "⭐ **5** · ")
	e.start(false)
	e.after(0)
	e.wantPosts("after the crash")

	n := e.up(general, nil)
	e.rest.RemoveMessage(n.ID)
	e.send(discordtest.GuildMessageDelete(e.client, g, general, n.ID))
	if err := e.m.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.row(&n); !r.removing {
		t.Error("lost at shutdown")
	}
}

// TestLockedOut: a post in a channel the bot can't see any more isn't asked for; health says that it waits.
func TestLockedOut(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.up(general, nil)
	addChannel[discord.GuildTextChannel](t, e.client.Caches, board, 0, "best-of", overwrites(overwriteJSON(botRole, 0, discord.PermissionViewChannel)))
	e.rest.RemoveMessage(m.ID)
	e.send(discordtest.GuildMessageDelete(e.client, g, general, m.ID))
	for range 5 {
		e.after(restLong)
	}
	if slices.Contains(e.rest.Methods(), discordtest.MethodDeleteMessage) {
		t.Error("asked")
	}
	h := e.m.Health(t.Context())
	if !slices.ContainsFunc(h.Problems, func(p core.Problem) bool { return p.Text.English() == msgHealthStuck().English() }) {
		t.Errorf("problems %+v", h.Problems)
	}
	addChannel[discord.GuildTextChannel](t, e.client.Caches, board, 0, "best-of", "")
	e.after(restLong)
	e.wantPosts("let in again")
}

// TestRemovalsDuringFlood: deletions don't wait behind the looks of a flood, none is dropped, and at most 100
// wait in the queue.
func TestRemovalsDuringFlood(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.after(0)
	list := make([]listing, 300)
	for i := range list {
		m := e.message(general, nil)
		p, err := e.rest.CreateMessage(board, discord.MessageCreate{Content: "a post"})
		if err != nil {
			t.Fatal(err)
		}
		e.m.hourly = hourly{}
		if _, err := e.pool.Exec(t.Context(), `INSERT INTO starboard_posts (guild_id, message_id, channel_id, post_channel_id, post_id, stars, needed, nonce)
VALUES ($1, $2, $3, $4, $5, 5, 5, '')`, int64(g), int64(m.ID), int64(general), int64(board), int64(p.ID)); err != nil {
			t.Fatal(err)
		}
		list[i] = listing{message: m.ID, at: standing{channel: general, starboard: board, post: p.ID, stored: true}}
	}
	e.m.posts.load(list, e.clk.Now())
	for range maxWaiting + 100 {
		m := e.message(general, nil)
		e.add(&m)
	}
	ids := make([]snowflake.ID, len(list))
	for i := range list {
		ids[i] = list[i].message
	}
	e.send(discordtest.BulkDelete(e.client, g, general, ids...))
	e.after(lookAfter)
	methods := e.rest.Methods()
	if first := slices.Index(methods, discordtest.MethodDeleteMessage); count(methods[:first], discordtest.MethodGetMessage) > 50 {
		t.Error("the first deletion waited behind looks")
	}
	if n := count(methods, discordtest.MethodDeleteMessage); n != len(list) {
		t.Errorf("%d deleted", n)
	}
	if s := e.m.queue.Stats(); s.Dropped != 0 {
		t.Errorf("%d dropped", s.Dropped)
	}
	if up, err := e.m.db.up(t.Context()); err != nil || up != 0 {
		t.Errorf("%d up, %v", up, err)
	}
}

// TestRemoveAtMost: so many deletions are handed over at once, the newest message's first.
func TestRemoveAtMost(t *testing.T) {
	t.Parallel()
	p := newPosts()
	list := make([]listing, 250)
	for i := range list {
		list[i] = listing{message: snowflake.ID(i + 1), removing: true, at: standing{post: snowflake.ID(1000 + i), stored: true}}
	}
	p.load(list, noon)
	due, _ := p.remove(noon)
	if len(due) != maxRemovals || due[0] != 250 {
		t.Fatalf("%d due, first %d", len(due), due[0])
	}
	if more, _ := p.remove(noon); len(more) != 0 {
		t.Errorf("%d more", len(more))
	}
	p.tried(due[0], noon)
	p.forget(due[1])
	if more, wait := p.remove(noon); len(more) != 2 || wait != retryFirst {
		t.Errorf("%d more, wait %s", len(more), wait)
	}
}

// TestClosedRule: who a starboard is open to decides, not a role that is kept out of the channel.
func TestClosedRule(t *testing.T) {
	t.Parallel()
	view, history := discord.PermissionViewChannel, discord.PermissionReadMessageHistory
	for _, tt := range []struct {
		name       string
		board, src string // further JSON of the channels
		want       access
	}{
		{"both open", "", "", accessOpen},
		{"closed to everyone", "", overwrites(overwriteJSON(g, 0, view)), accessClosed},
		{"no history", "", overwrites(overwriteJSON(g, 0, history)), accessClosed},
		{"a role kept out", "", overwrites(overwriteJSON(staffRole, 0, view)), accessOpen},
		{"both for staff", overwrites(overwriteJSON(g, 0, view), overwriteJSON(staffRole, view, 0)), overwrites(overwriteJSON(g, 0, view), overwriteJSON(staffRole, view, 0)), accessOpen},
		{"starboard for staff, open channel", overwrites(overwriteJSON(g, 0, view), overwriteJSON(staffRole, view, 0)), "", accessOpen},
		{"starboard for staff, who lost the channel", overwrites(overwriteJSON(g, 0, view), overwriteJSON(staffRole, view, 0)), overwrites(overwriteJSON(staffRole, 0, view)), accessClosed},
		{"private starboard opened", "", overwrites(overwriteJSON(g, 0, view), overwriteJSON(staffRole, view, 0)), accessClosed},
		{"age-restricted since", "", `,"nsfw":true`, accessClosed},
		{"both age-restricted", `,"nsfw":true`, `,"nsfw":true`, accessOpen},
		{"hidden from the bot", "", fmt.Sprintf(`,"flags":%d`, discord.ChannelFlagObfuscated), accessHidden},
		{"starboard hidden from the bot", fmt.Sprintf(`,"flags":%d`, discord.ChannelFlagObfuscated), overwrites(overwriteJSON(g, 0, view)), accessUnknown},
	} {
		c := discordtest.Client(&discordtest.Rest{}).Caches
		seed(t, c, noon)
		addChannel[discord.GuildTextChannel](t, c, board, 0, "best-of", tt.board)
		addChannel[discord.GuildTextChannel](t, c, general, 0, "general", tt.src)
		if got := accessOf(c, board, general); got != tt.want {
			t.Errorf("%s: %d, want %d", tt.name, got, tt.want)
		}
		b, _ := c.Channel(board)
		if src, _ := c.Channel(general); tt.want.shut() && refused(c, b, src) == "" {
			t.Errorf("%s: closed, and new posts are let through", tt.name)
		}
		c.RemoveChannel(general)
		if accessOf(c, board, general) != accessUnknown {
			t.Errorf("%s: known when not cached", tt.name)
		}
	}
}

// TestPostEventsWait: the handlers of edits and deletions ask nothing of Discord nor the database, whether the
// posts are read or not.
func TestPostEventsWait(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.up(general, nil)
	post := e.postOf(&m)
	e.after(restFor)
	all := func() {
		e.send(discordtest.GuildMessageUpdate(e.client, m, discord.Message{}))
		e.send(discordtest.GuildMessageUpdate(e.client, discord.Message{ID: post, ChannelID: board}, discord.Message{}))
		e.send(discordtest.GuildMessageDelete(e.client, g, general, m.ID))
		e.send(discordtest.BulkDelete(e.client, g, board, post))
		e.send(discordtest.ThreadDelete(e.client, g, general, thread, discord.GuildThread{}))
		e.send(discordtest.ChannelDelete(e.client, g, board, nil))
		e.send(discordtest.GuildReady(e.client, g))
		e.m.EventsDropped(t.Context(), core.EventDrops{Events: map[string]int64{"GuildMessageDelete": 1}})
	}
	defer e.rest.Forbid(t)()
	if n := e.queries(all); n != 0 {
		t.Errorf("%d statements", n)
	}
	e.start(false)
	if n := e.queries(all); n != 0 {
		t.Errorf("%d statements before the posts are read", n)
	}
	if !e.m.missed.Load() || len(e.m.posts.early) == 0 {
		t.Error("nothing noted")
	}
}

// TestScheduleChanged: a changed message is looked at 5 seconds later though its count rests for 10 minutes,
// at most every 30 seconds, and has room of its own.
func TestScheduleChanged(t *testing.T) {
	t.Parallel()
	s := newSchedule()
	takeOne := func(d time.Duration, want int) look {
		t.Helper()
		got, _ := s.take(at(d), time.Hour, never)
		if len(got) != want {
			t.Fatalf("at %s: %+v, want %d", d, got, want)
		}
		if want == 0 {
			return look{}
		}
		return got[0]
	}
	s.note(1, 2, true, false, at(0), 0)
	l := takeOne(0, 1)
	s.done(l, outcome{rest: restLong, edited: true}, at(0))
	s.note(1, 2, true, false, at(time.Minute), lookAfter)
	takeOne(2*time.Minute, 0)
	s.changed(1, 2, at(2*time.Minute), lookAfter)
	if l = takeOne(2*time.Minute+lookAfter, 1); !l.added || !l.edited.Equal(at(0)) {
		t.Errorf("look %+v", l)
	}
	s.changed(1, 2, at(3*time.Minute), 0) // during the look
	s.done(l, outcome{again: true, rest: 8 * time.Minute}, at(3*time.Minute))
	takeOne(3*time.Minute+restFor-1, 0)
	l = takeOne(3*time.Minute+restFor, 1)
	if !l.added {
		t.Error("a look that couldn't be made forgets the star")
	}
	s.done(l, outcome{}, at(4*time.Minute))
	for i := range maxWaiting {
		s.note(snowflake.ID(100+i), 2, true, false, noon, 0)
	}
	if s.note(9000, 2, true, false, noon, 0) || !s.changed(9001, 2, noon, 0) {
		t.Error("no room of its own")
	}
	for i := range maxChanged {
		s.changed(snowflake.ID(10_000+i), 2, noon, 0)
	}
	if s.changed(9002, 2, noon, 0) || s.due != maxWaiting+maxChanged {
		t.Errorf("%d wait", s.due)
	}
}

// TestFlagged: any of the scans Discord makes.
func TestFlagged(t *testing.T) {
	t.Parallel()
	for flags, want := range map[discord.UnfurledMediaItemContentScanMetadataFlags]bool{0: false, 1: true, 2: true, 4: true, 1 << 10: false} {
		if got := flagged(scanned(t, flags)); got != want {
			t.Errorf("flags %d: %v", flags, got)
		}
	}
}

// TestMembersLeave: who left takes no star back: the post stays with its number, after a restart and with another
// star. One taken back counts.
func TestMembersLeave(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		leave, then int // then: the stars under the original, of the first fans
		want        []string
	}{
		{"3 of 5", 3, 5, []string{"⭐ **5** · "}},
		{"all", 5, 5, []string{"⭐ **5** · "}},
		{"4, and one more star", 4, 6, []string{"⭐ **5** · "}},
		{"1, and 3 more stars", 1, 8, []string{"⭐ **7** · "}},
		{"3, and one taken back", 3, 4, []string{"⭐ **4** · "}},
		{"3, and 3 taken back", 3, 2, nil},
	} {
		e := newEnv(t)
		m := e.up(general, nil)
		for i := range tt.leave {
			e.client.Caches.RemoveMember(g, fan+snowflake.ID(i))
		}
		e.rest.SetReactions(m.ID, star, discord.MessageReactionTypeNormal, users(fan, tt.then)...)
		e.clk.Advance(restLong)
		e.start(false)
		e.after(0)
		e.after(restFor)
		e.wantPosts(tt.name, tt.want...)
	}
}

// problems are the texts of the health problems, with the channel each is about.
func (e *env) problems() (out []string) {
	list := e.m.Health(e.t.Context()).Problems
	for i := range list {
		p := &list[i]
		text := p.Text.English()
		if ch, ok := p.Subject.(core.ChannelID); ok {
			text = fmt.Sprintf("%d: %s", ch, text)
		}
		out = append(out, text)
	}
	return out
}

// TestClosedWait: the posts of a closed channel go after 10 minutes without a break, and health says so from the
// start. After whatever breaks it, or hides what was, it must be seen closed for as long anew.
func TestClosedWait(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		breaks func(e *env)
	}{
		{"opened", func(e *env) { e.hide(general, false); e.after(sweepEvery); e.hide(general, true) }},
		{"restart", func(e *env) { e.start(false) }},
		{"new session", func(e *env) { e.send(discordtest.GuildReady(e.client, g)) }},
		{"end of an outage", func(e *env) { e.send(discordtest.GuildAvailable(e.client, g)) }},
		{"channel not cached", func(e *env) { e.client.Caches.RemoveChannel(general); e.after(sweepEvery); e.hide(general, true) }},
		{"members not listed", func(e *env) { e.listed.no.Store(true); e.after(readyEvery); e.listed.no.Store(false) }},
		{"gateway down", func(e *env) { // for longer than the wait
			e.link.down.Store(true)
			for range 20 {
				e.after(sweepEvery)
			}
			if n := len(e.posts()); n != 2 {
				t.Fatalf("%d posts left while the gateway was down", n)
			}
			e.link.down.Store(false)
		}},
		{"hidden from the bot", func(e *env) {
			addChannel[discord.GuildTextChannel](t, e.client.Caches, general, 0, "general", fmt.Sprintf(`,"flags":%d`, discord.ChannelFlagObfuscated))
			e.after(sweepEvery)
			e.hide(general, true)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.up(general, nil)
			e.up(general, nil)
			e.after(sweepEvery)
			stay := func(minutes int) {
				t.Helper()
				for range minutes {
					e.after(sweepEvery)
				}
				if n := len(e.posts()); n != 2 {
					t.Fatalf("%d posts left", n)
				}
			}
			e.hide(general, true)
			e.after(sweepEvery)
			warning := fmt.Sprintf("%d: Channel closed: 2 posts go in ", general)
			if got := e.problems(); !slices.Equal(got, []string{warning + "10m"}) {
				t.Errorf("problems %q", got)
			}
			stay(9)
			if got := e.problems(); !slices.Equal(got, []string{warning + "1m"}) {
				t.Errorf("problems %q after 9 minutes", got)
			}
			tt.breaks(e)
			e.after(sweepEvery)
			if got := e.problems(); !slices.Equal(got, []string{warning + "10m"}) {
				t.Errorf("problems %q after the break", got)
			}
			stay(9)
			e.after(sweepEvery)
			if got := e.problems(); !slices.Equal(got, []string{"Deleting 1 post of closed channels"}) {
				t.Errorf("problems %q when they go", got)
			}
			e.after(closeEvery)
			e.wantPosts("closed for good")
			e.after(sweepEvery)
			if got := e.problems(); len(got) != 0 {
				t.Errorf("problems %q at the end", got)
			}
		})
	}
}

// TestHiddenWait: the bot's role loses its right to see the channels, and the starboard lets it in by itself.
// Nothing goes for a day, and staff can undo it.
func TestHiddenWait(t *testing.T) {
	t.Parallel()
	for _, undone := range []bool{true, false} {
		e := newEnv(t)
		msgs := []discord.Message{e.up(general, nil), e.up(voice, nil), e.up(thread, nil)}
		e.after(sweepEvery)
		role := func(server discord.Permissions) {
			e.client.Caches.AddRole(discord.Role{ID: g, GuildID: g})
			e.client.Caches.AddRole(discord.Role{ID: staffRole, GuildID: g, Permissions: discord.PermissionsAllText | discord.PermissionConnect})
			e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: g, Permissions: server, Tags: &discord.RoleTag{BotID: new(discordtest.SelfID)}})
		}
		addChannel[discord.GuildTextChannel](t, e.client.Caches, board, 0, "best-of", overwrites(overwriteJSON(botRole, Permissions, 0)))
		hide := func(flags discord.ChannelFlags) {
			addChannel[discord.GuildTextChannel](t, e.client.Caches, general, 0, "general", fmt.Sprintf(`,"flags":%d`, flags))
			addChannel[discord.GuildVoiceChannel](t, e.client.Caches, voice, 2, "lounge", fmt.Sprintf(`,"flags":%d`, flags))
		}
		role(0)
		hide(discord.ChannelFlagObfuscated)
		e.after(sweepEvery)
		if got := e.problems(); !slices.Equal(got, []string{"2 channels hidden from the bot: 3 posts go in 1d"}) {
			t.Errorf("problems %q", got)
		}
		for range 24*60 - 1 {
			e.after(sweepEvery)
		}
		if n := len(e.posts()); n != len(msgs) {
			t.Fatalf("%d posts left within the day", n)
		}
		if undone {
			role(Permissions | discord.PermissionConnect)
			hide(0)
		}
		for range 5 {
			e.after(sweepEvery)
		}
		if n := len(e.posts()); (n == len(msgs)) != undone || !undone && n != 0 {
			t.Errorf("undone %v: %d posts left", undone, n)
		}
		if got := e.problems(); undone && len(got) != 0 {
			t.Errorf("problems %q", got)
		}
	}
}

// TestHiddenAsClosed: a channel closed to everyone, the bot included, waits as one hidden from the bot, whether
// Discord has said so yet or not.
func TestHiddenAsClosed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.up(general, nil)
	addChannel[discord.GuildTextChannel](t, e.client.Caches, general, 0, "general", overwrites(overwriteJSON(g, 0, discord.PermissionViewChannel)))
	e.client.Caches.AddRole(discord.Role{ID: botRole, GuildID: g, Permissions: discord.PermissionSendMessages})
	b := between{board, general}
	if e.m.access(b) != accessHidden {
		t.Errorf("%d, want hidden", e.m.access(b))
	}
	e.client.Caches.RemoveMember(g, discordtest.SelfID)
	if e.m.access(b) != accessUnknown {
		t.Errorf("%d without the bot's roles, want unknown", e.m.access(b))
	}
}

// TestOpenedIsReadAgain: what was missed while a channel was closed is made good when it opens.
func TestOpenedIsReadAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m, gone := e.up(general, nil), e.up(general, nil)
	e.after(restLong)
	e.hide(general, true)
	e.after(sweepEvery)
	e.stars(&m, 7) // looked at while the channel is closed
	e.rest.RemoveMessage(gone.ID)
	e.after(sweepEvery)
	e.wantPosts("closed", "⭐ **5** · ", "⭐ **5** · ")
	e.hide(general, false)
	e.after(sweepEvery)
	e.after(restFor)
	e.wantPosts("open", "⭐ **7** · ")
}

// TestForgetsWhatWasShown: Delete data and staff's delete leave neither the checksum nor the stars, and an edit or
// a posting that ends later brings nothing back.
func TestForgetsWhatWasShown(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		does func(e *env, m *discord.Message)
	}{
		{"Delete data", func(e *env, _ *discord.Message) {
			if err := DeleteMember(e.t.Context(), e.pool, artist); err != nil {
				e.t.Fatal(err)
			}
		}},
		{"staff's delete", func(e *env, m *discord.Message) {
			if err := e.m.db.block(e.t.Context(), []snowflake.ID{m.ID}); err != nil {
				e.t.Fatal(err)
			}
			if err := e.m.db.posted(e.t.Context(), m.ID, 5); err != nil {
				e.t.Fatal(err)
			}
		}},
		{"flagged", func(e *env, m *discord.Message) {
			e.m.decide(e.t.Context(), m.ID, comesOffGood, "")
			e.after(0)
		}},
	} {
		e := newEnv(t)
		m := e.up(general, nil)
		if r, _ := e.row(&m); r.shown == 0 || r.stars == 0 {
			t.Fatalf("%s: row %+v", tt.name, r)
		}
		tt.does(e, &m)
		if err := e.m.db.setShown(t.Context(), m.ID, 6, 7, 8); err != nil {
			t.Fatal(err)
		}
		r, _ := e.row(&m)
		if !r.blocked || r.shown != 0 || r.stars != 0 || r.counted != 0 {
			t.Errorf("%s: row %+v", tt.name, r)
		}
		if !r.removing && r.post != 0 {
			t.Errorf("%s: post %d counts as up", tt.name, r.post)
		}
	}
}

// TestNoContent: without the Message Content intent Discord answers messages with nothing in them. No post goes
// or loses what it shows, and nothing is posted.
func TestNoContent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sticker := []discord.MessageSticker{{Name: "s"}}
	msgs := []discord.Message{e.up(general, nil), e.up(general, func(m *discord.Message) { m.StickerItems = sticker })}
	for i := range msgs {
		e.change(&msgs[i], func(m *discord.Message) { m.Content = "" })
	}
	fresh := e.message(general, func(m *discord.Message) { m.Content = "" })
	e.stars(&fresh, 5)
	calls := e.calls(func() {
		e.after(restFor)
		e.start(false)
		for range 5 {
			e.after(checkOthers)
		}
	})
	e.wantPosts("no content", "⭐ **5** · ", "⭐ **5** · ")
	if count(calls, discordtest.MethodGetMessage) < 5 || count(calls, discordtest.MethodUpdateMessage) != 0 {
		t.Errorf("calls %v", calls)
	}
}

// TestStaffDeletedWhileAway: a post staff deleted while the bot was away isn't posted again when its stars fall
// and come back: the bot's own delete finds it gone. After an attempt of its own that proves nothing.
func TestStaffDeletedWhileAway(t *testing.T) {
	t.Parallel()
	for _, tried := range []bool{false, true} {
		e := newEnv(t)
		m := e.up(general, nil)
		post := e.postOf(&m)
		if tried {
			e.rest.failNext(discordtest.MethodDeleteMessage, errLost)
			e.rest.during = map[string]func(){discordtest.MethodDeleteMessage: func() { e.rest.RemoveMessage(post) }}
		} else {
			e.rest.RemoveMessage(post)
			e.start(false)
		}
		e.removeStars(&m, 1)
		e.after(restFor)
		e.after(retryFirst)
		e.stars(&m, 9)
		e.after(restFor)
		if n := len(e.posts()); (n == 1) != tried {
			t.Errorf("tried %v: %d posts", tried, n)
		}
	}
}

// hideFromBot hides general from the bot, or gives it back.
func (e *env) hideFromBot(hidden bool) {
	e.t.Helper()
	extra := ""
	if hidden {
		extra = fmt.Sprintf(`,"flags":%d`, discord.ChannelFlagObfuscated)
	}
	addChannel[discord.GuildTextChannel](e.t, e.client.Caches, general, 0, "general", extra)
}

// TestClosedAcrossRestarts: a bot that restarts every hour takes the posts of a hidden channel off after a day all
// the same. The gaps count neither as open nor as a check.
func TestClosedAcrossRestarts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.up(general, nil)
	e.up(thread, nil)
	e.after(sweepEvery)
	e.hideFromBot(true)
	e.after(sweepEvery)
	gone := -1
	for h := range 48 {
		for range 59 {
			e.after(sweepEvery)
		}
		if n := len(e.posts()); h < 23 && n != 2 {
			t.Fatalf("%d posts left after %d hours", n, h+1)
		} else if n == 0 && gone < 0 {
			gone = h
		}
		e.start(false)
		e.client.Caches.RemoveChannel(general) // the caches fill bit by bit
		e.after(0)
		e.hideFromBot(true)
		e.after(sweepEvery)
	}
	if gone != 24 {
		t.Errorf("gone in hour %d, want 24", gone)
	}
}

// TestOpenedWhileAway: after a wait of any length, a channel that is open when the bot is back keeps its posts, and
// one closed again later waits from the start.
func TestOpenedWhileAway(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.up(general, nil)
	e.after(sweepEvery)
	e.hideFromBot(true)
	e.after(sweepEvery)
	since := func() time.Time {
		t.Helper()
		list, err := e.m.db.listed(t.Context())
		if err != nil || len(list) != 1 || list[0].message != m.ID {
			t.Fatalf("%+v %v", list, err)
		}
		return list[0].closed
	}
	if since().IsZero() {
		t.Fatal("not stored")
	}
	e.clk.Advance(3 * hiddenFor)
	e.start(false)
	e.hideFromBot(false)
	for range 30 {
		e.after(sweepEvery)
	}
	if len(e.posts()) != 1 || !since().IsZero() {
		t.Fatalf("%d posts, closed since %s", len(e.posts()), since())
	}
	e.hideFromBot(true)
	e.after(sweepEvery)
	e.start(false)
	for range 60 {
		e.after(sweepEvery)
	}
	if len(e.posts()) != 1 {
		t.Error("the old wait went on")
	}
}

// TestClosedWhileAway: a wait that ended while the bot was away takes nothing off at once: the first check and one
// 10 minutes later must both find the channel closed.
func TestClosedWhileAway(t *testing.T) {
	t.Parallel()
	for _, opens := range []bool{true, false} {
		e := newEnv(t)
		e.up(general, nil)
		e.after(sweepEvery)
		e.hideFromBot(true)
		e.after(sweepEvery)
		e.clk.Advance(3 * hiddenFor)
		e.start(false)
		e.after(0)
		if got := e.problems(); !slices.Equal(got, []string{fmt.Sprintf("%d: Channel hidden from the bot: 1 post goes in 10m", general)}) {
			t.Errorf("problems %q", got)
		}
		for range 9 {
			e.after(sweepEvery)
		}
		if len(e.posts()) != 1 {
			t.Fatal("gone too soon")
		}
		if opens {
			e.hideFromBot(false)
		}
		for range 3 {
			e.after(sweepEvery)
		}
		if n := len(e.posts()); (n == 1) != opens {
			t.Errorf("opens %v: %d posts", opens, n)
		}
	}
}

// TestClosedNotStored: what the database didn't take is stored later, the last of it.
func TestClosedNotStored(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.up(general, nil)
	e.after(sweepEvery)
	e.hideFromBot(true)
	failed, cancel := context.WithCancel(t.Context())
	cancel()
	e.m.compareChannels(failed, e.clk.Now())
	if len(e.m.job.unsaved) != 1 {
		t.Fatal("forgotten")
	}
	e.hideFromBot(false)
	e.m.compareChannels(failed, e.clk.Now())
	e.hideFromBot(true)
	at := e.clk.Now().Add(sweepEvery)
	e.after(sweepEvery)
	if list, err := e.m.db.listed(t.Context()); err != nil || len(e.m.job.unsaved) != 0 || !list[0].closed.Equal(at) {
		t.Errorf("%+v %v, %d unsaved, want since %s", list, err, len(e.m.job.unsaved), at)
	}
}
