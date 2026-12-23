package reply_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/reply"
)

func TestMemberText(t *testing.T) {
	t.Parallel()
	hook := snowflake.ID(7)
	for _, c := range []struct {
		name string
		msg  discord.Message
		want bool
	}{
		{"default", discord.Message{Type: discord.MessageTypeDefault}, true},
		{"reply", discord.Message{Type: discord.MessageTypeReply}, true},
		{"join", discord.Message{Type: discord.MessageTypeUserJoin}, false},
		{"thread starter", discord.Message{Type: discord.MessageTypeThreadStarterMessage}, false},
		{"bot", discord.Message{Author: discord.User{Bot: true}}, false},
		{"system", discord.Message{Author: discord.User{System: true}}, false},
		{"webhook", discord.Message{WebhookID: &hook}, false},
	} {
		if got := reply.MemberText(&c.msg); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestShownName(t *testing.T) {
	t.Parallel()
	nick, global, empty := "nick", "global", ""
	u := discord.User{Username: "user", GlobalName: &global}
	for _, c := range []struct {
		u    discord.User
		m    *discord.Member
		want string
	}{
		{u, &discord.Member{Nick: &nick}, "nick"},
		{u, &discord.Member{Nick: &empty}, "global"},
		{u, nil, "global"},
		{discord.User{Username: "user", GlobalName: &empty}, nil, "user"},
		{discord.User{Username: "user"}, &discord.Member{}, "user"},
	} {
		if got := reply.ShownName(c.u, c.m); got != c.want {
			t.Errorf("ShownName = %q, want %q", got, c.want)
		}
	}
}

func TestHasLink(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{
		"https://example.com": true, "see HTTP://example.com": true, "example.com": false, "": false, "http:/x": false,
	} {
		if got := reply.HasLink(in); got != want {
			t.Errorf("HasLink(%q) = %v", in, got)
		}
	}
}

func TestCooldowns(t *testing.T) {
	t.Parallel()
	const limit = 100
	c := reply.NewCooldowns[snowflake.ID](limit)
	now := time.Unix(1000, 0)
	allow := func(k snowflake.ID, at time.Time, d time.Duration) bool { return c.Allow(k, k, at, d) }
	if !allow(1, now, time.Second) || allow(1, now, time.Second) {
		t.Fatal("cooldown not started")
	}
	// Release gives back only the cooldown it started.
	c.Release(1, now.Add(-time.Second), time.Second)
	if allow(1, now, time.Second) {
		t.Error("released another start's cooldown")
	}
	c.Release(1, now, time.Second)
	if !allow(1, now, time.Second) {
		t.Error("Release kept the cooldown")
	}
	for range 2 {
		if !allow(2, now, 0) {
			t.Error("no cooldown refused")
		}
	}
	// Bounded: full of live entries, a new key gets nothing; ended ones are pruned.
	for i := range limit {
		allow(snowflake.ID(100+i), now, time.Minute)
	}
	if allow(99, now, time.Minute) {
		t.Error("allowed past the limit")
	}
	if !allow(99, now.Add(time.Minute), time.Minute) {
		t.Error("ended entries not pruned")
	}
	for i := range reply.MaxPaused + 5 {
		c.Pause(snowflake.ID(5000+i), now)
	}
	if n := c.Paused(now); n != reply.MaxPaused {
		t.Errorf("paused %d", n)
	}
	if !c.Held(5000, now) || c.Held(5000, now.Add(reply.PauseFor)) || c.Held(4999, now) {
		t.Error("Held doesn't follow the pause")
	}
	if n := c.Paused(now.Add(reply.PauseFor)); n != 0 {
		t.Errorf("paused after PauseFor: %d", n)
	}
}

// TestCooldownsByKey: keys of one channel cool down apart, and its pause holds them all.
func TestCooldownsByKey(t *testing.T) {
	t.Parallel()
	c := reply.NewCooldowns[string](10)
	now := time.Unix(1000, 0)
	if !c.Allow("a", 1, now, time.Minute) || !c.Allow("b", 1, now, time.Minute) || c.Allow("a", 1, now, time.Minute) {
		t.Error("keys share a cooldown")
	}
	if !c.Active("a", 1, now) || c.Active("a", 1, now.Add(time.Minute)) || c.Active("c", 1, now) {
		t.Error("active: want a's alone, for a minute")
	}
	c.Pause(1, now)
	if !c.Active("c", 1, now) || c.Active("c", 2, now) {
		t.Error("active: want the paused channel's")
	}
	if c.Allow("c", 1, now, 0) || !c.Allow("c", 2, now, 0) {
		t.Error("the pause isn't the channel's")
	}
}

// TestCooldownsForget: only the matching keys' cooldowns end, and no pause.
func TestCooldownsForget(t *testing.T) {
	t.Parallel()
	c := reply.NewCooldowns[string](10)
	now := time.Unix(1000, 0)
	c.Allow("a", 1, now, time.Hour)
	c.Allow("b", 1, now, time.Hour)
	c.Pause(2, now)
	c.Forget(func(k string) bool { return k == "a" })
	if !c.Allow("a", 1, now, 0) || c.Allow("b", 1, now, 0) || c.Allow("a", 2, now, 0) {
		t.Error("want a's cooldown ended, b's and channel 2's pause running")
	}
}

func TestThrottle(t *testing.T) {
	t.Parallel()
	var th reply.Throttle
	now := time.Unix(1000, 0)
	if level, attrs := th.Next(now, slog.LevelWarn, nil); level != slog.LevelWarn || len(attrs) != 1 || attrs[0].Value.Int64() != 0 {
		t.Errorf("first line: %v %v", level, attrs)
	}
	for range 2 {
		if level, attrs := th.Next(now, slog.LevelWarn, nil); level != slog.LevelDebug || attrs != nil {
			t.Errorf("within LogEvery: %v %v", level, attrs)
		}
	}
	if level, attrs := th.Next(now.Add(reply.LogEvery), slog.LevelWarn, nil); level != slog.LevelWarn || attrs[0].Value.Int64() != 2 {
		t.Errorf("after LogEvery: %v %v", level, attrs)
	}
}
