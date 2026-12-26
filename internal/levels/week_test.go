package levels

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// newClock starts on Sunday, 2026-12-13, 12:00 UTC: untilMonday later a week begins.
const untilMonday = 12 * time.Hour

// sunday's and monday's weeks are the one newClock starts in and the next.
func sundaysWeek() week { return weekOf(newClock().Now()) }
func mondaysWeek() week { return sundaysWeek() + 7 }

// weekRow is a member's xp row with its week, 0 for none.
type weekRow struct {
	xp     int64
	week   week
	weekXP int64
}

func storedWeek(t *testing.T, pool *pgxpool.Pool, user snowflake.ID) weekRow {
	t.Helper()
	var r weekRow
	if err := pool.QueryRow(t.Context(), `SELECT xp, COALESCE(week_start - DATE '1970-01-01', 0), week_xp FROM xp WHERE guild_id = $1 AND user_id = $2`,
		db.ID64(discordtest.GuildID), db.ID64(user)).Scan(&r.xp, &r.week, &r.weekXP); err != nil {
		t.Fatal(err)
	}
	return r
}

// putWeek stores a member with r.
func putWeek(t *testing.T, pool *pgxpool.Pool, user snowflake.ID, r weekRow) {
	t.Helper()
	exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp, week_start, week_xp) VALUES ($1, $2, $3, $4, $5)`,
		db.ID64(discordtest.GuildID), db.ID64(user), r.xp, r.week.date(), r.weekXP)
}

// flushed runs a save, whose failure is kept for the next.
func (h *harness) flushed(t *testing.T) {
	t.Helper()
	if err := h.m.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// TestWeekOf: a week begins on Monday at 00:00 UTC, whatever the time zone of the clock.
func TestWeekOf(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ at, monday string }{
		{"2026-12-13T23:59:59Z", "2026-12-07"},
		{"2026-12-14T00:00:00Z", "2026-12-14"},
		{"2026-12-14T00:30:00+01:00", "2026-12-07"},
		{"2026-12-13T20:00:00-05:00", "2026-12-14"},
		{"2027-01-01T12:00:00Z", "2026-12-28"}, // over the new year
		{"2028-02-29T12:00:00Z", "2028-02-28"},
	} {
		at, err := time.Parse(time.RFC3339, c.at)
		if err != nil {
			t.Fatal(err)
		}
		if d := weekOf(at).date(); d.Format(time.DateOnly) != c.monday || d.Weekday() != time.Monday || weekOf(d) != weekOf(at) {
			t.Errorf("%s: %v, want %s", c.at, d, c.monday)
		}
	}
}

// TestTakeWeek: a batch's rows carry the week of the last award by the wall clock, however far the
// steady clock, which the buffer keeps, is from it.
func TestTakeWeek(t *testing.T) {
	t.Parallel()
	monday := mondaysWeek().date().UnixMilli()
	for _, c := range []struct {
		steady, skew int64
		want         week
	}{
		{monday - 1, 0, sundaysWeek()},
		{monday, 0, mondaysWeek()},
		{monday - 1, 1, mondaysWeek()},
		{monday, -1, sundaysWeek()},
		{5, monday - 5, mondaysWeek()},
	} {
		b := newBuffer(1, 1)
		b.observe(member1, chanA, c.steady, 0, 20, 20)
		if rows := b.take(c.steady+60_000, 0, c.skew).rows; len(rows) != 1 || rows[0].week != c.want {
			t.Errorf("%d, %d ahead: %+v, want week %d", c.steady, c.skew, rows, c.want)
		}
	}
}

// TestAddXPWeek: what a batch's row does to a member's week: the same adds up, a newer starts over,
// an older and one without XP change nothing; the XP in all grows by the row's every time.
func TestAddXPWeek(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	f := pgFlush{pool: pool, guild: discordtest.GuildID}
	old, now := sundaysWeek(), mondaysWeek()
	for i, c := range []struct {
		name string
		held *weekRow // nil: no row
		add  row
		want weekRow
	}{
		{"first", nil, row{xp: 20, msgs: 1, week: now}, weekRow{20, now, 20}},
		{"first without XP", nil, row{msgs: 1, week: now}, weekRow{}},
		{"same", &weekRow{500, now, 40}, row{xp: 20, msgs: 1, week: now}, weekRow{520, now, 60}},
		{"newer", &weekRow{500, old, 40}, row{xp: 20, msgs: 1, week: now}, weekRow{520, now, 20}},
		{"older", &weekRow{500, now, 40}, row{xp: 20, msgs: 1, week: old}, weekRow{520, now, 40}},
		{"without XP", &weekRow{500, old, 40}, row{msgs: 3, week: now}, weekRow{500, old, 40}},
		{"after a taken week", &weekRow{500, now, 0}, row{xp: 20, msgs: 1, week: now}, weekRow{520, now, 20}},
		{"cap", &weekRow{MaxXP - 5, now, MaxXP - 5}, row{xp: 20, msgs: 1, week: now}, weekRow{MaxXP, now, MaxXP}},
	} {
		c.add.user = snowflake.ID(1<<50 + i)
		if c.held != nil {
			putWeek(t, pool, c.add.user, *c.held)
		}
		inTx(t, f, func(ctx context.Context, tx flushTx) error {
			_, err := tx.addXP(ctx, []row{c.add})
			return err
		})
		if got := storedWeek(t, pool, c.add.user); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	// An imported member, their week never set.
	putXP(t, pool, discordtest.GuildID, member1, 5000, false)
	inTx(t, f, func(ctx context.Context, tx flushTx) error {
		_, err := tx.addXP(ctx, []row{{user: member1, xp: 20, msgs: 1, week: now}})
		return err
	})
	if got := storedWeek(t, pool, member1); got != (weekRow{5020, now, 20}) {
		t.Errorf("imported: %+v", got)
	}
}

// TestFlushWeekTurn: saves around the turn of a week, over Postgres: every award counts once in the
// XP in all, and for the week of the last award of its batch, whatever failed in between.
func TestFlushWeekTurn(t *testing.T) {
	t.Parallel()
	fails := func() error { return errDown }
	for _, c := range []struct {
		name string
		run  func(t *testing.T, h *harness, clk *clocktest.Clock, f *flakyFlush)
		want weekRow
	}{
		{"saved on both sides", func(t *testing.T, h *harness, clk *clocktest.Clock, _ *flakyFlush) {
			t.Helper()
			h.say(t, member1, chanA)
			h.say(t, member1, chanA)
			h.flushed(t)
			if got := storedWeek(t, h.pool(t), member1); got != (weekRow{40, sundaysWeek(), 40}) {
				t.Errorf("on Sunday: %+v", got)
			}
			clk.Advance(untilMonday)
			h.say(t, member1, chanA)
			h.flushed(t)
		}, weekRow{60, mondaysWeek(), 20}},
		{"saved after the turn", func(t *testing.T, h *harness, clk *clocktest.Clock, _ *flakyFlush) {
			t.Helper()
			h.say(t, member1, chanA)
			clk.Advance(untilMonday)
			h.flushed(t)
		}, weekRow{20, sundaysWeek(), 20}},
		{"one batch over the turn", func(t *testing.T, h *harness, clk *clocktest.Clock, _ *flakyFlush) {
			t.Helper()
			h.say(t, member1, chanA)
			clk.Advance(untilMonday)
			h.say(t, member1, chanA)
			h.flushed(t)
		}, weekRow{40, mondaysWeek(), 40}},
		{"a kept batch of last week", func(t *testing.T, h *harness, clk *clocktest.Clock, f *flakyFlush) {
			t.Helper()
			h.say(t, member1, chanA)
			f.before = failOnce()
			h.flushed(t)
			if h.m.kept == nil {
				t.Fatal("no batch kept")
			}
			clk.Advance(untilMonday)
			h.say(t, member1, chanA)
			h.flushed(t)
		}, weekRow{40, mondaysWeek(), 20}},
		{"a kept batch after the new week began for them", func(t *testing.T, h *harness, clk *clocktest.Clock, f *flakyFlush) {
			t.Helper()
			h.say(t, member1, chanA)
			f.before = failOnce()
			h.flushed(t)
			clk.Advance(untilMonday)
			other := pgFlush{pool: h.pool(t), guild: discordtest.GuildID} // another process
			inTx(t, other, func(ctx context.Context, tx flushTx) error {
				_, err := tx.addXP(ctx, []row{{user: member1, xp: 100, msgs: 1, week: mondaysWeek()}})
				return err
			})
			h.flushed(t)
		}, weekRow{120, mondaysWeek(), 100}},
		{"an outage over the turn", func(t *testing.T, h *harness, clk *clocktest.Clock, f *flakyFlush) {
			t.Helper()
			f.before = fails
			for range 4 { // Sunday at 12:00 and 18:00, Monday at 0:00 and 6:00
				h.say(t, member1, chanA)
				h.flushed(t)
				clk.Advance(untilMonday / 2)
			}
			f.before = nil
			h.flushed(t)
		}, weekRow{80, mondaysWeek(), 60}}, // the first is the kept batch, the others wait in the buffer
		{"an unclear commit", func(t *testing.T, h *harness, clk *clocktest.Clock, f *flakyFlush) {
			t.Helper()
			h.say(t, member1, chanA)
			f.after = failOnce()
			h.flushed(t)
			if h.m.kept == nil {
				t.Fatal("no batch kept")
			}
			h.flushed(t)
			clk.Advance(untilMonday)
			h.say(t, member1, chanA)
			f.after = failOnce()
			h.flushed(t)
			h.say(t, member1, chanA)
			h.flushed(t)
		}, weekRow{60, mondaysWeek(), 40}},
		{"the last save of both", func(t *testing.T, h *harness, clk *clocktest.Clock, f *flakyFlush) {
			t.Helper()
			h.say(t, member1, chanA)
			f.before = failOnce()
			h.flushed(t)
			clk.Advance(untilMonday)
			h.say(t, member1, chanA)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := h.m.Drain(ctx); err != nil {
				t.Fatal(err)
			}
		}, weekRow{40, mondaysWeek(), 20}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			pool, clk := testdb.Pool(t), newClock()
			h := pgModule(t, pool, discordtest.GuildID, clk)
			h.set.Change(func(s *Settings) { s.XPMin, s.XPMax, s.Cooldown = award1, award1, 0 })
			f := &flakyFlush{flushDB: h.m.db}
			h.m.db = f
			h.m.seqLoaded = true // from the empty row below: a fault hits the write
			exec(t, pool, `INSERT INTO levels_flush (guild_id, seq) VALUES ($1, 0)`, db.ID64(discordtest.GuildID))
			c.run(t, h, clk, f)
			if got := storedWeek(t, pool, member1); got != c.want || h.m.kept != nil {
				t.Errorf("%+v, kept %v; want %+v", got, h.m.kept, c.want)
			}
		})
	}
}

// pool is the database of a pgModule.
func (h *harness) pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	b, ok := h.m.board.(pgBoard)
	if !ok {
		t.Fatal("no database")
	}
	return b.pool
}

// TestWeekRace: members chatting while saves fail or land without an answer and staff of another process
// give XP, in one week and then the next: the XP in all and the week's are exact.
func TestWeekRace(t *testing.T) {
	t.Parallel()
	pool, clk := testdb.Pool(t), newClock()
	users := []snowflake.ID{member1, member2, member3}
	const says, gifts = 40, 5
	h, other := pgModule(t, pool, discordtest.GuildID, clk), pgModule(t, pool, discordtest.GuildID, clk)
	h.set.Change(func(s *Settings) { s.XPMin, s.XPMax, s.Cooldown = award1, award1, 0 })
	var saves atomic.Int64
	every := func(n int64) func() error {
		return func() error {
			if saves.Add(1)%n == 0 {
				return errDown
			}
			return nil
		}
	}
	h.m.db = &flakyFlush{flushDB: h.m.db, before: every(5), after: every(3)}
	round := func() {
		var wg sync.WaitGroup
		for _, u := range users {
			wg.Go(func() {
				for range says {
					h.say(t, u, chanA)
				}
			})
			wg.Go(func() {
				for range gifts {
					if _, err := other.m.changeXP(t.Context(), edit(u, XPAdd, 7)); err != nil {
						t.Error(err)
					}
				}
			})
		}
		wg.Go(func() {
			for range says {
				h.flushed(t)
			}
		})
		wg.Wait()
		for h.m.kept != nil || h.m.buf.unsavedMembers() > 0 {
			h.flushed(t)
		}
	}
	const earned, given = says * award1, gifts * 7
	round()
	for _, u := range users {
		if got := storedWeek(t, pool, u); got != (weekRow{earned + given, sundaysWeek(), earned}) {
			t.Errorf("first week: %+v, want %d", got, earned)
		}
	}
	clk.Advance(untilMonday)
	round()
	for _, u := range users {
		if got := storedWeek(t, pool, u); got != (weekRow{2 * (earned + given), mondaysWeek(), earned}) {
			t.Errorf("second week: %+v, want %d of %d", got, earned, 2*(earned+given))
		}
	}
}

// TestChangeWeek: what staff take is taken from the week's XP too, down to 0, a lower number set the
// same; what they give isn't earned this week, and an earlier week stays as it is.
func TestChangeWeek(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	now, last := sundaysWeek(), sundaysWeek()-7
	for i, c := range []struct {
		held   weekRow
		op     XPOp
		amount int64
		want   weekRow
	}{
		{weekRow{500, now, 200}, XPAdd, 50, weekRow{550, now, 200}},
		{weekRow{500, now, 200}, XPRemove, 50, weekRow{450, now, 150}},
		{weekRow{500, now, 200}, XPRemove, 300, weekRow{200, now, 0}},
		{weekRow{500, now, 200}, XPRemove, 9000, weekRow{0, now, 0}},
		{weekRow{500, now, 200}, XPSet, 900, weekRow{900, now, 200}},
		{weekRow{500, now, 200}, XPSet, 420, weekRow{420, now, 120}},
		{weekRow{500, now, 200}, XPSet, 0, weekRow{0, now, 0}},
		{weekRow{500, last, 200}, XPRemove, 50, weekRow{450, last, 200}},
	} {
		user := snowflake.ID(1<<50 + i)
		putWeek(t, pool, user, c.held)
		h.change(t, edit(user, c.op, c.amount))
		if got := storedWeek(t, pool, user); got != c.want {
			t.Errorf("%s %d on %+v: %+v, want %+v", c.op, c.amount, c.held, got, c.want)
		}
	}
	// Unsaved XP is saved first and counts for the week; without a row a gift starts none.
	h.say(t, member1, chanA)
	h.change(t, edit(member1, XPRemove, 5))
	if got := storedWeek(t, pool, member1); got != (weekRow{award1 - 5, now, award1 - 5}) {
		t.Errorf("unsaved: %+v", got)
	}
	h.change(t, edit(member2, XPAdd, 70))
	if got := storedWeek(t, pool, member2); got != (weekRow{xp: 70}) {
		t.Errorf("no row: %+v", got)
	}
	// A change whose answer was lost takes from the week once.
	putWeek(t, pool, member3, weekRow{500, now, 200})
	h.m.changes = &flakyChanges{changeDB: h.m.changes, n: 1, lands: true}
	h.change(t, edit(member3, XPRemove, 50))
	if got := storedWeek(t, pool, member3); got != (weekRow{450, now, 150}) {
		t.Errorf("lost answer: %+v", got)
	}
}

// TestImportWeek: the import sets the XP in all and leaves the week, of who had a row and who gets one.
func TestImportWeek(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	const guild = snowflake.ID(1215000000000000997)
	w := sundaysWeek()
	exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp, week_start, week_xp) VALUES ($1, 1, 300, $2, 200), ($1, 2, 9000, $2, 60)`, db.ID64(guild), w.date())
	f := &AmariFile{Guild: guild, Members: []AmariMember{{User: 1, Exp: 1655, Level: 10}, {User: 2, Exp: 35, Level: 1}, {User: 3, Exp: 35, Level: 1}}}
	rep, err := ImportAmari(t.Context(), pool, guild, f, ImportOptions{AllowIncomplete: true})
	if err != nil || !rep.Written {
		t.Fatalf("%+v, %v", rep, err)
	}
	rows, err := pool.Query(t.Context(), `SELECT user_id, xp, COALESCE(week_start - DATE '1970-01-01', 0), week_xp FROM xp WHERE guild_id = $1`, db.ID64(guild))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[int64]weekRow{1: {Cum(10), w, 200}, 2: {Cum(1), w, 60}, 3: {xp: Cum(1)}}
	n := 0
	for ; rows.Next(); n++ {
		var user int64
		var r weekRow
		if err := rows.Scan(&user, &r.xp, &r.week, &r.weekXP); err != nil {
			t.Fatal(err)
		}
		if r != want[user] {
			t.Errorf("member %d: %+v, want %+v", user, r, want[user])
		}
	}
	if err := rows.Err(); err != nil || n != len(want) {
		t.Errorf("%d rows, %v", n, err)
	}
}

// TestRankWeek: a card shows this week's XP, saved and unsaved, and none of an earlier week, neither
// saved nor still in memory.
func TestRankWeek(t *testing.T) {
	t.Parallel()
	pool, clk := testdb.Pool(t), newClock()
	h := pgModule(t, pool, discordtest.GuildID, clk)
	h.set.Change(func(s *Settings) { s.XPMin, s.XPMax, s.Cooldown = award1, award1, 0 })
	putWeek(t, pool, member1, weekRow{5000, sundaysWeek(), 1220})
	putXP(t, pool, discordtest.GuildID, member2, 5000, false)
	e := newRankEnv(t, h)
	shown := func(want string) {
		t.Helper()
		a := e.run(rankCall{by: member1, perms: permSend})
		if got := rankOf(t, a).Week; got != want {
			t.Errorf("this week %q, want %q (%s)", got, want, a.alt)
		}
	}
	shown("1,220 XP this week")
	h.say(t, member1, chanA)
	shown("1,240 XP this week")
	if a := e.run(rankCall{by: member1, perms: permSend, target: member2}); rankOf(t, a).Week != "" {
		t.Errorf("nothing this week: %+v", a.rank)
	}
	clk.Advance(untilMonday)
	shown("") // the award in memory was Sunday's
	h.say(t, member1, chanA)
	shown("40 XP this week") // one batch, for the week of its last award
	h.flushed(t)
	shown("40 XP this week")
}

// weekEnv is a rankEnv over Postgres with 23 members this week, 5 of them tied across the first page's
// end, each with much more XP in all; and rows the week doesn't show.
func weekEnv(t *testing.T) (*rankEnv, *clocktest.Clock) {
	t.Helper()
	pool, clk := testdb.Pool(t), newClock()
	w := sundaysWeek()
	for i := range 23 {
		xp := int64(1000 - 10*i)
		if i >= 8 && i < 13 {
			xp = 900
		}
		putWeek(t, pool, boardMember(i), weekRow{Cum(5) + 100*int64(i), w, xp})
	}
	putWeek(t, pool, boardMember(900), weekRow{9_000_000, w - 7, 5000}) // last week
	putWeek(t, pool, boardMember(901), weekRow{9_000_000, w, 0})        // all taken
	putWeek(t, pool, boardMember(902), weekRow{9_000_000, w, 5000})     // left
	exec(t, pool, `UPDATE xp SET left_at = now() WHERE user_id = $1`, db.ID64(boardMember(902)))
	putXP(t, pool, discordtest.GuildID, boardMember(903), 9_000_000, false) // imported
	exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp, week_start, week_xp) VALUES ($1, 5, 9000000, $2, 5000)`, db.ID64(otherGuild), w.date())
	return newRankEnv(t, pgModule(t, pool, discordtest.GuildID, clk)), clk
}

// TestWeekBoard: This week opens the week's first page in the same message, its pages turn as the
// others do, each member at their place by the week's XP and the level of all they have, and All time
// goes back. A page of a week that is over leads to the first of the new one.
func TestWeekBoard(t *testing.T) {
	t.Parallel()
	e, clk := weekEnv(t)
	all := pageOf(t, e.board(boardCall{by: member1, perms: permSend}))
	if all.title != "Leaderboard" || all.other.Label != "This week" || all.users[0] == boardMember(0) {
		t.Fatalf("all time: %+v", all)
	}
	week, _ := e.press(boardPress{by: member1, id: all.other.CustomID, ephemeral: true})
	for i := range week.board.Rows {
		// The bar is the way through the level of all their XP.
		total := Cum(5) + 100*int64(i)
		level := Level(total)
		if got, want := week.board.Rows[i].Progress, float64(total-Cum(level))/float64(Need(level)); math.Abs(got-want) > 1e-9 {
			t.Errorf("row %d: progress %v, want %v", i, got, want)
		}
	}
	at := func(id string) page { t.Helper(); return e.turn(boardPress{by: member1, id: id, ephemeral: true}) }
	first := at(all.other.CustomID)
	if first.title != "This week" || first.other.Label != "All time" || !first.prev.Disabled || first.next.Disabled ||
		fmt.Sprint(first.ranks) != "[1 2 3 4 5 6 7 8 9 9]" {
		t.Fatalf("this week: %+v", first)
	}
	for i := range first.users {
		if first.users[i] != boardMember(i) || first.levels[i] != Level(Cum(5)+100*int64(i)) {
			t.Errorf("row %d: member %d, level %d", i, first.users[i], first.levels[i])
		}
	}
	if first.xp[0] != 1000 || first.xp[9] != 900 {
		t.Errorf("XP %v, want the week's", first.xp)
	}
	second := at(first.next.CustomID)
	if back := at(second.prev.CustomID); fmt.Sprint(back) != fmt.Sprint(first) { // from inside the tie
		t.Errorf("back inside the tie: %+v, want %+v", back, first)
	}
	third := at(second.next.CustomID)
	if fmt.Sprint(second.ranks) != "[9 9 9 14 15 16 17 18 19 20]" || fmt.Sprint(third.ranks) != "[21 22 23]" || !third.next.Disabled {
		t.Errorf("ranks %v, %v", second.ranks, third.ranks)
	}
	if back := at(third.prev.CustomID); fmt.Sprint(back) != fmt.Sprint(second) {
		t.Errorf("back: %+v, want %+v", back, second)
	}
	if back := at(second.other.CustomID); fmt.Sprint(back) != fmt.Sprint(all) {
		t.Errorf("all time again: %+v, want %+v", back, all)
	}
	if a, updated := e.press(boardPress{by: member2, id: all.other.CustomID}); updated || a.content != "Not allowed." || !a.ephemeral {
		t.Errorf("another member's press: %+v", a)
	}
	// Past the end the last page, as on the other.
	exec(t, e.h.pool(t), `UPDATE xp SET left_at = now() WHERE user_id >= $1`, db.ID64(boardMember(15)))
	if last := at(second.next.CustomID); fmt.Sprint(last.ranks) != "[6 7 8 9 9 9 9 9 14 15]" || !last.next.Disabled {
		t.Errorf("past the end: %+v", last)
	}

	clk.Advance(untilMonday)
	putWeek(t, e.h.pool(t), member2, weekRow{70, mondaysWeek(), 70})
	for _, id := range []string{second.next.CustomID, second.prev.CustomID} {
		if pg := at(id); fmt.Sprint(pg.users) != fmt.Sprint([]snowflake.ID{member2}) || pg.ranks[0] != 1 || !pg.prev.Disabled || !pg.next.Disabled {
			t.Errorf("in the new week: %+v, want its first page", pg)
		}
	}
}

// TestWeekBoardEmpty: a week without XP says so and keeps the way back, for the member who asked
// alone; on a posted page the line naming them stays through it, on a private one Post here returns.
func TestWeekBoardEmpty(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().Now, maxHeld)
	h.db.setXP(member2, 500)
	e := newRankEnv(t, h)
	all := pageOf(t, e.board(boardCall{by: member1, perms: permSend}))
	for _, c := range []struct {
		name      string
		ephemeral bool
		line      string
		empty     string
	}{
		{"private", true, "", "No one has XP this week."},
		{"public", false, "", "No one has XP this week."},
		{"posted", false, "-# Asked by Rowan", "-# Asked by Rowan\nNo one has XP this week."},
	} {
		a, updated := e.press(boardPress{by: member1, id: all.other.CustomID, ephemeral: c.ephemeral, content: c.line})
		if !updated || a.content != c.empty || a.board != nil || len(a.comps) != 1 {
			t.Fatalf("%s: %+v", c.name, a)
		}
		row, ok := a.comps[0].(discord.ActionRowComponent)
		if !ok || len(row.Components) != 1 {
			t.Fatalf("%s: components %+v, want one button", c.name, a.comps)
		}
		b, ok := row.Components[0].(discord.ButtonComponent)
		if !ok || b.Label != "All time" || b.CustomID != "/levels/all-time/"+strconv.FormatUint(uint64(member1), 36) {
			t.Fatalf("%s: button %+v", c.name, b)
		}
		if other, moved := e.press(boardPress{by: member2, id: b.CustomID, bare: true}); moved || other.content != "Not allowed." {
			t.Errorf("%s: another's press %+v", c.name, other)
		}
		back, _ := e.press(boardPress{by: member1, id: b.CustomID, ephemeral: c.ephemeral, content: a.content, bare: true})
		if pg := pageOf(t, back); pg.title != "Leaderboard" || back.content != c.line || (postheretest.Button(back.comps) != "") != c.ephemeral {
			t.Errorf("%s, back: %+v", c.name, back)
		}
	}
}

// TestWeekBoardPosted: Post here posts the week's page, whose buttons go on working for who asked.
func TestWeekBoardPosted(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().Now, maxHeld)
	for i := range 12 {
		h.db.setXP(boardMember(i), int64(100+i))
		h.db.setWeek(boardMember(i), sundaysWeek(), int64(50-i))
	}
	e := newRankEnv(t, h)
	all := pageOf(t, e.board(boardCall{by: member1, perms: permSend}))
	a, _ := e.press(boardPress{by: member1, id: all.other.CustomID, ephemeral: true})
	if text := e.postHere(&a, member1); text != "" {
		t.Fatalf("press answered %q", text)
	}
	posts := h.rest.Created()
	if len(posts) != 1 || len(posts[0].Files) != 1 {
		t.Fatalf("posts %+v", posts)
	}
	line := posts[0].Message.Content
	_, next, other := buttons(t, posts[0].Message.Components)
	for id, title := range map[string]string{next.CustomID: "This week", other.CustomID: "Leaderboard"} {
		got, _ := e.press(boardPress{by: member1, id: id, content: line})
		if pg := pageOf(t, got); pg.title != title || got.content != line || line == "" {
			t.Errorf("%s: %+v under %q", id, pg, got.content)
		}
	}
}

// TestWeekPlan: the week's pages read xp_week_idx, at most two pages of it, inside a tie of thousands
// too, and never scan xp, under a custom and a generic plan, at 50,000 members this week, 10,000 whose
// week is over and 10,000 who left. The position count reads no more than the index above it.
func TestWeekPlan(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	const rows, tie, tieXP = 50_000, 10_000, 20
	w := sundaysWeek()
	id := func(i int) int64 { return int64(1_000_000 + i) }
	testdb.Seed(t, pool, "xp", []string{"guild_id", "user_id", "xp", "week_start", "week_xp", "left_at"}, rows+20_000, func(i int) []any {
		xp, at := int64(100+(i*7919)%20_000), w
		var left *time.Time
		switch {
		case i < tie:
			xp = tieXP
		case i >= rows+10_000:
			now := time.Now()
			left = &now
		case i >= rows:
			at -= 7
		}
		return []any{db.ID64(discordtest.GuildID), id(i), xp * 3, at.date(), xp, left}
	})
	g, page, mid := db.ID64(discordtest.GuildID), int32(lbPageSize+1), id(tie/2)
	for _, s := range []struct {
		name    string
		args    []any
		maxRead int64
	}{
		{"weekTop", []any{g, w.date(), page}, int64(page)},
		{"weekAfter", []any{g, w.date(), int64(tieXP), mid, page}, 2 * int64(page)},
		{"weekAfter", []any{g, w.date(), int64(15_000), id(tie + 7), page}, 2 * int64(page)},
		{"weekBefore", []any{g, w.date(), int64(tieXP), mid, page}, 2 * int64(page)},
		{"weekBefore", []any{g, w.date(), int64(15_000), id(tie + 7), page}, 2 * int64(page)},
		{"weekBottom", []any{g, w.date(), page}, int64(page)},
		{"weekPosition", []any{g, w.date(), int64(19_900), id(tie + 7)}, rows / 50},
	} {
		q := testdb.GeneratedQuery(t, s.name)
		err := db.Read(t.Context(), pool, func(tx db.DBTX) error {
			for name, explain := range map[string]func(testing.TB, db.DBTX, string, ...any) testdb.Plan{
				"custom": testdb.Explain, "generic": testdb.ExplainGeneric,
			} {
				p := explain(t, tx, q, s.args...)
				counts := name == "generic" && s.name == "weekPosition" // may scan, as the other leaderboard's does
				if !counts && (p.SeqScans("xp") != 0 || !p.UsesIndex("xp_week_idx")) {
					t.Errorf("%s %v, %s: not read through xp_week_idx: %s", s.name, s.args, name, p.JSON)
				}
				if read := p.RowsRead("xp"); !counts && read > s.maxRead {
					t.Errorf("%s %v, %s: %d rows read, want ≤ %d: %s", s.name, s.args, name, read, s.maxRead, p.JSON)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestWeekReadFails: a failed read of the week is an error, not an empty week.
func TestWeekReadFails(t *testing.T) {
	t.Parallel()
	h := pgModule(t, testdb.Pool(t), discordtest.GuildID, newClock())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.m.boardView(ctx, member1, true, nil); err == nil || errors.Is(err, errBoardEmpty) {
		t.Errorf("%v, want the read's error", err)
	}
}
