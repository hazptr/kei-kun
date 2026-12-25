package modlog

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/auditlog"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

func park(target snowflake.ID, at time.Time) parked {
	return parked{action: auditlog.Action{Kind: "ban", TargetID: target}, channel: modLog, at: at}
}

func targets(ps []parked) []snowflake.ID {
	out := make([]snowflake.ID, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.action.TargetID)
	}
	return out
}

func TestPendingActions(t *testing.T) {
	t.Parallel()
	now := clock()
	t.Run("take", func(t *testing.T) {
		t.Parallel()
		q := newPendingActions(4)
		if out, ok := q.park(park(1, now)); !ok || out != nil {
			t.Fatalf("park = %v, %v", out, ok)
		}
		if p, ok := q.take(1); !ok || p.action.TargetID != 1 {
			t.Errorf("take(1) = %+v, %v", p, ok)
		}
		if _, ok := q.take(1); ok || q.len() != 0 {
			t.Error("taken twice")
		}
	})
	t.Run("cap overflow posts the oldest", func(t *testing.T) {
		t.Parallel()
		q := newPendingActions(2)
		q.park(park(1, now))
		q.park(park(2, now))
		out, ok := q.park(park(3, now))
		if !ok || fmt.Sprint(targets(out)) != "[1]" || q.len() != 2 {
			t.Errorf("overflow = %v, %v, len %d; want [1] out, 2 held", targets(out), ok, q.len())
		}
		if _, ok := q.take(1); ok {
			t.Error("1 still parked")
		}
	})
	t.Run("a second action for one target posts the first", func(t *testing.T) {
		t.Parallel()
		q := newPendingActions(4)
		q.park(park(1, now))
		out, _ := q.park(park(1, now.Add(time.Second)))
		if fmt.Sprint(targets(out)) != "[1]" || q.len() != 1 {
			t.Errorf("out %v, len %d", targets(out), q.len())
		}
		if p, _ := q.take(1); !p.at.Equal(now.Add(time.Second)) {
			t.Errorf("kept the action at %v, want the later one", p.at)
		}
	})
	t.Run("expired, oldest first", func(t *testing.T) {
		t.Parallel()
		q := newPendingActions(4)
		q.park(park(1, now))
		q.park(park(2, now.Add(time.Second)))
		q.park(park(3, now.Add(3*time.Second)))
		if got := targets(q.expired(now.Add(time.Second))); fmt.Sprint(got) != "[1 2]" {
			t.Errorf("expired = %v, want [1 2]", got)
		}
		if q.len() != 1 {
			t.Errorf("len = %d, want 1", q.len())
		}
	})
	t.Run("close", func(t *testing.T) {
		t.Parallel()
		q := newPendingActions(4)
		q.park(park(2, now))
		q.park(park(1, now.Add(time.Second)))
		if got := targets(q.close()); fmt.Sprint(got) != "[2 1]" {
			t.Errorf("close = %v, want [2 1]", got)
		}
		if out, ok := q.park(park(3, now)); ok || out != nil || q.len() != 0 {
			t.Errorf("park after close = %v, %v", out, ok)
		}
	})
	t.Run("concurrent", func(t *testing.T) {
		t.Parallel()
		q := newPendingActions(16)
		var wg sync.WaitGroup
		for g := range 8 {
			wg.Go(func() {
				for i := range 300 {
					id := snowflake.ID(g*1000 + i%50)
					q.park(park(id, now.Add(time.Duration(i)*time.Millisecond)))
					q.take(id + 1)
					q.expired(now)
				}
			})
		}
		wg.Wait()
		if q.len() > 16 {
			t.Errorf("len = %d, want at most 16", q.len())
		}
	})
}

// testClock is a clock tests move.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type auditRig struct {
	m     *Module
	r     *discordtest.Rest
	c     *bot.Client
	posts *logpost.Poster
	clock *testClock
}

// discardDB stands in for the database in tests of posts alone: it accepts the member_events
// writes and keeps nothing. Nothing else in these paths reads or writes.
type discardDB struct{ db.DBTX }

func (discardDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

// newAuditRig builds the module without a database, logging mod actions only.
func newAuditRig() *auditRig {
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	tc := &testClock{t: clock()}
	log := slog.New(slog.DiscardHandler)
	posts := logpost.New(r, tc.now, log)
	m := New(Deps{
		Settings: core.Fixed(Settings{CacheTTL: time.Hour}),
		Shared:   core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}}), DB: discardDB{}, Posts: posts, Caches: c.Caches,
		Self: c, Native: nativeCases(false), Now: tc.now, Log: log,
	})
	return &auditRig{m: m, r: r, c: c, posts: posts, clock: tc}
}

func testUser(i int) discord.User {
	return discord.User{ID: snowflake.ID(1215000000000100000 + i), Username: fmt.Sprintf("user%d", i)}
}

func (g *auditRig) leave(t *testing.T, u discord.User) {
	t.Helper()
	if err := g.m.onLeave(t.Context(), discordtest.MemberLeave(g.c, guildID, u, discord.Member{})); err != nil {
		t.Fatal(err)
	}
}

func (g *auditRig) audit(t *testing.T, action discord.AuditLogEvent, u discord.User) {
	t.Helper()
	entry := discord.AuditLogEntry{ID: snowflake.New(g.clock.now()), ActionType: action, TargetID: &u.ID, UserID: moderatorID}
	if err := g.m.onAudit(t.Context(), discordtest.AuditLogEntry(g.c, guildID, entry)); err != nil {
		t.Fatal(err)
	}
}

// members returns the Member field of every mod log embed posted, in order, and fails on any
// REST call but a post.
func (g *auditRig) members(t *testing.T) []string {
	t.Helper()
	g.posts.Flush(t.Context())
	var out []string
	for _, call := range g.r.Calls() {
		if call.Method != discordtest.MethodCreateMessage {
			t.Fatalf("REST call %s, want only log posts", call.Method)
		}
		for i := range call.Message.Embeds {
			out = append(out, call.Message.Embeds[i].Fields[0].Value)
		}
	}
	return out
}

func named(u discord.User) string { return fmt.Sprintf("<@%d> %s (`%d`)", u.ID, u.Username, u.ID) }
func bare(u discord.User) string  { return fmt.Sprintf("<@%d> (`%d`)", u.ID, u.ID) }

func TestAuditBeforeLeave(t *testing.T) {
	t.Parallel()
	t.Run("leave completes the entry", func(t *testing.T) {
		t.Parallel()
		g := newAuditRig()
		u := testUser(1)
		g.audit(t, discord.AuditLogEventMemberBanAdd, u)
		if got := g.members(t); len(got) != 0 {
			t.Fatalf("posted %q before the leave", got)
		}
		g.clock.add(time.Second)
		g.leave(t, u)
		g.m.settle(t.Context())
		if got := g.members(t); len(got) != 1 || got[0] != named(u) {
			t.Errorf("posts %q, want %q", got, named(u))
		}
	})
	t.Run("no leave: the ID after the wait", func(t *testing.T) {
		t.Parallel()
		g := newAuditRig()
		u := testUser(1)
		g.audit(t, discord.AuditLogEventMemberKick, u)
		g.clock.add(parkWait - time.Second)
		g.m.settle(t.Context())
		if got := g.members(t); len(got) != 0 {
			t.Fatalf("posted %q before the wait was over", got)
		}
		g.clock.add(time.Second)
		g.m.settle(t.Context())
		g.leave(t, u) // too late: the post is out
		if got := g.members(t); len(got) != 1 || got[0] != bare(u) {
			t.Errorf("posts %q, want %q", got, bare(u))
		}
	})
	t.Run("unban and timeout aren't parked", func(t *testing.T) {
		t.Parallel()
		g := newAuditRig()
		u := testUser(1)
		g.audit(t, discord.AuditLogEventMemberBanRemove, u)
		if got := g.members(t); len(got) != 1 || got[0] != bare(u) {
			t.Errorf("posts %q, want %q", got, bare(u))
		}
	})
	t.Run("cap overflow posts the oldest at once", func(t *testing.T) {
		t.Parallel()
		g := newAuditRig()
		g.m.pending = newPendingActions(2)
		for i := range 3 {
			g.audit(t, discord.AuditLogEventMemberBanAdd, testUser(i))
		}
		if got := g.members(t); len(got) != 1 || got[0] != bare(testUser(0)) {
			t.Errorf("posts %q, want the oldest without a name", got)
		}
	})
}

func TestSettleLoop(t *testing.T) {
	t.Parallel()
	t.Run("timer", func(t *testing.T) {
		t.Parallel()
		g := newAuditRig()
		g.m.parkWait = 0 // every parked entry is due on the first tick
		u := testUser(1)
		g.audit(t, discord.AuditLogEventMemberBanAdd, u)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- g.m.settleLoop(ctx) }()
		// Wait for the post itself: the entry leaves the parked set before it is enqueued.
		deadline := time.Now().Add(5 * time.Second)
		for len(g.r.Calls()) == 0 && time.Now().Before(deadline) {
			g.posts.Flush(t.Context())
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := g.members(t); len(got) != 1 || got[0] != bare(u) {
			t.Errorf("posts %q, want %q", got, bare(u))
		}
	})
	t.Run("shutdown posts what is parked, then parks nothing", func(t *testing.T) {
		t.Parallel()
		g := newAuditRig()
		g.m.parkWait = time.Hour
		u1, u2, u3 := testUser(1), testUser(2), testUser(3)
		g.audit(t, discord.AuditLogEventMemberBanAdd, u1)
		g.audit(t, discord.AuditLogEventMemberKick, u2)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := g.m.settleLoop(ctx); err != nil {
			t.Fatal(err)
		}
		// An entry still being handled while the host drains posts at once.
		g.audit(t, discord.AuditLogEventMemberBanAdd, u3)
		want := []string{bare(u1), bare(u2), bare(u3)}
		if got := g.members(t); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("posts %q, want %q", got, want)
		}
	})
}

// TestAuditWaveNoREST: a wave of bans by another bot, beyond the recently left's count, then
// one past its age: the users still held are named, the rest post their ID after the wait,
// and Discord is called for nothing but the posts.
func TestAuditWaveNoREST(t *testing.T) {
	t.Parallel()
	g := newAuditRig()
	const over = 100
	n := leftMax + over
	for i := range n {
		u := testUser(i)
		g.r.SetUser(u) // Discord has every user: a fetch would find each name
		g.leave(t, u)
	}
	for i := range n {
		g.audit(t, discord.AuditLogEventMemberBanAdd, testUser(i))
		if i%500 == 0 {
			g.posts.Flush(t.Context()) // under logpost's per-channel queue limit
		}
	}
	late := testUser(n)
	g.leave(t, late)
	g.clock.add(leftTTL + time.Second)
	g.audit(t, discord.AuditLogEventMemberBanAdd, late)
	g.clock.add(parkWait)
	g.m.settle(t.Context())

	got := g.members(t)
	if len(got) != n+1 {
		t.Fatalf("%d posts, want %d", len(got), n+1)
	}
	names := 0
	for _, f := range got {
		if strings.Contains(f, "> user") {
			names++
		}
	}
	if names != leftMax {
		t.Errorf("%d named, want %d (the recently left's count)", names, leftMax)
	}
	if got[len(got)-1] != bare(late) {
		t.Errorf("last post %q, want %q: the leave was past the age", got[len(got)-1], bare(late))
	}
}
