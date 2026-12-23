package levels

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// pgSync is one level_role_syncs row as stored.
type pgSync struct {
	from     *int32
	attempts int32
	gen      int64
	nextAt   time.Time
}

// storedSync is guild's user's sync row; ok false without one.
func storedSync(t *testing.T, pool *pgxpool.Pool, guild, user snowflake.ID) (pgSync, bool) {
	t.Helper()
	var s pgSync
	err := pool.QueryRow(t.Context(), `SELECT from_level, attempts, gen, next_at FROM level_role_syncs
		WHERE guild_id = $1 AND user_id = $2`, db.ID64(guild), db.ID64(user)).Scan(&s.from, &s.attempts, &s.gen, &s.nextAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return s, true
}

// syncCount is how many sync rows guild has.
func syncCount(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM level_role_syncs WHERE guild_id = $1`, db.ID64(guild)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// exec runs sql on pool.
func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// addReward stores a reward for guild.
func addReward(t *testing.T, pool *pgxpool.Pool, guild, role snowflake.ID, level int) {
	t.Helper()
	exec(t, pool, `INSERT INTO level_roles (guild_id, role_id, level) VALUES ($1, $2, $3)`, db.ID64(guild), db.ID64(role), level)
}

// putXP stores user's xp row in guild, left or not.
func putXP(t *testing.T, pool *pgxpool.Pool, guild, user snowflake.ID, xp int64, left bool) {
	t.Helper()
	exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp, left_at) VALUES ($1, $2, $3, CASE WHEN $4 THEN now() END)`,
		db.ID64(guild), db.ID64(user), xp, left)
}

// isFull reports whether s is a full sync.
func isFull(s pgSync) bool { return s.from == nil }

// TestLevelsCum: the SQL curve the full-sync statements compare against is Cum at every level,
// and NULL (no reward) for NULL.
func TestLevelsCum(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	rows, err := pool.Query(t.Context(), `SELECT l, levels_cum(l) FROM generate_series(0, $1) AS l`, MaxLevel)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (int64, error) {
		var l int32
		var c int64
		if serr := r.Scan(&l, &c); serr != nil {
			return 0, serr
		}
		if c != Cum(int(l)) {
			t.Errorf("levels_cum(%d) = %d, want %d", l, c, Cum(int(l)))
		}
		return c, nil
	})
	if err != nil || len(got) != MaxLevel+1 {
		t.Fatalf("%d rows, %v", len(got), err)
	}
	var null *int64
	if err := pool.QueryRow(t.Context(), `SELECT levels_cum(NULL)`).Scan(&null); err != nil || null != nil {
		t.Errorf("levels_cum(NULL) = %v, %v; want NULL", null, err)
	}
}

// TestFlushQueuesLevelUps: a written batch queues a level-up sync for each member who crossed a
// rewarded level, from their level before it, and none for a level-up crossing no reward; a merge
// keeps the lower from_level, a full sync winning, makes the row due and bumps gen; other guilds'
// rewards don't count.
func TestFlushQueuesLevelUps(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	addReward(t, pool, g, rLow, 5)
	addReward(t, pool, g, rMid, 10)
	addReward(t, pool, otherGuild, rTop, 2)
	putXP(t, pool, g, member1, Cum(5)-10, false) // level 4
	putXP(t, pool, g, member2, Cum(1), false)    // level 1, to 2: no reward
	putXP(t, pool, g, member3, Cum(9), false)    // level 9, a level-up from 7 already queued
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, from_level, next_at, attempts, gen)
		VALUES ($1, $2, 7, now() + interval '1 hour', 3, 5)`, db.ID64(g), db.ID64(member3))
	member4 := member3 + 1 // a full sync already queued
	putXP(t, pool, g, member4, Cum(10)-1, false)
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, from_level, next_at, attempts)
		VALUES ($1, $2, NULL, now() + interval '1 hour', 1)`, db.ID64(g), db.ID64(member4))
	f := pgFlush{pool: pool, guild: g}
	var ups []levelUp
	inTx(t, f, func(ctx context.Context, tx flushTx) error {
		if _, err := tx.lockSeq(ctx); err != nil {
			return err
		}
		var err error
		ups, err = writeBatch(ctx, tx, &batch{n: 1, rows: []row{
			{user: member1, xp: 10},
			{user: member2, xp: int32(Cum(2) - Cum(1))},
			{user: member3, xp: int32(Cum(12) - Cum(9))},
			{user: member4, xp: 1},
		}})
		return err
	})
	if len(ups) != 4 {
		t.Errorf("level-ups = %+v, want all four members", ups)
	}
	if s, ok := storedSync(t, pool, g, member1); !ok || isFull(s) || *s.from != 4 || s.gen != 0 {
		t.Errorf("member 1 = %+v, %v; want a level-up from 4", s, ok)
	}
	if _, ok := storedSync(t, pool, g, member2); ok {
		t.Error("member 2 queued, want none: no reward crossed")
	}
	if s, ok := storedSync(t, pool, g, member3); !ok || isFull(s) || *s.from != 7 || s.gen != 6 || s.attempts != 0 ||
		s.nextAt.After(time.Now().Add(time.Minute)) {
		t.Errorf("member 3 = %+v, %v; want from 7 kept, gen 6, due now, attempts reset", s, ok)
	}
	if s, ok := storedSync(t, pool, g, member4); !ok || !isFull(s) || s.gen != 1 || s.attempts != 0 {
		t.Errorf("member 4 = %+v, %v; want still full, gen 1, attempts reset", s, ok)
	}
	if n := syncCount(t, pool, otherGuild); n != 0 {
		t.Errorf("%d syncs in the other guild, want 0", n)
	}
}

// TestRoleSyncQueries: dueSyncs reads due rows not queued, the longest due first, up to the limit,
// of its guild only; syncState reads the rewards and the stored XP (0 without a row); deleteSync
// and backOff apply only under the gen read.
func TestRoleSyncQueries(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	r := pgRoles{pool: pool, guild: g}
	ctx := t.Context()
	for i, u := range []snowflake.ID{member1, member2, member3} {
		exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, from_level, next_at, attempts, gen)
			VALUES ($1, $2, $3, now() - make_interval(mins => $4), $5, $6)`, db.ID64(g), db.ID64(u), i, 3-i, i, 10+i)
	}
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, from_level, next_at, attempts)
		VALUES ($1, $2, NULL, now() + interval '1 hour', 0)`, db.ID64(g), db.ID64(member3+1))
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, from_level, next_at, attempts)
		VALUES ($1, $2, NULL, now() - interval '1 hour', 0)`, db.ID64(otherGuild), db.ID64(member1))
	due, err := r.dueSyncs(ctx, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []syncRow{{user: member1, from: 0, gen: 10}, {user: member2, from: 1, attempts: 1, gen: 11}, {user: member3, from: 2, attempts: 2, gen: 12}}
	if !slices.Equal(due, want) {
		t.Errorf("due = %+v, want %+v", due, want)
	}
	if due, err := r.dueSyncs(ctx, []snowflake.ID{member1}, 1); err != nil || len(due) != 1 || due[0].user != member2 {
		t.Errorf("due leaving out member 1, limit 1 = %+v, %v; want member 2", due, err)
	}
	addReward(t, pool, g, rMid, 10)
	addReward(t, pool, g, rLow, 5)
	putXP(t, pool, g, member1, 1234, false)
	if xp, rw, err := r.syncState(ctx, member1); err != nil || xp != 1234 || !slices.Equal(rw, []reward{{rLow, 5}, {rMid, 10}}) {
		t.Errorf("syncState = %d, %v, %v; want 1234 and the rewards by level", xp, rw, err)
	}
	if xp, rw, err := r.syncState(ctx, member2); err != nil || xp != 0 || len(rw) != 2 {
		t.Errorf("syncState without a row = %d, %v, %v; want 0 XP", xp, rw, err)
	}
	if rw, err := r.rewards(ctx); err != nil || len(rw) != 2 || rw[0].level != 5 {
		t.Errorf("rewards = %v, %v", rw, err)
	}
	if ok, err := r.deleteSync(ctx, member1, 9); err != nil || ok {
		t.Errorf("delete under a stale gen = %v, %v; want nothing deleted", ok, err)
	}
	if ok, err := r.deleteSync(ctx, member1, 10); err != nil || !ok {
		t.Errorf("delete = %v, %v", ok, err)
	}
	if _, ok := storedSync(t, pool, g, member1); ok {
		t.Error("member 1's row left")
	}
	if ok, err := r.backOff(ctx, member2, 10, time.Minute); err != nil || ok {
		t.Errorf("back-off under a stale gen = %v, %v; want nothing", ok, err)
	}
	before := time.Now()
	if ok, err := r.backOff(ctx, member2, 11, 2*time.Minute); err != nil || !ok {
		t.Errorf("back-off = %v, %v", ok, err)
	}
	s, _ := storedSync(t, pool, g, member2)
	if s.attempts != 2 || s.gen != 11 || s.nextAt.Before(before.Add(2*time.Minute-time.Second)) ||
		s.nextAt.After(time.Now().Add(2*time.Minute+time.Second)) {
		t.Errorf("backed off = %+v, want 2 attempts, due in 2 minutes", s)
	}
	if due, err := r.dueSyncs(ctx, nil, 10); err != nil || len(due) != 1 || due[0].user != member3 {
		t.Errorf("due after = %+v, %v; want member 3 alone", due, err)
	}
}

// TestClearSyncs: clearSyncs deletes the guild's rows, backed off or due, but those of the members
// queued, and no other guild's.
func TestClearSyncs(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	r := pgRoles{pool: pool, guild: g}
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, next_at, attempts) VALUES
		($1, $3, now(), 0), ($1, $4, now(), 0), ($1, $5, now() + interval '1 hour', 3), ($2, $4, now(), 0)`,
		db.ID64(g), db.ID64(otherGuild), db.ID64(member1), db.ID64(member2), db.ID64(member3))
	if n, err := r.clearSyncs(t.Context(), []snowflake.ID{member1}); err != nil || n != 2 {
		t.Errorf("cleared %d, %v; want members 2 and 3", n, err)
	}
	if _, ok := storedSync(t, pool, g, member1); !ok || syncCount(t, pool, g) != 1 || syncCount(t, pool, otherGuild) != 1 {
		t.Errorf("left %d here, member 1 %v, %d in the other guild; want member 1 and the other's", syncCount(t, pool, g), ok, syncCount(t, pool, otherGuild))
	}
	if n, err := r.clearSyncs(t.Context(), nil); err != nil || n != 1 {
		t.Errorf("cleared %d, %v with nothing queued; want member 1", n, err)
	}
}

// TestRejoinQueues: a join clears left_at and queues a full sync only when the member's XP reaches
// the lowest rewarded level, whether or not the row read as left; none without a row or without
// rewards; a level-up queued already becomes full.
func TestRejoinQueues(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	p := pgMembers{pool: pool, guild: g}
	ctx := t.Context()
	putXP(t, pool, g, member1, Cum(5), true)
	if queued, err := p.rejoin(ctx, member1); err != nil || queued {
		t.Errorf("rejoin without rewards = %v, %v; want nothing queued", queued, err)
	}
	if at, _ := leftAt(t, pool, g, member1); at != nil {
		t.Errorf("left_at = %v, want cleared", at)
	}
	addReward(t, pool, g, rMid, 10)
	addReward(t, pool, g, rLow, 5)
	exec(t, pool, `UPDATE xp SET left_at = now() WHERE user_id = $1`, db.ID64(member1))
	putXP(t, pool, g, member2, Cum(5)-1, true)
	putXP(t, pool, g, member3, Cum(5), false) // never marked left: the leave was missed
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, from_level, next_at, attempts)
		VALUES ($1, $2, 4, now(), 0)`, db.ID64(g), db.ID64(member3))
	for _, c := range []struct {
		user   snowflake.ID
		queued bool
	}{{member1, true}, {member2, false}, {member3, true}, {member3 + 1, false}} {
		if queued, err := p.rejoin(ctx, c.user); err != nil || queued != c.queued {
			t.Errorf("rejoin of %d = %v, %v; want %v", c.user, queued, err, c.queued)
		}
		if at, _ := leftAt(t, pool, g, c.user); at != nil {
			t.Errorf("left_at of %d = %v, want cleared", c.user, at)
		}
	}
	if s, ok := storedSync(t, pool, g, member1); !ok || !isFull(s) {
		t.Errorf("member 1 = %+v, %v; want a full sync", s, ok)
	}
	if s, ok := storedSync(t, pool, g, member3); !ok || !isFull(s) || s.gen != 1 {
		t.Errorf("member 3 = %+v, %v; want the level-up merged into a full sync", s, ok)
	}
	if n := syncCount(t, pool, g); n != 2 {
		t.Errorf("%d syncs, want 2", n)
	}
}

// TestMarkBackQueues: reconcile clearing left_at queues a full sync for each row it cleared whose
// XP reaches the lowest rewarded level; rows in the server already are neither cleared nor queued.
func TestMarkBackQueues(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	p := pgMembers{pool: pool, guild: g}
	addReward(t, pool, g, rLow, 5)
	putXP(t, pool, g, member1, Cum(5), true)
	putXP(t, pool, g, member2, Cum(5)-1, true)
	putXP(t, pool, g, member3, Cum(20), false)
	cleared, queued, err := p.markBack(t.Context(), []snowflake.ID{member1, member2, member3, member3 + 1})
	if err != nil || cleared != 2 || queued != 1 {
		t.Errorf("markBack = %d, %d, %v; want 2 cleared, 1 queued", cleared, queued, err)
	}
	if s, ok := storedSync(t, pool, g, member1); !ok || !isFull(s) {
		t.Errorf("member 1 = %+v, %v; want a full sync", s, ok)
	}
	if n := syncCount(t, pool, g); n != 1 {
		t.Errorf("%d syncs, want member 1's alone", n)
	}
}

// TestReconcileQueuesSync: a reconcile run that finds a member back in the cache queues their
// full sync and wakes rolesync; so does a join.
func TestReconcileQueuesSync(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	addReward(t, pool, g, rLow, 5)
	putXP(t, pool, g, member1, Cum(5), true)
	h := pgModule(t, pool, g, newClock())
	cacheMembers(h, 1, member1)
	if h.m.reconcile(t.Context()) {
		t.Fatal("reconcile skipped")
	}
	if s, ok := storedSync(t, pool, g, member1); !ok || !isFull(s) {
		t.Errorf("sync = %+v, %v; want a full sync", s, ok)
	}
	select {
	case <-h.m.syncWake:
	default:
		t.Error("rolesync not woken by reconcile")
	}
	putXP(t, pool, g, member2, Cum(5), true)
	if err := h.m.onJoin(t.Context(), discordtest.MemberJoin(h.client, g, discord.Member{User: discord.User{ID: member2}})); err != nil {
		t.Fatal(err)
	}
	if s, ok := storedSync(t, pool, g, member2); !ok || !isFull(s) {
		t.Errorf("sync after the join = %+v, %v; want a full sync", s, ok)
	}
	select {
	case <-h.m.syncWake:
	default:
		t.Error("rolesync not woken by the join")
	}
}

// TestResync: `levels resync` queues a full sync for every member in the server whose XP reaches
// the lowest reward, across pages, merging into rows already there; with a member, that member
// alone whatever their XP; nothing without rewards.
func TestResync(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	ctx := t.Context()
	putXP(t, pool, g, member1, Cum(30), false)
	if n, err := Resync(ctx, pool, g, 0); err != nil || n != 0 {
		t.Errorf("resync without rewards = %d, %v; want 0", n, err)
	}
	addReward(t, pool, g, rMid, 10)
	addReward(t, pool, g, rLow, 5)
	const many = resyncPage*2 + 500
	exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp) SELECT $1, $2::bigint + n, $3 FROM generate_series(1, $4) AS n`,
		db.ID64(g), db.ID64(member3), Cum(5), many)
	putXP(t, pool, g, member2, Cum(5)-1, false) // below the lowest reward
	putXP(t, pool, g, member2+1, Cum(30), true) // left
	putXP(t, pool, otherGuild, member1, Cum(30), false)
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, from_level, next_at, attempts, gen)
		VALUES ($1, $2, 3, now() + interval '1 hour', 2, 4)`, db.ID64(g), db.ID64(member1))
	n, err := Resync(ctx, pool, g, 0)
	if err != nil || n != many+1 {
		t.Fatalf("resync = %d, %v; want %d", n, err, many+1)
	}
	if c := syncCount(t, pool, g); c != many+1 {
		t.Errorf("%d syncs, want %d", c, many+1)
	}
	if s, ok := storedSync(t, pool, g, member1); !ok || !isFull(s) || s.gen != 5 || s.attempts != 0 || s.nextAt.After(time.Now()) {
		t.Errorf("member 1 = %+v, %v; want merged into a full sync, due now", s, ok)
	}
	for _, u := range []snowflake.ID{member2, member2 + 1} {
		if _, ok := storedSync(t, pool, g, u); ok {
			t.Errorf("member %d queued, want not", u)
		}
	}
	if c := syncCount(t, pool, otherGuild); c != 0 {
		t.Errorf("%d syncs in the other guild, want 0", c)
	}
	if n, err := Resync(ctx, pool, g, member2); err != nil || n != 1 {
		t.Errorf("resync of one member = %d, %v; want 1", n, err)
	}
	if s, ok := storedSync(t, pool, g, member2); !ok || !isFull(s) {
		t.Errorf("member 2 = %+v, %v; want a full sync", s, ok)
	}
}

// TestSyncAgainstPostgres: an item runs end to end on Postgres: rolesync reads the row, the cached
// member gets level 5's role and the row is deleted under its gen.
func TestSyncAgainstPostgres(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	addReward(t, pool, g, rLow, 5)
	putXP(t, pool, g, member1, Cum(6), false)
	exec(t, pool, `INSERT INTO level_role_syncs (guild_id, user_id, from_level, next_at, attempts, gen)
		VALUES ($1, $2, 4, now(), 0, 3)`, db.ID64(g), db.ID64(member1))
	h := pgModule(t, pool, g, newClock())
	h.set.update(func(s *Settings) { s.RewardRoles = true })
	cacheRoles(h)
	h.cacheMember(member1)
	due, err := h.m.roles.dueSyncs(t.Context(), nil, syncBatch)
	if err != nil || len(due) != 1 || due[0].gen != 3 || due[0].from != 4 || due[0].full {
		t.Fatalf("due = %+v, %v", due, err)
	}
	if !h.m.runSync(t.Context(), &due[0]) {
		t.Error("runSync = false, want the row deleted")
	}
	if _, ok := storedSync(t, pool, g, member1); ok {
		t.Error("row left, want deleted")
	}
	if got := roleCalls(h.rest)[member1]; !slices.Equal(got, []string{plus(rLow)}) {
		t.Errorf("calls = %v, want level 5's role", got)
	}
}
