package levels

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const otherGuild = snowflake.ID(1215000000000000999)

// storedSeq is guild's levels_flush.seq; -1 without a row.
func storedSeq(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID) int64 {
	t.Helper()
	var seq int64
	err := pool.QueryRow(t.Context(), `SELECT seq FROM levels_flush WHERE guild_id = $1`, db.ID64(guild)).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return -1
	}
	if err != nil {
		t.Fatal(err)
	}
	return seq
}

type xpRow struct {
	xp, messages int64
	last         *time.Time
}

func storedXP(t *testing.T, pool *pgxpool.Pool, guild, user snowflake.ID) (xpRow, bool) {
	t.Helper()
	var r xpRow
	err := pool.QueryRow(t.Context(), `SELECT xp, messages, last_award_at FROM xp WHERE guild_id = $1 AND user_id = $2`,
		db.ID64(guild), db.ID64(user)).Scan(&r.xp, &r.messages, &r.last)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return r, true
}

// inTx runs fn in a transaction of f.
func inTx(t *testing.T, f pgFlush, fn func(ctx context.Context, tx flushTx) error) {
	t.Helper()
	ctx := t.Context()
	if err := f.inTx(ctx, func(tx flushTx) error { return fn(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
}

// TestFlushQueries: lockSeq creates the row once with seq 0; advance moves it only from n − 1;
// each guild has its own.
func TestFlushQueries(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	f := pgFlush{pool: pool, guild: discordtest.GuildID}
	inTx(t, f, func(ctx context.Context, tx flushTx) error {
		for range 2 {
			if seq, err := tx.lockSeq(ctx); err != nil || seq != 0 {
				t.Errorf("lockSeq = %d, %v; want 0", seq, err)
			}
		}
		for _, c := range []struct {
			n  int64
			ok bool
		}{{2, false}, {1, true}, {1, false}, {3, false}, {2, true}} {
			if ok, err := tx.advance(ctx, c.n); err != nil || ok != c.ok {
				t.Errorf("advance(%d) = %v, %v; want %v", c.n, ok, err, c.ok)
			}
		}
		return nil
	})
	if seq := storedSeq(t, pool, discordtest.GuildID); seq != 2 {
		t.Errorf("seq = %d, want 2", seq)
	}
	if seq := storedSeq(t, pool, otherGuild); seq != -1 {
		t.Errorf("other guild's seq = %d, want no row", seq)
	}
	// A rolled-back advance leaves the row.
	err := f.inTx(t.Context(), func(tx flushTx) error {
		if ok, err := tx.advance(t.Context(), 3); !ok || err != nil {
			t.Errorf("advance(3) = %v, %v", ok, err)
		}
		return errDown
	})
	if !errors.Is(err, errDown) || storedSeq(t, pool, discordtest.GuildID) != 2 {
		t.Errorf("rolled back: %v, seq %d; want errDown, 2", err, storedSeq(t, pool, discordtest.GuildID))
	}
}

// TestAddXP: rows insert, then add up; XP is capped; the last award only moves forward and 0
// leaves it unset; batches past upsertRows take several statements; other guilds' rows stay.
// Each statement returns every member's XP after it.
func TestAddXP(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	f := pgFlush{pool: pool, guild: discordtest.GuildID}
	t1 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	add := func(rows ...row) map[snowflake.ID]int64 {
		t.Helper()
		var got []stored
		inTx(t, f, func(ctx context.Context, tx flushTx) error {
			var err error
			got, err = tx.addXP(ctx, rows)
			return err
		})
		out := make(map[snowflake.ID]int64, len(got))
		for _, g := range got {
			out[g.user] = g.xp
		}
		if len(out) != len(rows) || len(got) != len(rows) {
			t.Errorf("addXP returned %d rows (%d members), want %d", len(got), len(out), len(rows))
		}
		return out
	}
	add(row{user: member1, last: ms(t1), xp: 20, msgs: 3}, row{user: member2, msgs: 1})
	got := add(row{user: member1, last: ms(t1.Add(-time.Hour)), xp: 15, msgs: 1}, row{user: member2, last: ms(t1), xp: 25, msgs: 2})
	if got[member1] != 35 || got[member2] != 25 {
		t.Errorf("returned %v, want member 1 at 35, member 2 at 25", got)
	}
	if r, _ := storedXP(t, pool, discordtest.GuildID, member1); r.xp != 35 || r.messages != 4 || r.last == nil || !r.last.Equal(t1) {
		t.Errorf("member 1 = %+v, want 35 XP, 4 messages, last %v (not moved back)", r, t1)
	}
	if r, _ := storedXP(t, pool, discordtest.GuildID, member2); r.xp != 25 || r.messages != 3 || r.last == nil || !r.last.Equal(t1) {
		t.Errorf("member 2 = %+v, want 25 XP, 3 messages, last %v", r, t1)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE xp SET xp = $1 WHERE user_id = $2`, MaxXP-10, db.ID64(member1)); err != nil {
		t.Fatal(err)
	}
	if got := add(row{user: member1, xp: 25, msgs: 1}, row{user: member3, xp: 1000, msgs: 1}); got[member1] != MaxXP ||
		got[member3] != 1000 {
		t.Errorf("returned %v, want member 1 at the cap, member 3 at 1000", got)
	}
	if r, _ := storedXP(t, pool, discordtest.GuildID, member1); r.xp != MaxXP {
		t.Errorf("member 1 XP = %d, want the cap", r.xp)
	}
	if r, _ := storedXP(t, pool, discordtest.GuildID, member3); r.last != nil || r.xp != 1000 {
		t.Errorf("member 3 = %+v, want 1000 XP, no last award", r)
	}
	// 5,001 rows: two statements, every row written.
	rows := make([]row, upsertRows+1)
	for i := range rows {
		rows[i] = row{user: snowflake.ID(2_000_000 + i), xp: 15, msgs: 1}
	}
	add(rows...)
	var n, sum int64
	if err := pool.QueryRow(t.Context(), `SELECT count(*), sum(xp) FROM xp WHERE guild_id = $1 AND user_id BETWEEN 2000000 AND 3000000`,
		db.ID64(discordtest.GuildID)).Scan(&n, &sum); err != nil || n != upsertRows+1 || sum != 15*(upsertRows+1) {
		t.Errorf("%d rows, %d XP (err %v); want %d, %d", n, sum, err, upsertRows+1, 15*(upsertRows+1))
	}
	if _, ok := storedXP(t, pool, otherGuild, member1); ok {
		t.Error("a row in the other guild")
	}
}

// pgModule is a module over pool for guild, on clk.
func pgModule(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID, clk *clock) *harness {
	t.Helper()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.m = newModule(deps{
		would:    &h.would,
		postHere: postheretest.New(t, h.client, &h.files, clk.now),
		settings: h.set, shared: core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}}), access: noXPAccess(t),
		guild: guild, db: pgFlush{pool: pool, guild: guild}, members: pgMembers{pool: pool, guild: guild},
		imports: pgImport{pool: pool, guild: guild},
		roles:   pgRoles{pool: pool, guild: guild}, rank: pgRank{pool: pool, guild: guild},
		changes: pgChanges{pool: pool, guild: guild}, board: pgBoard{pool: pool, guild: guild}, cards: pgCards{pool: pool, guild: guild},
		draw: h.draw, people: h.people, http: h.cdn, version: "test", caches: h.client.Caches,
		rest: h.rest, self: h.client,
		posts: h.posts, global: h.global,
		locales: fixedLocales(i18ntest.Catalog(t).Printer()), now: clk.now, log: slog.New(h.logs),
		seed: 1, maxHeld: maxHeld, pageSize: reconcilePage,
	})
	return h
}

// TestRestart: a new process continues the stored sequence: on a database whose row reads
// seq = 41 its first batch is 42 and lands; on an empty database it creates the row and lands
// batch 1; Drain lands the next.
func TestRestart(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		stored int64 // -1: no row
		first  int64
	}{
		{name: "row at 41", stored: 41, first: 42},
		{name: "empty", stored: -1, first: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			if tt.stored >= 0 {
				if _, err := pool.Exec(t.Context(), `INSERT INTO levels_flush (guild_id, seq) VALUES ($1, $2)`,
					db.ID64(discordtest.GuildID), tt.stored); err != nil {
					t.Fatal(err)
				}
			}
			clk := newClock()
			h := pgModule(t, pool, discordtest.GuildID, clk)
			h.say(t, member1, chanA)
			if err := h.m.flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			if seq := storedSeq(t, pool, discordtest.GuildID); seq != tt.first || h.m.kept != nil {
				t.Fatalf("seq = %d, kept %v; want %d landed", seq, h.m.kept, tt.first)
			}
			r, ok := storedXP(t, pool, discordtest.GuildID, member1)
			if !ok || r.xp < 15 || r.xp > 25 || r.messages != 1 || r.last == nil || !r.last.Equal(clk.now()) {
				t.Errorf("member 1 = %+v (stored %v), want one award at %v", r, ok, clk.now())
			}
			clk.add(time.Minute)
			h.say(t, member2, chanA)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := h.m.Drain(ctx); err != nil {
				t.Fatal(err)
			}
			if seq := storedSeq(t, pool, discordtest.GuildID); seq != tt.first+1 {
				t.Errorf("seq after Drain = %d, want %d", seq, tt.first+1)
			}
			if _, ok := storedXP(t, pool, discordtest.GuildID, member2); !ok {
				t.Error("member 2 not stored by Drain")
			}
			if n := h.logs.count(slog.LevelError, ""); n != 0 {
				t.Errorf("%d error logs, want none", n)
			}
		})
	}
}

// TestSettleAgainstPostgres: a kept batch is settled against the stored row: dropped when the
// row reads its number, written when it reads one less, renumbered on any other.
func TestSettleAgainstPostgres(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	clk := newClock()
	h := pgModule(t, pool, discordtest.GuildID, clk)
	set := func(seq int64) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO levels_flush (guild_id, seq) VALUES ($1, $2)
			ON CONFLICT (guild_id) DO UPDATE SET seq = EXCLUDED.seq`, db.ID64(discordtest.GuildID), seq); err != nil {
			t.Fatal(err)
		}
	}
	kept := func(n int64, user snowflake.ID) {
		h.m.keep(&batch{n: n, rows: []row{{user: user, xp: 20, msgs: 1}}})
	}
	for _, c := range []struct {
		name    string
		stored  int64
		n       int64
		user    snowflake.ID
		written bool
		seq     int64
	}{
		{name: "landed", stored: 5, n: 5, user: member1, seq: 5},
		{name: "not landed", stored: 4, n: 5, user: member2, written: true, seq: 5},
		{name: "foreign", stored: 41, n: 6, user: member3, written: true, seq: 42},
	} {
		set(c.stored)
		kept(c.n, c.user)
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		_, ok := storedXP(t, pool, discordtest.GuildID, c.user)
		if seq := storedSeq(t, pool, discordtest.GuildID); ok != c.written || seq != c.seq || h.m.kept != nil {
			t.Errorf("%s: written %v, seq %d, kept %v; want %v, %d, none", c.name, ok, seq, h.m.kept, c.written, c.seq)
		}
	}
	if n := h.logs.count(slog.LevelError, "flush sequence mismatch"); n != 1 {
		t.Errorf("%d mismatch errors, want 1", n)
	}
}
