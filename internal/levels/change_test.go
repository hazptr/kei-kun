package levels

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// award1 is what every message earns in the change tests, whatever the cooldown.
const award1 = 20

// changeHarness is pgModule, every message earning award1.
func changeHarness(t *testing.T, pool *pgxpool.Pool) *harness {
	t.Helper()
	h := pgModule(t, pool, discordtest.GuildID, newClock())
	h.set.update(func(s *Settings) { s.XPMin, s.XPMax, s.Cooldown = award1, award1, 0 })
	return h
}

// edit is a change of user's XP by staffUser, under a request of its own.
func edit(user snowflake.ID, op XPOp, amount int64) *xpEdit {
	return &xpEdit{
		user: user, actor: staffUser, inServer: true, op: op, amount: amount, reason: "because", via: XPViaCommand,
		request: rand.Text(),
	}
}

// change makes e, which must work.
func (h *harness) change(t *testing.T, e *xpEdit) xpEdited {
	t.Helper()
	got, err := h.m.changeXP(t.Context(), e)
	if err != nil {
		t.Fatalf("%s %d: %v", e.op, e.amount, err)
	}
	return got
}

func xpOf(t *testing.T, pool *pgxpool.Pool, user snowflake.ID) int64 {
	t.Helper()
	r, _ := storedXP(t, pool, discordtest.GuildID, user)
	return r.xp
}

// flakyFlush is flushDB whose transactions go through before, which may fail them, and after, which
// may lose the answer of one that landed.
type flakyFlush struct {
	flushDB
	before, after func() error
}

func (f *flakyFlush) inTx(ctx context.Context, fn func(tx flushTx) error) error {
	if f.before != nil {
		if err := f.before(); err != nil {
			return err
		}
	}
	if err := f.flushDB.inTx(ctx, fn); err != nil {
		return err
	}
	if f.after != nil {
		return f.after()
	}
	return nil
}

// flakyChanges is changeDB whose n first calls fail, before the change or after it landed.
type flakyChanges struct {
	changeDB
	n     int
	lands bool
	calls int
}

func (f *flakyChanges) applyXP(ctx context.Context, e *xpEdit) (xpEdited, error) {
	f.calls++
	if f.calls > f.n {
		return f.changeDB.applyXP(ctx, e)
	}
	if f.lands {
		if _, err := f.changeDB.applyXP(ctx, e); err != nil {
			return xpEdited{}, err
		}
	}
	return xpEdited{}, errDown
}

// TestChangeOps: what each change makes of 500 XP: added, taken, set, held within 0 and the cap; the
// row's messages and the record: who, when, why, from what to what.
func TestChangeOps(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	for i, c := range []struct {
		op     XPOp
		amount int64
		want   int64
	}{
		{XPSet, 0, 0},
		{XPSet, 1234, 1234},
		{XPSet, MaxXP, MaxXP},
		{XPAdd, 1, 501},
		{XPAdd, MaxXP, MaxXP},
		{XPRemove, 500, 0},
		{XPRemove, 200, 300},
		{XPRemove, MaxXP, 0},
	} {
		user := snowflake.ID(1<<50 + i)
		exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp, messages) VALUES ($1, $2, 500, 7)`, db.ID64(discordtest.GuildID), db.ID64(user))
		e := edit(user, c.op, c.amount)
		e.reason = "for " + string(c.op)
		if got := h.change(t, e); got.old != 500 || got.new != c.want || got.created || got.again {
			t.Errorf("%s %d = %+v, want 500 to %d", c.op, c.amount, got, c.want)
		}
		if r, _ := storedXP(t, pool, discordtest.GuildID, user); r.xp != c.want || r.messages != 7 || r.last != nil {
			t.Errorf("%s %d: row %+v, want %d XP, 7 messages", c.op, c.amount, r, c.want)
		}
		var (
			actor, before, after int64
			via, reason          string
			age                  float64
		)
		if err := pool.QueryRow(t.Context(), `SELECT actor_id, via, old_xp, new_xp, reason, extract(epoch FROM now() - at)::float8
			FROM xp_changes WHERE user_id = $1`, db.ID64(user)).Scan(&actor, &via, &before, &after, &reason, &age); err != nil {
			t.Fatal(err)
		}
		if actor != db.ID64(staffUser) || via != "command" || before != 500 || after != c.want || reason != e.reason || age < 0 || age > 60 {
			t.Errorf("%s: recorded actor %d, %s, %d to %d, %q, %v s ago", c.op, actor, via, before, after, reason, age)
		}
	}
	// No row yet.
	if got := h.change(t, edit(member1, XPAdd, 40)); got.old != 0 || got.new != 40 || !got.created {
		t.Errorf("first XP = %+v", got)
	}
	// Nothing to change is refused and not recorded.
	n := len(importChanges(t, pool, discordtest.GuildID))
	for _, e := range []*xpEdit{edit(member1, XPSet, 40), edit(member2, XPRemove, 5), edit(member2, XPSet, 0)} {
		if _, err := h.m.changeXP(t.Context(), e); !errors.Is(err, errXPSame) {
			t.Errorf("%s %d: %v, want errXPSame", e.op, e.amount, err)
		}
	}
	if got := len(importChanges(t, pool, discordtest.GuildID)); got != n {
		t.Errorf("%d records after refusals, want %d", got, n)
	}
	if _, ok := storedXP(t, pool, discordtest.GuildID, member2); ok {
		t.Error("a refused change made a row")
	}
}

// TestChangeCountsUnsaved: a change works on the XP still in memory too, whether in the buffer or in
// a batch kept after a failed or an unanswered save: a set is exact, a removal takes from the whole,
// and the next save adds nothing twice.
func TestChangeCountsUnsaved(t *testing.T) {
	t.Parallel()
	for _, kept := range []struct {
		name string
		fail func(f *flakyFlush)
	}{
		{"buffer", nil},
		{"failed batch", func(f *flakyFlush) { f.before = failOnce() }},
		{"landed batch without an answer", func(f *flakyFlush) { f.after = failOnce() }},
	} {
		for _, c := range []struct {
			op     XPOp
			amount int64
			want   int64 // from 100 stored and 40 unsaved
		}{{XPSet, 500, 500}, {XPAdd, 10, 150}, {XPRemove, 120, 20}, {XPRemove, 135, 5}} {
			t.Run(fmt.Sprintf("%s, %s %d", kept.name, c.op, c.amount), func(t *testing.T) {
				t.Parallel()
				pool := testdb.Pool(t)
				h := changeHarness(t, pool)
				putXP(t, pool, discordtest.GuildID, member1, 100, false)
				if err := h.m.flush(t.Context()); err != nil {
					t.Fatal(err)
				}
				h.say(t, member1, chanA)
				if kept.fail != nil {
					h.m.seqLoaded, h.m.seq = true, 0
					exec(t, pool, `INSERT INTO levels_flush (guild_id, seq) VALUES ($1, 0) ON CONFLICT DO NOTHING`, db.ID64(discordtest.GuildID))
					f := &flakyFlush{flushDB: h.m.db}
					kept.fail(f)
					h.m.db = f
					if err := h.m.flush(t.Context()); err != nil {
						t.Fatal(err)
					}
					if h.m.kept == nil {
						t.Fatal("no batch kept")
					}
				}
				h.say(t, member1, chanA)
				got := h.change(t, edit(member1, c.op, c.amount))
				if got.old != 140 || got.new != c.want {
					t.Errorf("change = %+v, want 140 to %d", got, c.want)
				}
				h.say(t, member1, chanA) // earned after the change: on top
				if err := h.m.flush(t.Context()); err != nil {
					t.Fatal(err)
				}
				if xp := xpOf(t, pool, member1); xp != c.want+award1 {
					t.Errorf("XP %d after the next save, want %d", xp, c.want+award1)
				}
			})
		}
	}
}

// failOnce fails its first call.
func failOnce() func() error {
	done := false
	return func() error {
		if done {
			return nil
		}
		done = true
		return errDown
	}
}

// TestChangeWaitsForSave: a change that comes while a batch is on its way to the database waits for
// it: a set isn't followed by that batch.
func TestChangeWaitsForSave(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	taken, let := make(chan struct{}), make(chan struct{})
	first := sync.OnceFunc(func() {
		close(taken)
		<-let
	})
	h.m.db = &flakyFlush{flushDB: h.m.db, before: func() error { first(); return nil }}
	h.say(t, member1, chanA)
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := h.m.flush(t.Context()); err != nil {
			t.Error(err)
		}
	})
	<-taken
	done := make(chan struct{})
	wg.Go(func() {
		defer close(done)
		if _, err := h.m.changeXP(t.Context(), edit(member1, XPSet, 1000)); err != nil {
			t.Error(err)
		}
	})
	select {
	case <-done:
		t.Error("the change didn't wait for the batch")
	case <-time.After(200 * time.Millisecond):
	}
	close(let)
	wg.Wait()
	if xp := xpOf(t, pool, member1); xp != 1000 {
		t.Errorf("XP %d, want the 1000 set", xp)
	}
}

// TestChangeRace: members chatting, saves (some failing, some landing without an answer), and two
// moderators in each of two processes adding and removing at once: every award and every change
// counts exactly once, and each record starts where the one before ended or after XP was earned.
func TestChangeRace(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	const start, says, edits = 1_000_000, 150, 12
	users := []snowflake.ID{member1, member2}
	for _, u := range users {
		putXP(t, pool, discordtest.GuildID, u, start, false)
	}
	h, other := changeHarness(t, pool), changeHarness(t, pool)
	var flushes atomic.Int64
	h.m.db = &flakyFlush{
		flushDB: h.m.db,
		before: func() error {
			if flushes.Add(1)%7 == 0 {
				return errDown
			}
			return nil
		},
		after: func() error {
			if flushes.Load()%5 == 0 {
				return errDown
			}
			return nil
		},
	}
	var net [2]atomic.Int64
	var wg sync.WaitGroup
	for i, u := range users {
		wg.Go(func() {
			for range says {
				h.say(t, u, chanA)
			}
		})
		for _, m := range []*harness{h, h, other, other} {
			wg.Go(func() {
				for n := range edits {
					e, by := edit(u, XPAdd, 7), int64(7)
					if n%2 == 1 {
						e, by = edit(u, XPRemove, 3), -3
					}
					switch _, err := m.m.changeXP(t.Context(), e); {
					case err == nil:
						net[i].Add(by)
					case !errors.Is(err, errXPUnsaved): // the save before it failed: nothing changed
						t.Error(err)
					}
				}
			})
		}
	}
	stop := make(chan struct{})
	var saver sync.WaitGroup
	saver.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				_ = h.m.flush(t.Context())
			}
		}
	})
	wg.Wait()
	close(stop)
	saver.Wait()
	h.m.db = pgFlush{pool: pool, guild: discordtest.GuildID}
	if err := h.m.flush(t.Context()); err != nil || h.m.kept != nil {
		t.Fatalf("last save: %v, kept %v", err, h.m.kept)
	}
	for i, u := range users {
		if xp, want := xpOf(t, pool, u), start+int64(says*award1)+net[i].Load(); xp != want {
			t.Errorf("member %d: %d XP, want %d", i+1, xp, want)
		}
		last := int64(start)
		for _, c := range importChanges(t, pool, discordtest.GuildID) {
			if c.user != u {
				continue
			}
			if c.old < last || (c.old-last)%award1 != 0 {
				t.Fatalf("member %d: a change from %d after one to %d", i+1, c.old, last)
			}
			last = c.new
		}
	}
}

// TestChangeFirstRow: two moderators in two processes give a member without a row XP at once: the
// second waits for the first and adds to it.
func TestChangeFirstRow(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	exec(t, pool, `INSERT INTO levels_flush (guild_id, seq) VALUES ($1, 0)`, db.ID64(discordtest.GuildID))
	h := changeHarness(t, pool)
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tx, err := conn.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	first := pgChanges{guild: discordtest.GuildID}
	if got, aerr := first.applyIn(t.Context(), tx, edit(member1, XPAdd, 100)); aerr != nil || !got.created {
		t.Fatalf("first: %+v, %v", got, aerr)
	}
	done := make(chan error, 1)
	go func() {
		_, cerr := h.m.changeXP(t.Context(), edit(member1, XPAdd, 11))
		done <- cerr
	}()
	waitBlockedBy(t, pool, int32(conn.Conn().PgConn().PID()), done)
	if cerr := tx.Commit(t.Context()); cerr != nil {
		t.Fatal(cerr)
	}
	if cerr := <-done; cerr != nil {
		t.Fatal(cerr)
	}
	if xp := xpOf(t, pool, member1); xp != 111 {
		t.Errorf("XP %d, want 111", xp)
	}
}

// TestChangeStale: of two sets made on the same view of a member one is refused; adding needs no
// view.
func TestChangeStale(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	none := int64(0)
	var wg sync.WaitGroup
	var made, stale atomic.Int64
	for i := range 6 {
		wg.Go(func() {
			e := edit(member1, XPSet, int64(100+i))
			e.base = &none
			switch _, err := h.m.changeXP(t.Context(), e); {
			case err == nil:
				made.Add(1)
			case errors.Is(err, errXPStale):
				stale.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if made.Load() != 1 || stale.Load() != 5 {
		t.Fatalf("%d made, %d stale; want 1 and 5", made.Load(), stale.Load())
	}
	h.change(t, edit(member1, XPAdd, 5))
	var latest int64
	if err := pool.QueryRow(t.Context(), `SELECT max(id) FROM xp_changes`).Scan(&latest); err != nil {
		t.Fatal(err)
	}
	e := edit(member1, XPSet, 9)
	e.base = &latest
	h.change(t, e)
	// Another member's changes don't make a view stale.
	e = edit(member2, XPSet, 9)
	e.base = &none
	h.change(t, e)
}

// TestChangeLostAnswer: a change whose commit got no answer is made once, posted once and answered as
// made; one that failed before it is made by the second try; when both tries fail the error is none
// of the refusals.
func TestChangeLostAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		flaky flakyChanges
		want  int64
		lost  bool
	}{
		{"landed", flakyChanges{n: 1, lands: true}, 130, false},
		{"failed", flakyChanges{n: 1}, 130, false},
		{"both failed", flakyChanges{n: 2}, 100, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			h := changeHarness(t, pool)
			putXP(t, pool, discordtest.GuildID, member1, 100, false)
			c.flaky.changeDB = h.m.changes
			h.m.changes = &c.flaky
			got, err := h.m.changeXP(t.Context(), edit(member1, XPAdd, 30))
			posts, records := len(h.posts.all()), len(importChanges(t, pool, discordtest.GuildID))
			if c.lost {
				if err == nil || errors.Is(err, errXPUnsaved) || errors.Is(err, errXPSame) || posts != 0 {
					t.Errorf("err %v, %d posts", err, posts)
				}
			} else if err != nil || got.old != 100 || got.new != 130 || got.again || posts != 1 || records != 1 {
				t.Errorf("%+v, %v, %d posts, %d records; want 100 to 130, one of each", got, err, posts, records)
			}
			if xp := xpOf(t, pool, member1); xp != c.want {
				t.Errorf("XP %d, want %d", xp, c.want)
			}
		})
	}
}

// TestChangeRepeated: the same request sent several times at once is made and posted once, and
// answered alike; the same request for another change is refused, and another actor's is their own.
func TestChangeRepeated(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	e := *edit(member1, XPAdd, 30)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			own := e
			if got, err := h.m.changeXP(t.Context(), &own); err != nil || got.old != 0 || got.new != 30 {
				t.Errorf("%+v, %v; want 0 to 30", got, err)
			}
		})
	}
	wg.Wait()
	if xp, n, posts := xpOf(t, pool, member1), len(importChanges(t, pool, discordtest.GuildID)), len(h.posts.all()); xp != 30 || n != 1 || posts != 1 {
		t.Errorf("%d XP, %d records, %d posts; want 30, 1, 1", xp, n, posts)
	}
	for name, change := range map[string]func(e *xpEdit){
		"member": func(e *xpEdit) { e.user = member2 },
		"amount": func(e *xpEdit) { e.amount = 31 },
		"op":     func(e *xpEdit) { e.op = XPRemove },
		"reason": func(e *xpEdit) { e.reason = "other" },
	} {
		own := e
		change(&own)
		if _, err := h.m.changeXP(t.Context(), &own); !errors.Is(err, errXPReused) {
			t.Errorf("another %s: %v, want errXPReused", name, err)
		}
	}
	own := e
	own.actor = owner
	if got := h.change(t, &own); got.old != 30 || got.new != 60 {
		t.Errorf("another moderator's = %+v", got)
	}
}

// TestChangeDatabaseDown: when the unsaved XP can't be written nothing changes, and what was earned
// is kept.
func TestChangeDatabaseDown(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	putXP(t, pool, discordtest.GuildID, member1, 100, false)
	h.say(t, member1, chanA)
	h.m.db = &flakyFlush{flushDB: h.m.db, before: failOnce()}
	if _, err := h.m.changeXP(t.Context(), edit(member1, XPSet, 5)); !errors.Is(err, errXPUnsaved) {
		t.Fatalf("err %v, want errXPUnsaved", err)
	}
	if n := len(importChanges(t, pool, discordtest.GuildID)); n != 0 || xpOf(t, pool, member1) != 100 || len(h.posts.all()) != 0 {
		t.Errorf("%d records, %d XP; want nothing changed", n, xpOf(t, pool, member1))
	}
	if err := h.m.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if xp := xpOf(t, pool, member1); xp != 100+award1 {
		t.Errorf("XP %d, want %d", xp, 100+award1)
	}
}

// TestChangeOutlivesRequest: a request that ended halfway doesn't leave the change undone.
func TestChangeOutlivesRequest(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.m.changeXP(ctx, edit(member1, XPSet, 5)); err != nil || xpOf(t, pool, member1) != 5 {
		t.Errorf("err %v, XP %d", err, xpOf(t, pool, member1))
	}
}

// TestChangeSync: a level going up or down queues a full role sync, over a level-up sync waiting and
// past one running (gen moves on); the same level queues none, nor does a change of someone not in
// the server.
func TestChangeSync(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	for i, c := range []struct {
		name string
		to   int64
		in   bool
		want bool
	}{
		{"up", Cum(11), true, true},
		{"down", Cum(9), true, true},
		{"to nothing", 0, true, true},
		{"same level", Cum(10) + 6, true, false},
		{"down, left", Cum(2), false, false},
	} {
		user := snowflake.ID(1<<50 + i)
		putXP(t, pool, discordtest.GuildID, user, Cum(10)+5, !c.in)
		e := edit(user, XPSet, c.to)
		e.inServer = c.in
		h.change(t, e)
		if s, ok := storedSync(t, pool, discordtest.GuildID, user); ok != c.want || (ok && !isFull(s)) {
			t.Errorf("%s: sync %+v (%v), want full %v", c.name, s, ok, c.want)
		}
	}
	user := snowflake.ID(1 << 50)
	exec(t, pool, `UPDATE level_role_syncs SET from_level = 3, gen = 8, next_at = now() + interval '1 hour', attempts = 4 WHERE user_id = $1`, db.ID64(user))
	h.change(t, edit(user, XPSet, 0))
	if s, _ := storedSync(t, pool, discordtest.GuildID, user); !isFull(s) || s.gen != 9 || s.attempts != 0 || s.nextAt.After(time.Now()) {
		t.Errorf("merged %+v, want full, gen 9, due now", s)
	}
	select {
	case <-h.m.syncWake:
	default:
		t.Error("rolesync not woken")
	}
}

// memChanges is changeDB over a fakeDB, for a test in a synctest bubble: the change and its sync.
type memChanges struct{ db *fakeDB }

func (f memChanges) applyXP(_ context.Context, e *xpEdit) (xpEdited, error) {
	f.db.mu.Lock()
	defer f.db.mu.Unlock()
	out := xpEdited{old: f.db.xp[e.user]}
	out.new = e.changed(out.old)
	f.db.xp[e.user] = out.new
	if Level(out.old) != Level(out.new) {
		f.db.mergeLocked(e.user, true, 0, 0)
	}
	return out, nil
}

func (f memChanges) memberChanges(context.Context, snowflake.ID, int) ([]XPChangeRow, error) {
	return nil, nil
}

// TestChangeRoles: the reward roles follow a level down, back up and to nothing, in both modes.
func TestChangeRoles(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		mode RewardMode
		held []snowflake.ID
		want [3][]string // at level 6, level 20 and no XP
	}{
		{RewardStack, []snowflake.ID{rLow, rLow2, rMid}, [3][]string{
			{"-" + rMid.String()},
			{"+" + rMid.String(), "+" + rTop.String()},
			{"-" + rLow.String(), "-" + rLow2.String(), "-" + rMid.String(), "-" + rTop.String()},
		}},
		{RewardReplace, []snowflake.ID{rMid}, [3][]string{
			{"+" + rLow.String(), "+" + rLow2.String(), "-" + rMid.String()},
			{"+" + rTop.String(), "-" + rLow.String(), "-" + rLow2.String()},
			{"-" + rTop.String()},
		}},
	} {
		t.Run(string(c.mode), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := roleSettings()
				s.RewardMode = c.mode
				h := newRoleHarness(t, s)
				h.m.changes = memChanges{h.db}
				h.db.setXP(member1, Cum(12))
				held := slices.Clone(c.held)
				for i, xp := range []int64{Cum(6), Cum(20), 0} {
					h.cacheMember(member1, held...)
					before := len(roleCalls(h.rest)[member1])
					h.change(t, edit(member1, XPSet, xp))
					h.syncNow(t)
					got := slices.Sorted(slices.Values(roleCalls(h.rest)[member1][before:]))
					if want := slices.Sorted(slices.Values(c.want[i])); !slices.Equal(got, want) {
						t.Errorf("at %d XP: %v, want %v", xp, got, want)
					}
					for _, call := range got {
						id := snowflake.MustParse(call[1:])
						if held = slices.DeleteFunc(held, func(h snowflake.ID) bool { return h == id }); call[0] == '+' {
							held = append(held, id)
						}
					}
				}
			})
		})
	}
}

// inServerRow reports whether user's row reads as in the server.
func inServerRow(t *testing.T, pool *pgxpool.Pool, user snowflake.ID) bool {
	t.Helper()
	r, ok := allXP(t, pool, discordtest.GuildID)[user]
	if !ok {
		t.Fatalf("member %d has no row", user)
	}
	return r[2] == 0
}

// TestChangeLeft: the XP of someone who left changes and they stay off the leaderboard, with a row or
// without one; a join or leave handled between their lookup and the row's creation wins over the
// lookup.
func TestChangeLeft(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	out := func(user snowflake.ID) *xpEdit {
		e := edit(user, XPAdd, 50)
		e.inServer, e.looked = false, h.m.mono()
		return e
	}
	putXP(t, pool, discordtest.GuildID, member1, 100, true)
	h.change(t, out(member1))
	h.change(t, out(member2))
	if inServerRow(t, pool, member1) || inServerRow(t, pool, member2) || xpOf(t, pool, member1) != 150 {
		t.Error("someone who left reads as in the server")
	}
	h.change(t, edit(member3, XPAdd, 50))
	if !inServerRow(t, pool, member3) {
		t.Error("a member reads as left")
	}

	// Joined since the lookup.
	e := out(member4)
	h.cacheMember(member4)
	if err := h.m.onJoin(t.Context(), &events.GuildMemberJoin{GenericGuildMember: &events.GenericGuildMember{
		GuildID: discordtest.GuildID, Member: discord.Member{User: discord.User{ID: member4}},
	}}); err != nil {
		t.Fatal(err)
	}
	h.change(t, e)
	if !inServerRow(t, pool, member4) {
		t.Error("a member who joined since the lookup reads as left")
	}
	// Left since the lookup.
	e = edit(member5, XPAdd, 50)
	e.looked = h.m.mono()
	if err := h.m.onLeave(t.Context(), &events.GuildMemberLeave{GuildID: discordtest.GuildID, User: discord.User{ID: member5}}); err != nil {
		t.Fatal(err)
	}
	h.change(t, e)
	if inServerRow(t, pool, member5) {
		t.Error("a member who left since the lookup reads as in the server")
	}
}

// TestChangeAnnounces: a change announces nothing, and doesn't make a later award announce the level
// it gave. The level-ups in the XP it saves first wait for the flush job, which announces them with
// its own: a message at the change would cost the job's its turn in the channel.
func TestChangeAnnounces(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	h.set.update(func(s *Settings) { s.Announce = AnnounceHere })
	h.m.EnterShadow() // counted, not queued
	flush := func() {
		t.Helper()
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	h.change(t, edit(member1, XPSet, Cum(10)))
	h.say(t, member1, chanA)
	flush()
	if n := h.m.wouldAnnounce.Load(); n != 0 {
		t.Errorf("%d announced after a change", n)
	}
	putXP(t, pool, discordtest.GuildID, member2, Cum(3)-1, false)
	putXP(t, pool, discordtest.GuildID, member3, Cum(3)-1, false)
	h.say(t, member2, chanA)
	h.change(t, edit(member1, XPAdd, 1))
	if n := h.m.wouldAnnounce.Load(); n != 0 {
		t.Errorf("%d announced by the change", n)
	}
	h.say(t, member3, chanA)
	flush()
	if n, dropped := h.m.wouldAnnounce.Load(), h.m.announceDropped.Load(); n != 2 || dropped != 0 {
		t.Errorf("%d announced, %d dropped; want members 2 and 3", n, dropped)
	}
	flush()
	if n, dropped := h.m.wouldAnnounce.Load(), h.m.announceDropped.Load(); n != 2 || dropped != 0 {
		t.Errorf("%d announced, %d dropped after another flush; want each once", n, dropped)
	}
}

// TestChangeRejoined: a member who left and rejoins between a change's lookup and the change gets
// their role sync: the join found them below the rewards, the change makes them reach one.
func TestChangeRejoined(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	addReward(t, pool, discordtest.GuildID, rLow, 5)
	putXP(t, pool, discordtest.GuildID, member1, 100, true)
	e := edit(member1, XPSet, Cum(10))
	e.inServer, e.looked = false, h.m.mono()
	h.cacheMember(member1)
	if err := h.m.onJoin(t.Context(), &events.GuildMemberJoin{GenericGuildMember: &events.GenericGuildMember{
		GuildID: discordtest.GuildID, Member: discord.Member{User: discord.User{ID: member1}},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := storedSync(t, pool, discordtest.GuildID, member1); ok {
		t.Fatal("the join queued a sync at 100 XP")
	}
	h.change(t, e)
	if s, ok := storedSync(t, pool, discordtest.GuildID, member1); !ok || !isFull(s) {
		t.Errorf("sync %+v (%v), want a full one", s, ok)
	}
}

// TestChangeUnclear: a change that landed though neither try got an answer is posted when it is asked
// for again, once; one that hadn't landed is made then and posted once too.
func TestChangeUnclear(t *testing.T) {
	t.Parallel()
	for _, lands := range []bool{true, false} {
		t.Run(fmt.Sprint("lands ", lands), func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			h := changeHarness(t, pool)
			h.m.changes = &flakyChanges{changeDB: h.m.changes, n: 2, lands: lands}
			e := edit(member1, XPAdd, 30)
			if _, err := h.m.changeXP(t.Context(), e); err == nil || len(h.posts.all()) != 0 {
				t.Fatalf("err %v, %d posts; want no answer and no post", err, len(h.posts.all()))
			}
			for range 2 {
				h.change(t, e)
				if xp, posts := xpOf(t, pool, member1), len(h.posts.all()); xp != 30 || posts != 1 {
					t.Errorf("XP %d, %d posts; want 30, one", xp, posts)
				}
			}
		})
	}
}

// TestChangePost: the mod-log post in the server's language, pinging nobody; none without a channel.
func TestChangePost(t *testing.T) {
	t.Parallel()
	e := edit(member1, XPSet, 5)
	e.reason = "too *much* @everyone"
	now := newClock().now()
	post := xpPost(i18ntest.Catalog(t).Printer().Text, e, xpEdited{old: 1500, new: 5}, now)
	if len(post.Embeds) != 1 || post.AllowedMentions == nil || len(post.AllowedMentions.Parse) != 0 {
		t.Fatalf("post %+v", post)
	}
	em := post.Embeds[0]
	var b strings.Builder
	for _, f := range em.Fields {
		fmt.Fprintf(&b, "%s: %s\n", f.Name, f.Value)
	}
	want := fmt.Sprintf("Member: <@%d> (`%d`)\nModerator: <@%d> (`%d`)\nXP: 1,500 → 5\nLevel: 5 → 0\nReason: too \\*much\\* @everyone\n",
		member1, member1, staffUser, staffUser)
	if em.Title != "XP changed" || b.String() != want || em.Footer != nil {
		t.Errorf("post %q\n%s\nwant\n%s", em.Title, b.String(), want)
	}
	e.via, e.reason = XPViaDashboard, strings.Repeat("*", MaxXPReason)
	em = xpPost(i18ntest.Pseudo(t).Text, e, xpEdited{old: 1500, new: 5}, now).Embeds[0]
	if em.Footer == nil || em.Title == "XP changed" || em.Fields[0].Name == "Member" {
		t.Errorf("pseudo-locale post %+v", em)
	}
	if n := len([]rune(em.Fields[4].Value)); n != maxEmbedField {
		t.Errorf("reason of %d characters, want it whole at %d", n, maxEmbedField)
	}
}

// TestXPRefusal: the amounts and reasons a change takes.
func TestXPRefusal(t *testing.T) {
	t.Parallel()
	if MaxXPAmount != MaxXP {
		t.Errorf("MaxXPAmount %d, want MaxXP", MaxXPAmount)
	}
	for _, c := range []struct {
		op     XPOp
		amount int64
		reason string
		field  string
	}{
		{XPSet, 0, "r", ""},
		{XPSet, MaxXP, "r", ""},
		{XPSet, -1, "r", "amount"},
		{XPSet, MaxXP + 1, "r", "amount"},
		{XPAdd, 0, "r", "amount"},
		{XPAdd, 1, "r", ""},
		{XPRemove, 0, "r", "amount"},
		{XPRemove, MaxXP, "r", ""},
		{XPRemove, MaxXP + 1, "r", "amount"},
		{XPAdd, 1, "", "reason"},
		{XPAdd, 1, strings.Repeat("é", MaxXPReason), ""},
		{XPAdd, 1, strings.Repeat("é", MaxXPReason+1), "reason"},
		{XPAdd, 1, "a\x00b", "reason"},
	} {
		if field, msg := xpRefusal(c.op, c.amount, c.reason); field != c.field || (msg.ID == "") != (field == "") {
			t.Errorf("%s %d %.10q: field %q, %q; want %q", c.op, c.amount, c.reason, field, msg.ID, c.field)
		}
	}
}

// TestDeleteMember: after Settle, a member's deleted rows aren't written back, whether their unsaved XP was
// in the buffer or in a batch kept after a failed save; another member's stay, and the next message
// counts from nothing.
func TestDeleteMember(t *testing.T) {
	t.Parallel()
	for name, fails := range map[string]bool{"buffer": false, "failed batch": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			h := changeHarness(t, pool)
			putXP(t, pool, discordtest.GuildID, member1, 100, false)
			h.say(t, member1, chanA)
			h.say(t, member2, chanA)
			if fails {
				h.m.db = &flakyFlush{flushDB: h.m.db, before: failOnce()}
				if err := h.m.flush(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.m.Settle(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := xpOf(t, pool, member1); got != 100+award1 {
				t.Errorf("settled at %d XP, want %d", got, 100+award1)
			}
			if err := DeleteMember(t.Context(), pool, member1); err != nil {
				t.Fatal(err)
			}
			if err := h.m.flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			if gone, other := xpOf(t, pool, member1), xpOf(t, pool, member2); gone != 0 || other != award1 {
				t.Errorf("after a flush %d and %d XP, want 0 and %d", gone, other, award1)
			}
			h.say(t, member1, chanA)
			if err := h.m.flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := xpOf(t, pool, member1); got != award1 {
				t.Errorf("the next message makes %d XP, want %d", got, award1)
			}
		})
	}
}

// TestSettleBusy: Settle fails while a save goes on for longer than it waits.
func TestSettleBusy(t *testing.T) {
	t.Parallel()
	h := changeHarness(t, testdb.Pool(t))
	if !h.m.acquire(t.Context()) {
		t.Fatal("not acquired")
	}
	defer h.m.release()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := h.m.Settle(ctx); !errors.Is(err, errXPUnsaved) {
		t.Errorf("Settle = %v, want errXPUnsaved", err)
	}
}
