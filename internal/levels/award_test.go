package levels

import (
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// clock is a manual clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// TestAward: which messages count and earn XP (ADR 0015 §4).
func TestAward(t *testing.T) {
	t.Parallel()
	webhook := snowflake.ID(77)
	withRoles := func(roles ...snowflake.ID) *discord.Member { return &discord.Member{RoleIDs: roles} }
	tests := []struct {
		name    string
		msg     discord.Message
		claimed string
		off     bool
		counts  bool // a message and an award are counted
		unknown bool // counted as Parent unknown
	}{
		{name: "member", msg: discord.Message{ChannelID: chanA}, counts: true},
		{name: "reply", msg: discord.Message{ChannelID: chanA, Type: discord.MessageTypeReply}, counts: true},
		{name: "plain role", msg: discord.Message{ChannelID: chanA, Member: withRoles(plain)}, counts: true},
		{name: "claimed", msg: discord.Message{ChannelID: chanA}, claimed: "tags", counts: true},
		{name: "thread under an earning channel", msg: discord.Message{ChannelID: threadB}, counts: true},
		{name: "channel not exempt", msg: discord.Message{ChannelID: chanB}, counts: true},
		{name: "bot", msg: discord.Message{ChannelID: chanA, Author: discord.User{Bot: true}}},
		{name: "system", msg: discord.Message{ChannelID: chanA, Author: discord.User{System: true}}},
		{name: "webhook", msg: discord.Message{ChannelID: chanA, WebhookID: &webhook}},
		{name: "join notice", msg: discord.Message{ChannelID: chanA, Type: discord.MessageTypeUserJoin}},
		{name: "thread created notice", msg: discord.Message{ChannelID: chanA, Type: discord.MessageTypeThreadCreated}},
		{name: "exempt channel", msg: discord.Message{ChannelID: forum}},
		{name: "thread under an exempt parent", msg: discord.Message{ChannelID: thread}},
		{name: "thread missing from the cache", msg: discord.Message{ChannelID: uncached}, unknown: true},
		{name: "exempt role", msg: discord.Message{ChannelID: chanA, Member: withRoles(plain, quiet)}},
		{name: "off", msg: discord.Message{ChannelID: chanA}, off: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := enabled()
			s.Enabled = !tt.off
			h := newHarness(t, s, newClock().now, maxHeld)
			msg := tt.msg
			author := msg.Author
			author.ID = member1
			msg.Author = author
			h.sendClaimed(t, msg, tt.claimed)
			e, held := h.entry(member1)
			if held != tt.counts {
				t.Fatalf("held = %v, want %v", held, tt.counts)
			}
			if tt.counts && (e.msgs != 1 || e.xp < 15 || e.xp > 25 || e.ch != msg.ChannelID) {
				t.Errorf("entry = %+v, want 1 message, 15–25 XP, channel %d", e, msg.ChannelID)
			}
			if got := h.m.parentUnknown.Load(); (got == 1) != tt.unknown {
				t.Errorf("parent unknown = %d, want counted %v", got, tt.unknown)
			}
		})
	}
}

// TestAwardNoXPScope: levels.no_xp decides who earns, from the cache: a member of its group
// earns nothing; staff, the owner and Administrators earn while no group of theirs is assigned
// (ADR 0018 §3, §11); a member whose role the cache lacks earns, counted as a scope cache miss
// (§9: an exemption is never granted to a member the rule can't be applied to).
func TestAwardNoXPScope(t *testing.T) {
	t.Parallel()
	const (
		admin   = snowflake.ID(1215000000000000022)
		unknown = snowflake.ID(1215000000000000023)
		owner   = member2
	)
	tests := []struct {
		name   string
		user   snowflake.ID
		roles  []snowflake.ID
		earns  bool
		missed bool
	}{
		{"no-XP group", member1, []snowflake.ID{plain, quiet}, false, false},
		{"plain member", member1, []snowflake.ID{plain}, true, false},
		{"administrator", member1, []snowflake.ID{admin}, true, false},
		{"owner", owner, nil, true, false},
		{"role not cached", member1, []snowflake.ID{quiet, unknown}, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, enabled(), newClock().now, maxHeld)
			h.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: owner}})
			h.client.Caches.AddRole(discord.Role{ID: admin, GuildID: discordtest.GuildID, Permissions: discord.PermissionAdministrator})
			h.send(t, discord.Message{ChannelID: chanA, Author: discord.User{ID: tt.user}, Member: &discord.Member{RoleIDs: tt.roles}})
			if _, held := h.entry(tt.user); held != tt.earns {
				t.Errorf("held = %v, want %v", held, tt.earns)
			}
			if got := h.m.scopeMisses.Load(); (got == 1) != tt.missed {
				t.Errorf("scope misses = %d, want counted %v", got, tt.missed)
			}
			if got := healthField(h.m.Health(t.Context()), "Scope cache misses"); (got == "1") != tt.missed {
				t.Errorf("health field = %q, want shown %v", got, tt.missed)
			}
		})
	}
	// The guild uncached: nobody can be resolved, so everyone earns.
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	h.client.Caches.RemoveGuild(discordtest.GuildID)
	h.send(t, discord.Message{ChannelID: chanA, Author: discord.User{ID: member1}, Member: &discord.Member{RoleIDs: []snowflake.ID{quiet}}})
	if _, held := h.entry(member1); !held || h.m.scopeMisses.Load() != 1 {
		t.Errorf("guild uncached: held %v, misses %d; want earning, 1", held, h.m.scopeMisses.Load())
	}
}

// healthField is the value of h's field name, "" if absent.
func healthField(h core.Health, name string) string {
	for _, f := range h.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// TestAwardNoExemptChannels: with no exempt channels every channel earns, one missing from the
// cache too, and the cache isn't read.
func TestAwardNoExemptChannels(t *testing.T) {
	t.Parallel()
	s := enabled()
	s.ExemptChannels = nil
	h := newHarness(t, s, newClock().now, maxHeld)
	h.say(t, member1, uncached)
	if e, ok := h.entry(member1); !ok || e.msgs != 1 || h.m.parentUnknown.Load() != 0 {
		t.Errorf("entry %+v (held %v), parent unknown %d; want held, 0", e, ok, h.m.parentUnknown.Load())
	}
}

// TestAwardCooldown: an award at the first message, none at cooldown − 1 ms, the next at
// cooldown, each message counted; the award's channel follows the awards only.
func TestAwardCooldown(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.say(t, member1, chanA)
	first, _ := h.entry(member1)
	clk.add(time.Minute - time.Millisecond)
	h.say(t, member1, chanB)
	second, _ := h.entry(member1)
	if second.xp != first.xp || second.msgs != 2 || second.ch != chanA || second.last != first.last {
		t.Errorf("at cooldown − 1 ms: %+v after %+v; want no award, 2 messages", second, first)
	}
	clk.add(time.Millisecond)
	h.say(t, member1, chanB)
	third, _ := h.entry(member1)
	if d := third.xp - second.xp; d < 15 || d > 25 || third.msgs != 3 || third.ch != chanB || third.last != clk.now().UnixMilli() {
		t.Errorf("at cooldown: %+v after %+v; want an award of 15–25 in chanB, 3 messages", third, second)
	}
}

// TestAwardRange: awards stay within [xp_min, xp_max] and reach both ends; xp_min = xp_max
// gives exactly that.
func TestAwardRange(t *testing.T) {
	t.Parallel()
	b := newBuffer(maxHeld, 7)
	seen := map[int32]bool{}
	for i := range 2000 {
		b.observe(snowflake.ID(i+1), chanA, 1, 60_000, 15, 25)
	}
	for _, e := range b.m {
		if e.xp < 15 || e.xp > 25 {
			t.Fatalf("award %d outside 15–25", e.xp)
		}
		seen[e.xp] = true
	}
	if len(seen) != 11 {
		t.Errorf("%d distinct awards, want all 11", len(seen))
	}
	b.observe(1<<40, chanA, 1, 60_000, 7, 7)
	if e := b.m[1<<40]; e.xp != 7 {
		t.Errorf("fixed award = %d, want 7", e.xp)
	}
}

// TestAwardStorm: 1,000 messages in a minute from one member are one award, 1,000 messages and
// one entry (hard case 8).
func TestAwardStorm(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	for range 1000 {
		h.say(t, member1, chanA)
		clk.add(50 * time.Millisecond)
	}
	e, _ := h.entry(member1)
	if e.msgs != 1000 || e.xp < 15 || e.xp > 25 || h.m.buf.held() != 1 {
		t.Errorf("entry %+v, %d held; want 1000 messages, one award, one entry", e, h.m.buf.held())
	}
}
