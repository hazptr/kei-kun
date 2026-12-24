package sticky

import (
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// start is when the pure tests' sticky was posted.
func start() time.Time { return time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC) }

// placed is a sticky (30 s quiet, 3 messages) whose copy 100 was posted at start.
func placed() *entry {
	e := &entry{definition: definition{fields: fields{quiet: 30 * time.Second, every: 3, enabled: true}, sum: "a"}}
	e.place(100, "a", start(), start())
	e.unsynced = false
	return e
}

func at(s int) time.Time { return start().Add(time.Duration(s) * time.Second) }

// TestDue: when a sticky needs work, second by second.
func TestDue(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		set  func(e *entry)
		want int // the first second it is due at; -1 never within ten minutes
	}{
		{"nothing said", func(*entry) {}, -1},
		{"quiet after one message", func(e *entry) { e.onMessage(101, true, at(5)) }, 35},
		{"quiet counts from the last message", func(e *entry) {
			e.onMessage(101, true, at(5))
			e.onMessage(102, true, at(20))
		}, 50},
		{"message count within the least interval", func(e *entry) {
			for i := range 30 {
				e.onMessage(snowflake.ID(101+i), true, at(1))
			}
		}, 10},
		{"bots alone", func(e *entry) {
			for i := range 30 {
				e.onMessage(snowflake.ID(101+i), false, at(1))
			}
		}, -1},
		{"a message older than the copy", func(e *entry) { e.onMessage(99, true, at(1)) }, -1},
		{"new body, still last", func(e *entry) { e.sum = "b" }, 0},
		{"new body, buried by a bot", func(e *entry) {
			e.sum = "b"
			e.onMessage(101, false, at(0))
		}, 10},
		{"copy deleted", func(e *entry) { e.onDelete([]snowflake.ID{100}, at(1)) }, 0}, // to write it down
		{"another message deleted", func(e *entry) { e.onDelete([]snowflake.ID{101}, at(1)) }, -1},
		{"switched off", func(e *entry) { e.enabled = false }, 0},
		{"switched off, nothing posted", func(e *entry) { e.enabled, e.posted.message = false, 0 }, -1},
		{"deleted, nothing posted", func(e *entry) { e.deleted, e.posted.message = true, 0 }, 0},
		{"old copy left", func(e *entry) { e.posted.old = 90 }, 0},
		{"open post", func(e *entry) { e.posted.after = 90 }, 0},
		{"to check", func(e *entry) { e.check = true }, 0},
		{"to check, nothing posted", func(e *entry) { e.check, e.posted.message, e.hold = true, 0, at(20) }, 20},
		{"queued", func(e *entry) { e.queued, e.enabled = true, false }, -1},
		{"failed", func(e *entry) { e.enabled, e.retryAt = false, at(60) }, 60},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := placed()
			tt.set(e)
			got := -1
			for s := range 600 {
				if e.due(at(s), true) {
					got = s
					break
				}
			}
			if got != tt.want {
				t.Errorf("due at second %d, want %d", got, tt.want)
			}
		})
	}
	e := placed()
	e.sum = "b"
	if e.due(at(1), false) {
		t.Error("due in a channel that is gone")
	}
	if e.enabled = false; !e.due(at(1), false) {
		t.Error("a copy in a channel that is gone is never cleared")
	}
}

// TestNeverQuiet: in a channel where a member writes just before the quiet time ends, the copy
// moves after every messages: the wait is at most quiet times every.
func TestNeverQuiet(t *testing.T) {
	t.Parallel()
	e := placed()
	id := snowflake.ID(101)
	for s := 29; ; s += 29 {
		e.onMessage(id, true, at(s))
		id++
		if e.due(at(s), true) {
			if s != 3*29 {
				t.Errorf("due after %d s, want %d", s, 3*29)
			}
			return
		}
		if s > 90 {
			t.Fatal("not due within quiet times every")
		}
	}
}

// TestLost: each copy deleted soon after its post doubles the wait for the next, up to an hour;
// one that stood a while starts over.
func TestLost(t *testing.T) {
	t.Parallel()
	e := placed()
	now := start()
	for i, want := range []time.Duration{30, 60, 120, 240, 480, 960, 1920, 3600, 3600} {
		e.lost(now)
		if got := e.hold.Sub(now); got != want*time.Second {
			t.Errorf("delete %d: wait %s, want %s", i+1, got, want*time.Second)
		}
		now = e.hold
		if post, ok := e.postAt(); !ok || !post.Equal(now) {
			t.Fatalf("post at %v %v, want %v", post, ok, now)
		}
		e.place(snowflake.ID(200+i), "a", now, now)
	}
	now = now.Add(shortLived)
	e.lost(now)
	if e.hold.Sub(now) != 30*time.Second {
		t.Errorf("after a copy that stood: wait %s, want the quiet time", e.hold.Sub(now))
	}
}

// TestLostBetweenReposts: in an active channel, where no copy ever gets old, deletes with a copy
// that stood until its repost between them don't add up.
func TestLostBetweenReposts(t *testing.T) {
	t.Parallel()
	e := placed()
	now, id := start(), snowflake.ID(200)
	for day := range 8 {
		for range 3 {
			now = now.Add(time.Minute)
			id++
			e.place(id, "a", now, now)
		}
		now = now.Add(time.Second)
		e.onDelete([]snowflake.ID{id}, now)
		if got := e.hold.Sub(now); got != e.quiet {
			t.Fatalf("delete %d: wait %s, want the quiet time", day+1, got)
		}
		now = e.hold
		id++
		e.place(id, "a", now, now)
	}
}

// TestIsMember: a member's messages and Discord's notices of them count, no bot's or webhook's.
func TestIsMember(t *testing.T) {
	t.Parallel()
	hook := snowflake.ID(1)
	for _, tt := range []struct {
		name string
		m    discord.Message
		want bool
	}{
		{"member", discord.Message{}, true},
		{"join", discord.Message{Type: discord.MessageTypeUserJoin}, true},
		{"boost", discord.Message{Type: discord.MessageTypeGuildBoost}, true},
		{"pin", discord.Message{Type: discord.MessageTypeChannelPinnedMessage}, true},
		{"a bot's pin", discord.Message{Type: discord.MessageTypeChannelPinnedMessage, Author: discord.User{Bot: true}}, false},
		{"bot", discord.Message{Author: discord.User{Bot: true}}, false},
		{"Discord's account", discord.Message{Author: discord.User{System: true}}, false},
		{"webhook", discord.Message{WebhookID: &hook}, false},
	} {
		if got := isMember(&tt.m); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestPlace: what the messages and deletes that came while the bot posted leave behind.
func TestPlace(t *testing.T) {
	t.Parallel()
	e := placed()
	e.queued = true
	e.onMessage(101, true, at(20))
	e.onMessage(105, true, at(21))
	e.place(103, "a", at(21), at(21))
	if e.members != 1 || e.posted.old != 100 || !e.buried() {
		t.Errorf("a message during the post: %d members, old %d, buried %v", e.members, e.posted.old, e.buried())
	}
	e.posted.old = 0
	e.onDelete([]snowflake.ID{110}, at(40))
	e.place(110, "a", at(40), at(40))
	if e.posted.message != 0 || e.posted.old != 103 || !e.hold.Equal(at(70)) {
		t.Errorf("a copy deleted before its answer: %+v, hold %v", e.posted, e.hold)
	}
	for i := range 3 * maxGone {
		e.onDelete([]snowflake.ID{snowflake.ID(1000 + i)}, at(41))
	}
	if len(e.gone) != maxGone || e.gone[maxGone-1] != 1000+3*maxGone-1 {
		t.Errorf("%d deletes kept", len(e.gone))
	}
}

func TestState(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		set    func(e *entry)
		cached bool
		mode   core.Mode
		want   State
	}{
		{"posted", func(*entry) {}, true, core.ModeOn, StatePosted},
		{"changed", func(e *entry) { e.sum = "b" }, true, core.ModeOn, StatePending},
		{"not yet", func(e *entry) { e.posted = posted{} }, true, core.ModeOn, StatePending},
		{"off", func(e *entry) { e.enabled, e.posted = false, posted{} }, true, core.ModeOn, StateOff},
		{"off, copy left", func(e *entry) { e.enabled = false }, true, core.ModeOn, StateRemoving},
		{"channel gone", func(e *entry) { e.problem = &problem{} }, false, core.ModeOn, StateNoChannel},
		{"refused", func(e *entry) { e.problem = &problem{definite: true} }, true, core.ModeOn, StateFailed},
		{"trying again", func(e *entry) { e.problem = &problem{} }, true, core.ModeOn, StateRetrying},
		{"shadow", func(*entry) {}, true, core.ModeShadow, StateShadow},
		{"shadow, off", func(e *entry) { e.enabled = false }, true, core.ModeShadow, StateOff},
		{"feature off, copy left", func(*entry) {}, true, core.ModeOff, StateFeatureOff},
		{"feature off, channel gone", func(*entry) {}, false, core.ModeOff, StateFeatureOff},
		{"feature off, off with a copy left", func(e *entry) { e.enabled = false }, true, core.ModeOff, StateFeatureOff},
		{"feature off, off", func(e *entry) { e.enabled, e.posted = false, posted{} }, true, core.ModeOff, StateOff},
	} {
		e := placed()
		tt.set(e)
		if got := e.state(tt.cached, tt.mode == core.ModeShadow, tt.mode == core.ModeOff); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}
