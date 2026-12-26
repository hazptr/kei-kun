package levels

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// fakeMembers is membersDB in memory: each user's row reads left or not; users without a row
// have none. It records the statements.
type fakeMembers struct {
	mu    sync.Mutex
	left  map[snowflake.ID]bool
	pages int // leftPage calls
	marks []string
	err   error
}

func newFakeMembers() *fakeMembers { return &fakeMembers{left: map[snowflake.ID]bool{}} }

func (f *fakeMembers) mark(what string, users []snowflake.ID, left bool) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return 0, f.err
	}
	var n int64
	for _, u := range users {
		f.marks = append(f.marks, what+" "+u.String())
		if l, ok := f.left[u]; ok && l != left {
			f.left[u] = left
			n++
		}
	}
	return n, nil
}

func (f *fakeMembers) markLeft(_ context.Context, users []snowflake.ID) (int64, error) {
	return f.mark("left", users, true)
}

func (f *fakeMembers) markBack(_ context.Context, users []snowflake.ID) (cleared, queued int64, err error) {
	n, err := f.mark("back", users, false)
	return n, 0, err
}

func (f *fakeMembers) rejoin(_ context.Context, user snowflake.ID) (bool, error) {
	_, err := f.mark("back", []snowflake.ID{user}, false)
	return false, err
}

func (f *fakeMembers) leftPage(_ context.Context, after snowflake.ID, limit int) ([]storedMember, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages++
	if f.err != nil {
		return nil, f.err
	}
	var out []storedMember
	for u, l := range f.left {
		if u > after {
			out = append(out, storedMember{user: u, left: l})
		}
	}
	slices.SortFunc(out, func(a, b storedMember) int { return cmp.Compare(a.user, b.user) })
	return out[:min(len(out), limit)], nil
}

func (f *fakeMembers) state() (pages int, marks []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pages, slices.Clone(f.marks)
}

// cacheMembers caches the guild with count members and the users as its cached members.
func cacheMembers(h *harness, count int, users ...snowflake.ID) {
	h.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}, MemberCount: count})
	for _, u := range users {
		h.client.Caches.AddMember(discord.Member{GuildID: discordtest.GuildID, User: discord.User{ID: u}})
	}
}

// users are n user IDs from base.
func users(base snowflake.ID, n int) []snowflake.ID {
	out := make([]snowflake.ID, n)
	for i := range out {
		out[i] = base + snowflake.ID(i)
	}
	return out
}

// leftAt is guild's user's left_at; ok false without a row.
func leftAt(t *testing.T, pool *pgxpool.Pool, guild, user snowflake.ID) (at *time.Time, ok bool) {
	t.Helper()
	err := pool.QueryRow(t.Context(), `SELECT left_at FROM xp WHERE guild_id = $1 AND user_id = $2`,
		db.ID64(guild), db.ID64(user)).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return at, true
}

// seedXP inserts guild's rows for users with 100 XP, left when left is true.
func seedXP(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID, left bool, users ...snowflake.ID) {
	t.Helper()
	for _, u := range users {
		if _, err := pool.Exec(t.Context(),
			`INSERT INTO xp (guild_id, user_id, xp, left_at) VALUES ($1, $2, 100, CASE WHEN $3 THEN now() END)`,
			db.ID64(guild), db.ID64(u), left); err != nil {
			t.Fatal(err)
		}
	}
}

// leave runs the leave handler for u.
func leave(t *testing.T, h *harness, u snowflake.ID) {
	t.Helper()
	if err := h.m.onLeave(t.Context(), discordtest.MemberLeave(h.client, discordtest.GuildID, discord.User{ID: u}, discord.Member{})); err != nil {
		t.Fatal(err)
	}
}

// join runs the join handler for u.
func join(t *testing.T, h *harness, u snowflake.ID) {
	t.Helper()
	if err := h.m.onJoin(t.Context(), discordtest.MemberJoin(h.client, discordtest.GuildID, discord.Member{User: discord.User{ID: u}})); err != nil {
		t.Fatal(err)
	}
}

// pending is the module's pending leaves and how many members' events it keeps.
func pending(m *Module) (left []snowflake.ID, events int) {
	m.evMu.Lock()
	defer m.evMu.Unlock()
	left = slices.Sorted(maps.Keys(m.pendingLeft))
	return left, len(m.events)
}

func xpRows(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM xp`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestJoinLeave: against Postgres, a leave marks the member's row left and a join clears it, by
// primary key; a member who never earned gets no row; a repeated leave keeps the first time; the
// other guild's row of the same user stays. The migration replaced the leaderboard index with the
// rank index.
func TestJoinLeave(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := newHarness(t, enabled(), time.Now, maxHeld)
	h.m.members = pgMembers{pool: pool, guild: discordtest.GuildID}
	seedXP(t, pool, discordtest.GuildID, false, member1)
	seedXP(t, pool, otherGuild, false, member1)
	ctx := t.Context()

	leave(t, h, member1)
	first, ok := leftAt(t, pool, discordtest.GuildID, member1)
	if !ok || first == nil {
		t.Fatalf("after a leave left_at = %v (row %v), want set", first, ok)
	}
	leave(t, h, member1)
	if again, _ := leftAt(t, pool, discordtest.GuildID, member1); again == nil || !again.Equal(*first) {
		t.Errorf("a second leave moved left_at %v to %v", first, again)
	}
	if at, _ := leftAt(t, pool, otherGuild, member1); at != nil {
		t.Errorf("the other guild's row left_at = %v, want NULL", at)
	}
	join(t, h, member1)
	if at, _ := leftAt(t, pool, discordtest.GuildID, member1); at != nil {
		t.Errorf("after a rejoin left_at = %v, want NULL", at)
	}

	leave(t, h, member2)
	join(t, h, member2)
	if _, ok := leftAt(t, pool, discordtest.GuildID, member2); ok || xpRows(t, pool) != 2 {
		t.Errorf("a member who never earned: row %v, %d rows; want none, 2", ok, xpRows(t, pool))
	}
	if r, _ := storedXP(t, pool, discordtest.GuildID, member1); r.xp != 100 {
		t.Errorf("XP after leaving and rejoining = %d, want 100 kept", r.xp)
	}

	var def string
	if err := pool.QueryRow(ctx, `SELECT pg_get_indexdef('xp_rank_idx'::regclass)`).
		Scan(&def); err != nil || !strings.Contains(def, "(guild_id, xp DESC, user_id) WHERE ((left_at IS NULL) AND (xp > 0))") {
		t.Errorf("xp_rank_idx = %q, %v", def, err)
	}
	var gone bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('xp_leaderboard_idx') IS NULL`).Scan(&gone); err != nil || !gone {
		t.Errorf("xp_leaderboard_idx: gone %v, %v; want dropped", gone, err)
	}
}

// TestHandlerErrors: a failed statement is the handler's error, naming the member.
func TestHandlerErrors(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), time.Now, maxHeld)
	h.members.err = errDown
	err := h.m.onLeave(t.Context(), discordtest.MemberLeave(h.client, discordtest.GuildID, discord.User{ID: member1}, discord.Member{}))
	if !errors.Is(err, errDown) || !strings.Contains(err.Error(), member1.String()) {
		t.Errorf("onLeave = %v, want errDown naming the member", err)
	}
	err = h.m.onJoin(t.Context(), discordtest.MemberJoin(h.client, discordtest.GuildID, discord.Member{User: discord.User{ID: member1}}))
	if !errors.Is(err, errDown) || !strings.Contains(err.Error(), member1.String()) {
		t.Errorf("onJoin = %v, want errDown naming the member", err)
	}
}

// TestReconcile: against Postgres, reconcile walks the rows across pages (a partial last page,
// then an exact multiple with an empty page after it), marks left the rows of members the cache
// lacks and back those of cached members, leaves correct rows and other guilds alone, and a
// second run changes nothing.
func TestReconcile(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := newHarness(t, enabled(), time.Now, maxHeld)
	h.m.members = pgMembers{pool: pool, guild: discordtest.GuildID}
	h.m.pageSize = 2
	u := users(1215000000000001000, 7)
	// In the server: u[0] and u[4] marked left (back), u[1] and u[6] right. Gone: u[2] and u[5]
	// in the server (left), u[3] right.
	seedXP(t, pool, discordtest.GuildID, true, u[0], u[3], u[4])
	seedXP(t, pool, discordtest.GuildID, false, u[1], u[2], u[5], u[6])
	seedXP(t, pool, otherGuild, false, u[2])
	seedXP(t, pool, otherGuild, true, u[0])
	cacheMembers(h, 4, u[0], u[1], u[4], u[6])

	check := func(when string) {
		t.Helper()
		for i, wantLeft := range []bool{false, false, true, true, false, true, false} {
			if at, _ := leftAt(t, pool, discordtest.GuildID, u[i]); (at != nil) != wantLeft {
				t.Errorf("%s: u[%d] left_at %v, want left %v", when, i, at, wantLeft)
			}
		}
		if at, _ := leftAt(t, pool, otherGuild, u[2]); at != nil {
			t.Errorf("%s: other guild's u[2] marked left", when)
		}
		if at, _ := leftAt(t, pool, otherGuild, u[0]); at == nil {
			t.Errorf("%s: other guild's u[0] marked back", when)
		}
	}
	h.m.reconcile(t.Context())
	check("first run")
	if n := len(h.logs.At(slog.LevelInfo, "reconciled")); n != 1 {
		t.Errorf("%d reconciled logs, want 1", n)
	}
	h.m.pageSize = 7
	h.m.reconcile(t.Context())
	check("second run")
	if len(h.logs.At(slog.LevelWarn, "")) != 0 {
		t.Errorf("%d warnings, want none", len(h.logs.At(slog.LevelWarn, "")))
	}
}

// TestReconcilePages: reconcile reads pages until one comes back short, each after the last
// page's last user; a failed page ends the run with a warning and no later page.
func TestReconcilePages(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), time.Now, maxHeld)
	h.m.pageSize = 3
	all := users(1215000000000001000, 6)
	for _, u := range all {
		h.members.left[u] = false
	}
	cacheMembers(h, 6, all...)
	h.m.reconcile(t.Context())
	if pages, marks := h.members.state(); pages != 3 || len(marks) != 0 {
		t.Errorf("6 rows at 3 a page: %d pages, marks %v; want 3 (the last empty), none", pages, marks)
	}
	h.members.err = errDown
	h.m.reconcile(t.Context())
	if pages, _ := h.members.state(); pages != 4 || len(h.logs.At(slog.LevelWarn, "reconcile failed")) != 1 {
		t.Errorf("a failed page: %d pages in all, %d warnings; want 4, 1", pages, len(h.logs.At(slog.LevelWarn, "reconcile failed")))
	}
}

// TestReconcileSkipsPartialCache: a cache holding 94% of MemberCount skips the run (no
// statement, a warning, health Degraded with the counts); at 95% it runs and health clears. A
// guild not cached skips without a statement or a warning.
func TestReconcileSkipsPartialCache(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), time.Now, maxHeld)
	h.members.left[member1] = false
	h.m.reconcile(t.Context())
	if pages, _ := h.members.state(); pages != 0 || len(h.logs.At(slog.LevelWarn, "")) != 0 {
		t.Fatalf("guild not cached: %d pages, %d warnings; want none", pages, len(h.logs.At(slog.LevelWarn, "")))
	}

	cached := users(1215000000000002000, 94)
	cacheMembers(h, 100, cached...)
	h.m.reconcile(t.Context())
	if pages, _ := h.members.state(); pages != 0 {
		t.Errorf("94 of 100 cached: %d pages, want skipped", pages)
	}
	if n := len(h.logs.At(slog.LevelWarn, "reconcile skipped: member cache partial")); n != 1 {
		t.Errorf("%d skip warnings, want 1", n)
	}
	health := h.m.Health(t.Context())
	if health.Worst() != core.StateDegraded || !strings.Contains(healthtest.Problems(&health), "Members who left not checked: 94 of 100 members known") {
		t.Errorf("health = %v %q, want Degraded with the skip", health.Worst(), healthtest.Problems(&health))
	}

	cacheMembers(h, 100, 1215000000000002094)
	h.m.reconcile(t.Context())
	if pages, marks := h.members.state(); pages != 1 || !slices.Equal(marks, []string{"left " + member1.String()}) {
		t.Errorf("95 of 100 cached: %d pages, marks %v; want 1, member1 marked left", pages, marks)
	}
	if health := h.m.Health(t.Context()); health.Worst() != core.StateOK || healthtest.Problems(&health) != "" {
		t.Errorf("health after a run = %v %q, want OK", health.Worst(), healthtest.Problems(&health))
	}
}

// TestReconcileWaitsForList: until the session's member list has been read nothing is marked, without
// a warning, and the job tries again in five minutes.
func TestReconcileWaitsForList(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.members.left[member1], h.members.left[member2] = false, true
		cacheMembers(h, 2, member1, member2) // left in the gap, and still cached
		h.listing.unread.Store(true)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- job(t, h.m, "reconcile").Run(ctx) }()
		h.m.wakeReconcile()
		synctest.Wait()
		if pages, _ := h.members.state(); pages != 0 || len(h.logs.At(slog.LevelWarn, "")) != 0 {
			t.Errorf("list not read: %d pages, %d warnings; want none", pages, len(h.logs.At(slog.LevelWarn, "")))
		}
		h.client.Caches.RemoveMember(discordtest.GuildID, member1)
		h.client.Caches.RemoveMember(discordtest.GuildID, member2)
		cacheMembers(h, 1, member3)
		h.listing.unread.Store(false)
		time.Sleep(reconcileRetry)
		synctest.Wait()
		if _, marks := h.members.state(); !slices.Equal(marks, []string{"left " + member1.String()}) {
			t.Errorf("list read: marks %v, want member1 left", marks)
		}
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// TestReconcileOutage: an outage or a new session during a run ends it before the page's writes, at
// each step of disgo's, and it is due again soon.
func TestReconcileOutage(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(h *harness){
		"server gone": func(h *harness) { h.client.Caches.RemoveGuild(discordtest.GuildID) },
		"list unread": func(h *harness) { h.listing.unread.Store(true) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, enabled(), time.Now, maxHeld)
			h.members.left[member1] = false
			cacheMembers(h, 1, member2)
			h.m.testBeforeWrites = func() { lose(h) }
			if !h.m.reconcile(t.Context()) {
				t.Error("run counted as done")
			}
			if pages, marks := h.members.state(); pages != 1 || len(marks) != 0 {
				t.Errorf("%d pages, marks %v; want 1, none", pages, marks)
			}
			if n := len(h.logs.At(slog.LevelWarn, "")) + len(h.logs.At(slog.LevelInfo, "reconciled")); n != 0 {
				t.Errorf("%d warnings or finished runs, want none", n)
			}
		})
	}
}

// TestPendingLeave: against Postgres, a member whose XP is still in memory when they leave gets
// their row written left by the next flush; one who rejoins before it gets theirs in the server;
// one who never earned gets none. Drain marks a leave as the flush does. The records go once
// marked.
func TestPendingLeave(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	clk := newClock()
	h := pgModule(t, pool, discordtest.GuildID, clk)
	h.say(t, member1, chanA)
	h.say(t, member2, chanA)
	leave(t, h, member1)
	leave(t, h, member2)
	leave(t, h, member3)
	join(t, h, member2)
	if left, _ := pending(h.m); !slices.Equal(left, []snowflake.ID{member1, member3}) {
		t.Fatalf("pending leaves = %v, want member1 and member3", left)
	}
	if err := h.m.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if at, ok := leftAt(t, pool, discordtest.GuildID, member1); !ok || at == nil {
		t.Errorf("member1 after the flush: row %v, left_at %v; want left", ok, at)
	}
	if at, ok := leftAt(t, pool, discordtest.GuildID, member2); !ok || at != nil {
		t.Errorf("member2 (rejoined) after the flush: row %v, left_at %v; want in the server", ok, at)
	}
	if _, ok := leftAt(t, pool, discordtest.GuildID, member3); ok {
		t.Error("member3 (never earned) has a row")
	}
	if left, _ := pending(h.m); len(left) != 0 {
		t.Errorf("pending leaves after the flush = %v, want none", left)
	}

	clk.Advance(time.Minute)
	h.say(t, member3, chanA)
	leave(t, h, member3)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := h.m.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if at, ok := leftAt(t, pool, discordtest.GuildID, member3); !ok || at == nil {
		t.Errorf("member3 after Drain: row %v, left_at %v; want left", ok, at)
	}
	if left, _ := pending(h.m); len(left) != 0 {
		t.Errorf("pending leaves after Drain = %v, want none", left)
	}
	if n := len(h.logs.At(slog.LevelWarn, "")); n != 0 {
		t.Errorf("%d warnings, want none", n)
	}
}

// TestPendingLeaveFailed: when marking the pending leaves fails, they stay for the next flush.
func TestPendingLeaveFailed(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), time.Now, maxHeld)
	leave(t, h, member1)
	h.members.err = errDown
	if err := h.m.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left, _ := pending(h.m); !slices.Equal(left, []snowflake.ID{member1}) ||
		len(h.logs.At(slog.LevelWarn, "mark pending leaves failed")) != 1 {
		t.Fatalf("after a failed mark: pending %v, %d warnings; want member1 kept, 1", left,
			len(h.logs.At(slog.LevelWarn, "mark pending leaves failed")))
	}
	h.members.err = nil
	if err := h.m.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left, _ := pending(h.m); len(left) != 0 {
		t.Errorf("pending after the next flush = %v, want none", left)
	}
}

// TestReconcileLeavesHandledMembers: a member who leaves and rejoins between a page's cache reads
// and its writes is left to the handlers, so reconcile doesn't mark them left over the join;
// the rest of the page is corrected, a member handled before the run included. Each run prunes
// the events from before it.
func TestReconcileLeavesHandledMembers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.members.left[member1] = false
		h.members.left[member2] = false
		cacheMembers(h, 1, member3)
		join(t, h, member2) // handled before the run: no row changes, the cache still lacks member2
		time.Sleep(time.Millisecond)
		h.m.testBeforeWrites = func() {
			h.m.testBeforeWrites = nil
			leave(t, h, member1)
			h.client.Caches.AddMember(discord.Member{GuildID: discordtest.GuildID, User: discord.User{ID: member1}})
			join(t, h, member1)
		}
		h.m.reconcile(t.Context())
		_, marks := h.members.state()
		want := []string{"back " + member2.String(), "left " + member1.String(), "back " + member1.String(), "left " + member2.String()}
		if !slices.Equal(marks, want) {
			t.Errorf("statements = %v, want %v", marks, want)
		}
		if h.members.left[member1] || !h.members.left[member2] {
			t.Errorf("member1 left %v, member2 left %v; want false, true", h.members.left[member1], h.members.left[member2])
		}
		if _, events := pending(h.m); events != 1 {
			t.Errorf("%d events kept after the run, want 1 (member2's, from before it, pruned)", events)
		}
		time.Sleep(time.Millisecond)
		h.m.reconcile(t.Context())
		if _, events := pending(h.m); events != 0 {
			t.Errorf("%d events kept after the next run, want none", events)
		}
	})
}

// TestReconcileRetry: a run skipped for a partial cache is retried reconcileRetry later, again
// while it stays partial; a run that finds the guild uncached clears the skip from health and
// waits the full hour.
func TestReconcileRetry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.members.left[member1] = false
		cacheMembers(h, 100, users(1215000000000002000, 94)...)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := job(t, h.m, "reconcile").Run(ctx); err != nil {
				t.Errorf("reconcile job: %v", err)
			}
		}()
		defer func() {
			cancel()
			<-done
		}()
		check := func(skips, pages int, degraded bool, when string) {
			t.Helper()
			synctest.Wait()
			gotSkips := len(h.logs.At(slog.LevelWarn, "reconcile skipped: member cache partial"))
			gotPages, _ := h.members.state()
			hl := h.m.Health(ctx)
			gotDegraded := hl.Worst() == core.StateDegraded
			if gotSkips != skips || gotPages != pages || gotDegraded != degraded {
				t.Fatalf("%s: %d skips, %d pages, degraded %v; want %d, %d, %v", when, gotSkips, gotPages, gotDegraded,
					skips, pages, degraded)
			}
		}
		time.Sleep(reconcileEvery)
		check(1, 0, true, "at an hour")
		time.Sleep(reconcileRetry - time.Millisecond)
		check(1, 0, true, "just before the retry")
		time.Sleep(time.Millisecond)
		check(2, 0, true, "the retry, still partial")

		h.client.Caches.RemoveGuild(discordtest.GuildID)
		time.Sleep(reconcileRetry)
		check(2, 0, false, "the next retry, guild not cached")
		cacheMembers(h, 100, 1215000000000002094)
		time.Sleep(reconcileEvery - time.Millisecond)
		check(2, 0, false, "just before an hour after the uncached run")
		time.Sleep(time.Millisecond)
		check(2, 1, false, "an hour after the uncached run")
	})
}

// job is m's job named name.
func job(t *testing.T, m *Module, name string) core.Job {
	t.Helper()
	for _, j := range m.Jobs() {
		if j.Name == name {
			return j
		}
	}
	t.Fatalf("no job %q", name)
	return core.Job{}
}

// TestReconcileSchedule: the job runs reconcile an hour after it starts and every hour after a
// run, two minutes after a GuildReady (two in a row are one run), and at once when woken.
func TestReconcileSchedule(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		cacheMembers(h, 1, member1)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := job(t, h.m, "reconcile").Run(ctx); err != nil {
				t.Errorf("reconcile job: %v", err)
			}
		}()
		defer func() {
			cancel()
			<-done
		}()
		runs := func(want int, when string) {
			t.Helper()
			synctest.Wait()
			if pages, _ := h.members.state(); pages != want {
				t.Fatalf("%s: %d runs, want %d", when, pages, want)
			}
		}
		runs(0, "at start")
		time.Sleep(reconcileEvery - time.Millisecond)
		runs(0, "just before an hour")
		time.Sleep(time.Millisecond)
		runs(1, "at an hour")

		ready := discordtest.GuildReady(h.client, discordtest.GuildID)
		for range 2 {
			if err := h.m.onReady(ctx, ready); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(reconcileAfterReady - time.Millisecond)
		runs(1, "just before 2 minutes after GuildReady")
		time.Sleep(time.Millisecond)
		runs(2, "2 minutes after GuildReady")
		time.Sleep(reconcileAfterReady)
		runs(2, "the second GuildReady")
		time.Sleep(reconcileEvery - reconcileAfterReady - time.Millisecond)
		runs(2, "just before an hour after the last run")
		time.Sleep(time.Millisecond)
		runs(3, "an hour after the last run")

		h.m.wakeReconcile()
		runs(4, "woken")
		time.Sleep(reconcileEvery - time.Millisecond)
		runs(4, "just before an hour after the woken run")
		time.Sleep(time.Millisecond)
		runs(5, "an hour after the woken run")
	})
}

// listenerStep is the module as the host sees its handlers, without its chain step, jobs or Drain.
type listenerStep struct{ m *Module }

func (l listenerStep) Name() string                 { return l.m.Name() }
func (l listenerStep) Listen(s *core.Subscriptions) { l.m.Listen(s) }
func (l listenerStep) Limits() core.Limits          { return l.m.Limits() }

// TestHandlersNeverCallDiscord is the seam test of ADR 0014 §2 for the handlers: through a real
// host, a join, a leave (of a cached member and of one the cache lacked, of a member with a row
// and of one without) and a GuildReady make no REST call; each join and leave makes its one
// statement, and the GuildReady makes reconcile due without running it.
func TestHandlersNeverCallDiscord(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), time.Now, maxHeld)
	h.members.left[member1] = false
	cacheMembers(h, 3, member1, member2)
	hst := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID,
		Intents: gateway.IntentGuilds | gateway.IntentGuildMembers, Inline: true,
	}, slog.New(slog.DiscardHandler))
	if err := hst.Register(listenerStep{m: h.m}); err != nil {
		t.Fatal(err)
	}
	if err := hst.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	cachedMember, _ := h.client.Caches.Member(discordtest.GuildID, member1)
	done := h.rest.Forbid(t)
	hst.OnEvent(discordtest.MemberLeave(h.client, discordtest.GuildID, discord.User{ID: member1}, cachedMember))
	hst.OnEvent(discordtest.MemberLeave(h.client, discordtest.GuildID, discord.User{ID: member3}, discord.Member{}))
	hst.OnEvent(discordtest.MemberJoin(h.client, discordtest.GuildID, discord.Member{User: discord.User{ID: member1}}))
	hst.OnEvent(discordtest.MemberJoin(h.client, discordtest.GuildID, discord.Member{User: discord.User{ID: member2}}))
	hst.OnEvent(discordtest.GuildReady(h.client, discordtest.GuildID))
	done()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := hst.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if calls := h.rest.Calls(); len(calls) != 0 {
		t.Fatalf("calls in the handlers = %+v, want none", calls)
	}
	pages, marks := h.members.state()
	slices.Sort(marks)
	want := []string{"back " + member1.String(), "back " + member2.String(), "left " + member1.String(), "left " + member3.String()}
	if !slices.Equal(marks, want) || pages != 0 {
		t.Errorf("statements = %v and %d pages, want %v and none", marks, pages, want)
	}
	if h.members.left[member1] {
		t.Error("member1 reads left after leaving and rejoining")
	}
	if len(h.m.readyWake) != 1 {
		t.Error("GuildReady didn't make reconcile due")
	}
}
