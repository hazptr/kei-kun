package sticky

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

func restErr(status int, code rest.JSONErrorCode, msg string) *rest.Error {
	return &rest.Error{
		Response: &http.Response{StatusCode: status, Status: http.StatusText(status)}, Code: code, Message: msg,
	}
}

var (
	errForbidden = restErr(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction, "Missing Permissions")
	errServer    = restErr(http.StatusBadGateway, 0, "")
	errForm      = restErr(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody, "Invalid Form Body")
)

// TestRepost: the sticky is posted at once, again once the channel is quiet and after every
// messages, the new copy before the old one's delete, and stays put otherwise.
func TestRepost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	if got := e.calls(e.tick); !slices.Equal(got, []string{discordtest.MethodCreateMessage}) {
		t.Fatalf("first post: %q", got)
	}
	first := e.wantOne("created", chanA, "Rules")
	if got := e.calls(func() { e.after(time.Hour) }); len(got) != 0 {
		t.Fatalf("nothing said: %q", got)
	}
	e.say(chanA, memberID, true)
	e.after(29 * time.Second)
	if e.wantOne("within the quiet time", chanA, "Rules") != first {
		t.Fatal("moved within the quiet time")
	}
	want := []string{discordtest.MethodCreateMessage, discordtest.MethodDeleteMessage}
	if got := e.calls(func() { e.after(time.Second) }); !slices.Equal(got, want) {
		t.Fatalf("quiet: %q, want the post, then the delete", got)
	}
	second := e.wantOne("quiet", chanA, "Rules")
	if second == first {
		t.Fatal("not moved")
	}
	for range 30 { // a raid
		e.say(chanA, memberID, true)
	}
	e.after(9 * time.Second)
	if e.wantOne("within the least interval", chanA, "Rules") != second {
		t.Fatal("moved within the least interval")
	}
	e.after(time.Second)
	if e.wantOne("every messages", chanA, "Rules") == second {
		t.Fatal("not moved after every messages")
	}
	if h := e.m.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("health %+v", h)
	}
}

// TestTwoStickyBots: another sticky bot in the channel, which answers every post of this one with
// one of its own, starts no loop; both move for a member's message.
func TestTwoStickyBots(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	for range 20 {
		e.say(chanA, otherBot, true)
		if got := e.calls(func() { e.after(time.Minute) }); len(got) != 0 {
			t.Fatalf("a bot's message moved it: %q", got)
		}
	}
	e.say(chanA, memberID, true)
	e.after(30 * time.Second)
	e.wantOne("a member's message", chanA, "Rules")
}

// TestOwnMessages: in an announcement channel the bot's own messages move the sticky, silent ones
// (stickies) aside; elsewhere they don't, nor another bot's anywhere. Heard or read after a start,
// the same ones count.
func TestOwnMessages(t *testing.T) {
	t.Parallel()
	const silent = discord.MessageFlagSuppressNotifications
	for _, tt := range []struct {
		name       string
		ch, author snowflake.ID
		flags      discord.MessageFlags
		moves      bool
	}{
		{"own, announcement", chanB, discordtest.SelfID, 0, true},
		{"own and published, announcement", chanB, discordtest.SelfID, discord.MessageFlagCrossposted, true},
		{"own and silent, announcement", chanB, discordtest.SelfID, silent, false},
		{"own, text", chanA, discordtest.SelfID, 0, false},
		{"another bot's, announcement", chanB, otherBot, 0, false},
		{"another bot's, text", chanA, otherBot, 0, false},
		{"a member's silent one, text", chanA, memberID, silent, true},
	} {
		for how, heard := range map[string]bool{"heard": true, "read after a start": false} {
			t.Run(tt.name+", "+how, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				e.add(tt.ch, embedInput("Rules"))
				e.tick()
				first := e.row(tt.ch).posted.message
				e.advance(time.Minute)
				e.sayFlagged(tt.ch, tt.author, tt.flags, heard)
				if !heard {
					e.start(false)
				}
				e.after(29 * time.Second)
				if e.row(tt.ch).posted.message != first {
					t.Fatal("moved within the quiet time")
				}
				e.after(time.Second)
				if moved := e.row(tt.ch).posted.message != first; moved != tt.moves {
					t.Fatalf("moved %v, want %v", moved, tt.moves)
				}
				for range 3 {
					if got := e.calls(func() { e.after(time.Hour) }); len(got) != 0 {
						t.Fatalf("goes on: %q", got)
					}
				}
			})
		}
	}
}

// TestOwnCopies: in an announcement channel the sticky's own copies, heard before their ID is known
// and read again at each start, never move it.
func TestOwnCopies(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.onPost = func(id snowflake.ID) {
		m, ok := e.rest.Message(id)
		if !ok {
			t.Errorf("no message %d", id)
			return
		}
		if err := e.m.onMessage(t.Context(), discordtest.GuildMessage(e.client, m)); err != nil {
			t.Error(err)
		}
	}
	e.add(chanB, embedInput("News"))
	e.tick()
	for range 2 {
		before := e.wantOne("before", chanB, "News")
		e.say(chanB, memberID, true)
		e.rest.loseNext = true // the copy is up, its ID unknown until it is found
		e.after(30 * time.Second)
		e.start(false)
		e.after(retryFirst)
		after := e.wantOne("found after a start", chanB, "News")
		if after == before {
			t.Fatal("not moved for a member's message")
		}
		e.start(false)
		if got := e.calls(func() { e.after(time.Hour) }); !slices.Equal(got, []string{discordtest.MethodGetMessages}) {
			t.Fatalf("restarted: %q, want one read", got)
		}
		if got := e.calls(func() { e.after(time.Hour) }); len(got) != 0 {
			t.Fatalf("its own copy moved it: %q", got)
		}
	}
}

// TestLostAnswer: a post whose answer is lost is found and kept, not posted again.
func TestLostAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	e.say(chanA, memberID, true)
	e.rest.loseNext = true
	e.after(30 * time.Second)
	if n := len(e.copies(chanA)); n != 2 {
		t.Fatalf("%d copies after a lost answer, want the old and the new one", n)
	}
	if p := e.row(chanA).posted; p.after == 0 {
		t.Fatalf("no open post in the row: %+v", p)
	}
	got := e.calls(func() { e.after(retryFirst) })
	if slices.Contains(got, discordtest.MethodCreateMessage) {
		t.Fatalf("posted again: %q", got)
	}
	e.wantOne("found", chanA, "Rules")
}

// TestLostAnswerLookalikes: messages of the bot's with the sticky's text that follow a post whose
// answer is lost, another feature's and even a silent one, aren't taken for it.
func TestLostAnswerLookalikes(t *testing.T) {
	t.Parallel()
	for name, flags := range map[string]discord.MessageFlags{
		"another feature's": 0, "silent": discord.MessageFlagSuppressNotifications,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			var landed snowflake.ID
			e.rest.onPost = func(id snowflake.ID) { landed = id }
			e.rest.loseNext = true
			e.add(chanA, textInput("Rules"))
			e.tick()
			e.advance(time.Second)
			other := discord.Message{
				ID: e.nextID(), ChannelID: chanA, Content: "Rules", Flags: flags, Author: discord.User{ID: discordtest.SelfID, Bot: true},
			}
			e.rest.SetMessage(other)
			e.after(retryFirst)
			if p := e.row(chanA).posted; p.message != landed || p.after != 0 {
				t.Fatalf("row %+v, want the landed %d, not %d", p, landed, other.ID)
			}
		})
	}
}

// TestCrash: the bot dies after its post and before anything was written down; the next start
// finds the post and removes the old copy.
func TestCrash(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		set  func(e *env, p *posted, landed snowflake.ID)
	}{
		{"before the post was recorded", func(*env, *posted, snowflake.ID) {}},
		{"before the old copy's delete", func(_ *env, p *posted, landed snowflake.ID) {
			p.old, p.message, p.after, p.match = p.message, landed, 0, ""
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.add(chanA, embedInput("Rules"))
			e.tick()
			s := e.row(chanA)
			e.advance(time.Hour)
			p := s.posted
			p.after, p.match = snowflake.New(e.clk.Now()), s.body.match()
			landed := discord.Message{
				ID: e.nextID(), ChannelID: chanA, Author: discord.User{ID: discordtest.SelfID, Bot: true}, Embeds: s.body.embeds(),
				Flags: discord.MessageFlagSuppressNotifications,
			}
			e.rest.SetMessage(landed)
			tt.set(e, &p, landed.ID)
			if ok, err := savePosted(t.Context(), e.pool, discordtest.GuildID, chanA, &p); err != nil || !ok {
				t.Fatal(ok, err)
			}
			e.start(false)
			if got := e.calls(e.tick); slices.Contains(got, discordtest.MethodCreateMessage) {
				t.Errorf("posted again: %q", got)
			}
			if got := e.wantOne("restarted", chanA, "Rules"); got != landed.ID {
				t.Errorf("copy %d, want the landed %d", got, landed.ID)
			}
		})
	}
	t.Run("before the post was sent", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.add(chanA, embedInput("Rules"))
		e.tick()
		e.say(chanA, memberID, false)
		s := e.row(chanA)
		s.posted.after, s.posted.match = snowflake.New(e.clk.Now()), s.body.match()
		if ok, err := savePosted(t.Context(), e.pool, discordtest.GuildID, chanA, &s.posted); err != nil || !ok {
			t.Fatal(ok, err)
		}
		e.start(false)
		e.after(time.Minute)
		if e.wantOne("restarted", chanA, "Rules") == s.posted.message {
			t.Error("the channel was quiet long enough: not posted again")
		}
	})
}

// TestFailures: a failed call leaves one copy or, for a moment, two, never none, and is tried
// again; a refusal names itself in health and on the dashboard.
func TestFailures(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, method string
		err          error
		copies       int // after the failure
		retry        time.Duration
		detail       string // health's; "" for not Degraded by the channel
	}{
		{"post, server error", discordtest.MethodCreateMessage, errServer, 1, retryFirst, ""},
		{"post, refused", discordtest.MethodCreateMessage, errForm, 1, retryMax, "channel 1215000000000000050: Discord: Invalid Form Body"},
		{"delete, server error", discordtest.MethodDeleteMessage, errServer, 2, retryFirst, ""},
		{"delete, refused", discordtest.MethodDeleteMessage, errForbidden, 2, retryMax, "channel 1215000000000000050: Discord: Missing Permissions"},
		{"delete, gone", discordtest.MethodDeleteMessage, discordtest.ErrUnknownMessage, 2, 0, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.add(chanA, embedInput("Rules"))
			e.tick()
			e.say(chanA, memberID, true)
			e.rest.failNext(tt.method, tt.err)
			e.after(30 * time.Second)
			if n := len(e.copies(chanA)); n != tt.copies {
				t.Fatalf("%d copies, want %d", n, tt.copies)
			}
			if tt.retry == 0 {
				return // the fake still holds it; the module doesn't
			}
			h := e.m.Health(t.Context())
			if d := healthtest.Problems(&h); d != tt.detail {
				t.Errorf("health %q, want %q", d, tt.detail)
			}
			if got := e.calls(func() { e.after(tt.retry - time.Second) }); len(got) != 0 {
				t.Errorf("tried again early: %q", got)
			}
			e.after(time.Second)
			e.wantOne("tried again", chanA, "Rules")
			if h := e.m.Health(t.Context()); h.Worst() != core.StateOK {
				t.Errorf("health after: %+v", h)
			}
		})
	}
}

// TestEdit: a changed sticky is edited in place while it is the last message, and posted again
// when anything followed it; switched to a text it loses its embed.
func TestEdit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	first := e.wantOne("created", chanA, "Rules")
	e.edit(chanA, embedInput("New rules"))
	if got := e.calls(e.tick); !slices.Equal(got, []string{discordtest.MethodUpdateMessage}) {
		t.Fatalf("still last: %q", got)
	}
	if e.wantOne("edited", chanA, "New rules") != first {
		t.Fatal("posted again")
	}
	e.say(chanA, otherBot, true)
	e.edit(chanA, embedInput("Newer rules"))
	e.after(minInterval)
	if e.wantOne("buried", chanA, "Newer rules") == first {
		t.Fatal("edited out of sight")
	}
	e.edit(chanA, textInput("plain"))
	e.tick()
	if c := e.copies(chanA); len(c) != 1 || c[0].Content != "plain" || len(c[0].Embeds) != 0 {
		t.Fatalf("switched to a text: %+v", c)
	}
	in := textInput("plain") // the same body: nothing to do
	in.Every = 7
	e.edit(chanA, in)
	if got := e.calls(e.tick); len(got) != 0 {
		t.Fatalf("no new body: %q", got)
	}
	e.rest.RemoveMessage(e.copies(chanA)[0].ID) // unheard: the edit finds out
	e.edit(chanA, embedInput("Rules"))
	e.tick()
	e.after(30 * time.Second)
	e.wantOne("edit of a deleted copy", chanA, "Rules")
}

// TestEditDuringFailure: a sticky changed while an item for it fails is tried at once, not after
// that item's wait.
func TestEditDuringFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	old := e.row(chanA).updatedAt
	e.edit(chanA, embedInput("New rules"))
	e.m.finish(t.Context(), chanA, old, &problem{err: errForm, definite: true, msg: msgProblemUnreachable()})
	e.tick()
	e.wantOne("edited", chanA, "New rules")
}

// TestSwitchAndDelete: switching off and deleting remove the copy, the row staying or going; a
// sticky made meanwhile in the same channel takes the copy over.
func TestSwitchAndDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	in := embedInput("Rules")
	in.Enabled = false
	e.edit(chanA, in)
	e.tick()
	if c := e.copies(chanA); len(c) != 0 || !func() bool { p := e.row(chanA).posted; return p.none() }() {
		t.Fatalf("switched off: %+v", c)
	}
	in.Enabled = true
	e.edit(chanA, in)
	e.after(minInterval)
	id := e.wantOne("switched on", chanA, "Rules")

	e.del(chanA)
	e.add(chanA, embedInput("Other"))
	e.tick()
	if e.wantOne("taken over", chanA, "Other") != id {
		t.Error("posted instead of taking the copy over")
	}

	e.del(chanA)
	e.rest.failNext(discordtest.MethodDeleteMessage, errServer)
	e.tick()
	if len(e.rows()) != 1 || len(e.copies(chanA)) != 1 {
		t.Fatal("the row went before the copy")
	}
	e.start(false) // a restart in between
	e.tick()
	if len(e.rows()) != 0 || len(e.copies(chanA)) != 0 {
		t.Fatalf("deleted: rows %+v, copies %+v", e.rows(), e.copies(chanA))
	}
}

// TestRowGone: a sticky whose row is gone leaves memory at its next item instead of being due every
// second, and one made again meanwhile stays.
func TestRowGone(t *testing.T) {
	t.Parallel()
	drop := func(e *env) {
		if _, err := e.pool.Exec(e.t.Context(), `DELETE FROM stickies`); err != nil {
			e.t.Fatal(err)
		}
	}
	held := func(e *env) bool { return e.m.with(chanA, func(*entry) {}) }
	for name, set := range map[string]func(e *env){
		// What a DELETE leaves whose answer was lost.
		"deleted": func(e *env) {
			e.tick()
			e.del(chanA)
			e.rest.RemoveMessage(e.copies(chanA)[0].ID)
			e.m.with(chanA, func(s *entry) { s.posted = posted{} })
		},
		"to save": func(e *env) {
			e.tick()
			e.remove(chanA, e.copies(chanA)[0].ID, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.add(chanA, embedInput("Rules"))
			set(e)
			drop(e)
			e.tick()
			if held(e) {
				t.Error("still in memory")
			}
		})
	}
	t.Run("made again", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.add(chanA, embedInput("Rules"))
		if err := (&item{m: e.m, channel: chanA}).forget(t.Context()); !errors.Is(err, errDone) {
			t.Fatal(err)
		}
		if !held(e) {
			t.Fatal("a sticky with a row was dropped")
		}
		e.tick()
		e.wantOne("made again", chanA, "Rules")
	})
}

// TestModeratorDelete: a copy someone deletes comes back after the quiet time.
func TestModeratorDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	e.remove(chanA, e.wantOne("created", chanA, "Rules"), true)
	e.after(29 * time.Second)
	if n := len(e.copies(chanA)); n != 0 {
		t.Fatal("back within the quiet time")
	}
	e.after(time.Second)
	id := e.wantOne("back", chanA, "Rules")
	if err := e.m.onBulkDelete(t.Context(), discordtest.BulkDelete(e.client, discordtest.GuildID, chanA, 1, id)); err != nil {
		t.Fatal(err)
	}
	e.rest.RemoveMessage(id)
	e.after(59 * time.Second)
	if n := len(e.copies(chanA)); n != 0 {
		t.Fatal("back within twice the quiet time")
	}
	e.after(time.Second)
	e.wantOne("back again", chanA, "Rules")
}

// TestDeletedWhilePosting: a delete that comes before the post's answer counts.
func TestDeletedWhilePosting(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var once sync.Once
	e.rest.onPost = func(id snowflake.ID) { once.Do(func() { e.remove(chanA, id, true) }) }
	e.add(chanA, embedInput("Rules"))
	e.tick()
	if p := e.row(chanA).posted; p.message != 0 {
		t.Fatalf("row keeps the deleted copy: %+v", p)
	}
	e.after(30 * time.Second)
	e.wantOne("back", chanA, "Rules")
}

// TestOffline: after a restart, a new session or a dropped delete one read of each channel tells
// what was missed.
func TestOffline(t *testing.T) {
	t.Parallel()
	for name, back := range map[string]func(e *env){
		"restart": func(e *env) { e.start(false) },
		"new session": func(e *env) {
			if err := e.m.onReady(e.t.Context(), discordtest.GuildReady(e.client, discordtest.GuildID)); err != nil {
				e.t.Fatal(err)
			}
		},
		"dropped": func(e *env) {
			e.m.EventsDropped(e.t.Context(), core.EventDrops{Events: map[string]int64{"GuildMessageDelete": 1}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.add(chanA, embedInput("Rules"))
			e.add(chanB, embedInput("News"))
			e.tick()
			a, b := e.wantOne("created", chanA, "Rules"), e.wantOne("created", chanB, "News")

			back(e)
			if got := e.calls(func() { e.after(time.Minute) }); !slices.Equal(got, []string{"GetMessages", "GetMessages"}) {
				t.Fatalf("nothing missed: %q, want one read each", got)
			}
			e.say(chanA, memberID, false)
			e.say(chanB, otherBot, false)
			e.advance(time.Minute)
			back(e)
			e.tick()
			if e.wantOne("a member wrote", chanA, "Rules") == a {
				t.Error("not moved for a missed message")
			}
			if e.wantOne("a bot wrote", chanB, "News") != b {
				t.Error("moved for a bot's missed message")
			}
			e.remove(chanB, b, false)
			back(e)
			e.after(time.Second)
			e.after(30 * time.Second)
			e.wantOne("deleted meanwhile", chanB, "News")
		})
	}
}

// TestPermissions: a channel where the bot lacks a permission gets no call, is named with it, and
// is posted to soon after the permission is given.
func TestPermissions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(forbidden, embedInput("Rules"))
	if got := e.calls(e.tick); len(got) != 0 {
		t.Fatalf("calls without permission: %q", got)
	}
	h := e.m.Health(t.Context())
	if h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "channel 1215000000000000054: Missing: Send Messages." {
		t.Fatalf("health %+v", h)
	}
	addChannel[discord.GuildTextChannel](t, e.client, forbidden, discord.ChannelTypeGuildText, `"position":4`)
	e.after(retryMissing)
	e.wantOne("allowed", forbidden, "Rules")
}

// TestChannelDeleted: a sticky of a deleted channel makes no call, is named, keeps its text, and
// can be deleted.
func TestChannelDeleted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	e.client.Caches.RemoveChannel(chanA)
	e.say(chanA, memberID, true)
	if got := e.calls(func() { e.after(time.Hour) }); len(got) != 0 {
		t.Fatalf("calls: %q", got)
	}
	if h := e.m.Health(t.Context()); h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "channel "+chanA.String()+": Channel deleted. Delete the sticky" {
		t.Errorf("health %+v", h)
	}
	e.rest.failNext(discordtest.MethodDeleteMessage, discordtest.ErrUnknownChannel)
	e.del(chanA)
	e.tick()
	if len(e.rows()) != 0 {
		t.Errorf("rows %+v", e.rows())
	}
}

// TestManyDue: every sticky due at once is posted, each once.
func TestManyDue(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for i := range MaxStickies {
		ch := chanA + 1000 + snowflake.ID(i)
		addChannel[discord.GuildTextChannel](t, e.client, ch, discord.ChannelTypeGuildText, `"position":9`)
		e.add(ch, embedInput("Rules"))
	}
	if got := e.calls(e.tick); len(got) != MaxStickies {
		t.Fatalf("%d posts, want %d", len(got), MaxStickies)
	}
	if got := e.calls(func() { e.after(time.Minute) }); len(got) != 0 {
		t.Errorf("again: %q", got)
	}
}

// TestShadow: Shadow logs what it would post, calls Discord for nothing and writes nothing of
// what is posted; the copy an earlier run posted stays and the next run On takes it over.
func TestShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	id := e.wantOne("on", chanA, "Rules")
	before := e.row(chanA).posted
	e.advance(time.Hour)
	e.start(true)
	got := e.calls(func() {
		e.tick()
		e.say(chanA, memberID, true)
		e.after(30 * time.Second)
		e.edit(chanA, embedInput("New rules"))
		e.after(minInterval)
		e.m.recheck()
		e.after(time.Hour)
		e.add(chanB, embedInput("News"))
		e.tick()
		e.del(chanB)
		e.tick()
	})
	if len(got) != 0 {
		t.Errorf("Discord calls in Shadow: %q", got)
	}
	if n := strings.Count(e.logs.String(), "would post sticky"); n != 4 {
		t.Errorf("%d would post lines, want 4", n)
	}
	would := func(ch snowflake.ID, text string) shadowlog.Entry {
		return shadowlog.Entry{Kind: shadowlog.KindSticky, Channel: ch, Detail: shadowlog.Detail{Text: text}}
	}
	e.would.Want(t, would(chanA, "Rules"), would(chanA, "Rules"), would(chanA, "New rules"), would(chanB, "News"))
	if after := e.row(chanA).posted; after != before {
		t.Errorf("row %+v, want %+v", after, before)
	}
	e.start(false)
	e.tick()
	e.tick()
	if e.wantOne("on again", chanA, "New rules") == id {
		t.Error("edited out of sight")
	}
	if n := len(e.rows()); n != 1 {
		t.Errorf("%d rows, want the deleted sticky's gone", n)
	}
}

// TestSeam: no event handler and no dashboard change calls Discord itself (ADR 0014): it all
// waits for the job.
func TestSeam(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	done := e.rest.Forbid(t)
	e.add(chanA, embedInput("Rules"))
	for range 5 {
		e.remove(chanA, e.say(chanA, memberID, true), true)
	}
	e.edit(chanA, textInput("x"))
	e.m.recheck()
	e.del(chanA)
	done()
}

// TestOutage: nothing is due while the server isn't cached.
func TestOutage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.client.Caches.RemoveGuild(discordtest.GuildID)
	if got := e.calls(e.tick); len(got) != 0 {
		t.Errorf("calls %q", got)
	}
}

// TestStickyConcurrent: messages, deletes, edits and items at once leave one copy. Run it with
// -race -count.
func TestStickyConcurrent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.add(chanA, embedInput("Rules"))
	e.tick()
	msg := func(id snowflake.ID) discord.Message {
		return discord.Message{ID: id, ChannelID: chanA, Author: discord.User{ID: memberID}}
	}
	base := snowflake.New(e.clk.Now().Add(time.Second))
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			for i := range 50 {
				_ = e.m.onMessage(t.Context(), discordtest.GuildMessage(e.client, msg(base+snowflake.ID(w*100+i))))
				_ = e.m.onDelete(t.Context(), discordtest.GuildMessageDelete(e.client, discordtest.GuildID, chanA, base+snowflake.ID(i)))
				_ = e.m.Health(t.Context())
			}
		})
	}
	wg.Go(func() {
		for range 5 {
			e.m.recheck()
			e.edit(chanA, embedInput("New"))
			e.edit(chanA, embedInput("Rules"))
		}
	})
	for range 20 {
		e.after(3 * time.Second)
	}
	wg.Wait()
	e.after(time.Hour)
	e.after(time.Hour)
	e.wantOne("settled", chanA, "Rules")
}
