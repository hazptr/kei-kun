package levels

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// xpChange is one xp_changes row, as the import tests read it.
type xpChange struct {
	user     snowflake.ID
	actor    *int64
	via      string
	old, new int64
	reason   *string
}

// importChanges are guild's xp_changes rows, by id.
func importChanges(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID) []xpChange {
	t.Helper()
	rows, err := pool.Query(t.Context(),
		`SELECT user_id, actor_id, via, old_xp, new_xp, reason FROM xp_changes WHERE guild_id = $1 ORDER BY id`, db.ID64(guild))
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (xpChange, error) {
		var c xpChange
		var user int64
		serr := r.Scan(&user, &c.actor, &c.via, &c.old, &c.new, &c.reason)
		c.user = db.FromDB(user)
		return c, serr
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// allXP is guild's xp rows as user → "xp messages left".
func allXP(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID) map[snowflake.ID][3]int64 {
	t.Helper()
	rows, err := pool.Query(t.Context(),
		`SELECT user_id, xp, messages, (left_at IS NOT NULL)::int FROM xp WHERE guild_id = $1`, db.ID64(guild))
	if err != nil {
		t.Fatal(err)
	}
	out := map[snowflake.ID][3]int64{}
	for rows.Next() {
		var user, xp, msgs, left int64
		if err := rows.Scan(&user, &xp, &msgs, &left); err != nil {
			t.Fatal(err)
		}
		out[db.FromDB(user)] = [3]int64{xp, msgs, left}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// importOf runs ImportAmari for guild with doc, failing the test on an error. The import lock is
// the database's, shared by the parallel tests' schemas, so each test imports into a server of its
// own.
func importOf(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID, doc string, o ImportOptions) ImportReport {
	t.Helper()
	f := readDoc(t, doc)
	rep, err := ImportAmari(t.Context(), pool, guild, &f, o)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// TestImportAmari: the dry run writes nothing; the write sets each changed member's XP (messages
// and left_at kept), one xp_changes row each, members the file lacks untouched, no role sync; a
// second run is refused without replace and writes nothing, with replace writes only what
// changed.
func TestImportAmari(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := db.ID64(impGuild)
	exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp, messages, left_at) VALUES ($1, $2, 9, 7, now()), ($1, $3, 500, 3, NULL)`,
		g, db.ID64(impMember+3), db.ID64(impMember+9))
	exec(t, pool, `INSERT INTO level_roles (guild_id, role_id, level) VALUES ($1, $2, 6)`, g, db.ID64(impRole))
	before := allXP(t, pool, impGuild)
	doc := amariDoc(impGuild, "", amari(0, 1655), amari(1, 0), amari(2, 35), amari(3, 40))

	dry := importOf(t, pool, impGuild, doc, ImportOptions{DryRun: true, Actor: staffUser})
	if dry.Written || !dry.DryRun || dry.Insert != 2 || dry.Change != 1 || dry.Unchanged != 1 || dry.Imported != 0 || len(dry.Refusals) != 0 {
		t.Errorf("dry run %+v", dry)
	}
	if !slices.Equal(dry.Rewards, []RewardMatch{{Role: impRole2, Amari: 2}, {Role: impRole, Name: "Regular", Color: 0x3498db, Amari: 5, Ours: 6}}) {
		t.Errorf("rewards %+v", dry.Rewards)
	}
	if got := allXP(t, pool, impGuild); len(got) != 2 || got[impMember+3] != before[impMember+3] || len(importChanges(t, pool, impGuild)) != 0 {
		t.Fatalf("dry run wrote: %v", got)
	}

	rep := importOf(t, pool, impGuild, doc, ImportOptions{Actor: staffUser})
	if !rep.Written || rep.Insert != 2 || rep.Change != 1 || rep.Unchanged != 1 {
		t.Errorf("write %+v", rep)
	}
	want := map[snowflake.ID][3]int64{
		impMember: {Cum(10), 0, 0}, impMember + 2: {Cum(1), 0, 0}, impMember + 3: {138, 7, 1}, impMember + 9: {500, 3, 0},
	}
	if got := allXP(t, pool, impGuild); !mapsEqual(got, want) {
		t.Errorf("xp = %v, want %v", got, want)
	}
	actor, reason := db.ID64(staffUser), "Amari import"
	wantChanges := []xpChange{
		{impMember, &actor, "import", 0, Cum(10), &reason},
		{impMember + 2, &actor, "import", 0, Cum(1), &reason},
		{impMember + 3, &actor, "import", 9, 138, &reason},
	}
	if got := importChanges(t, pool, impGuild); !changesEqual(got, wantChanges) {
		t.Errorf("changes = %+v", got)
	}
	var syncs int64
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM level_role_syncs`).Scan(&syncs); err != nil || syncs != 0 {
		t.Errorf("syncs queued: %d, %v", syncs, err)
	}

	again := importOf(t, pool, impGuild, doc, ImportOptions{})
	if again.Written || again.Imported != 3 || !slices.Equal(again.Refusals, []ImportProblem{ProblemImported}) {
		t.Errorf("again %+v", again)
	}
	if again := importOf(t, pool, impGuild, doc, ImportOptions{DryRun: true}); again.Imported != 3 || !slices.Equal(again.Refusals, []ImportProblem{ProblemImported}) {
		t.Errorf("dry run again %+v", again)
	}
	same := importOf(t, pool, impGuild, doc, ImportOptions{Replace: true})
	if !same.Written || same.Insert != 0 || same.Change != 0 || len(importChanges(t, pool, impGuild)) != 3 {
		t.Errorf("replace, same data: %+v", same)
	}
	moved := importOf(t, pool, impGuild, amariDoc(impGuild, "", amari(0, 1700)), ImportOptions{Replace: true})
	got := importChanges(t, pool, impGuild)
	if !moved.Written || moved.Change != 1 || len(got) != 4 || got[3].actor != nil || got[3].old != Cum(10) {
		t.Errorf("replace, moved: %+v, %+v", moved, got)
	}
}

func mapsEqual(a, b map[snowflake.ID][3]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func changesEqual(a, b []xpChange) bool {
	return slices.EqualFunc(a, b, func(x, y xpChange) bool {
		return x.user == y.user && x.via == y.via && x.old == y.old && x.new == y.new &&
			(x.actor == nil) == (y.actor == nil) && (x.actor == nil || *x.actor == *y.actor) &&
			(x.reason == nil) == (y.reason == nil) && (x.reason == nil || *x.reason == *y.reason)
	})
}

// TestImportAmariRefused: another server's file, a curve mismatch and an incomplete export write
// nothing; an incomplete export allowed writes, warned.
func TestImportAmariRefused(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	guild := snowflake.ID(1215000000000000011)
	bad := amariRow{id: impMember + 50, exp: 100, level: 9}
	incomplete := `"pages_read":1,"pages_available":2,"failed_pages":[],"order_violations":[]`
	for _, c := range []struct {
		name string
		doc  string
		want ImportProblem
	}{
		{"other server", amariDoc(impOther, "", amari(0, 100)), ProblemGuild},
		{"curve", amariDoc(guild, "", amari(0, 100), bad), ProblemCurve},
		{"incomplete", amariDoc(guild, incomplete, amari(0, 100)), ProblemIncomplete},
	} {
		rep := importOf(t, pool, guild, c.doc, ImportOptions{Replace: true})
		if rep.Written || !slices.Equal(rep.Refusals, []ImportProblem{c.want}) {
			t.Errorf("%s: %+v", c.name, rep)
		}
		if got := allXP(t, pool, guild); len(got) != 0 || len(importChanges(t, pool, guild)) != 0 {
			t.Fatalf("%s wrote %v", c.name, got)
		}
	}
	rep := importOf(t, pool, guild, amariDoc(guild, incomplete, amari(0, 100)), ImportOptions{AllowIncomplete: true})
	if !rep.Written || !slices.Equal(rep.Warnings, []ImportProblem{ProblemIncomplete}) || len(allXP(t, pool, guild)) != 1 {
		t.Errorf("incomplete allowed: %+v", rep)
	}
}

// holdImportLock takes the import lock for guild in a transaction of its own, as another import
// would, until release.
func holdImportLock(t *testing.T, pool *pgxpool.Pool, guild snowflake.ID) (release func()) {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtextextended('levels_import', $1))`, db.ID64(guild)); err != nil {
		t.Fatal(err)
	}
	done := false
	release = func() {
		if !done {
			done = true
			_ = tx.Rollback(context.WithoutCancel(t.Context())) // nothing written; ends the lock
		}
	}
	t.Cleanup(release)
	return release
}

// TestImportAmariLock: while another import holds the lock, a dry run and a write are refused
// (ErrImportRunning) and write nothing; once it ends, they run. Another server's lock is another
// lock.
func TestImportAmariLock(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	guild, other := snowflake.ID(1215000000000000012), snowflake.ID(1215000000000000013)
	f := readDoc(t, amariDoc(guild, "", amari(0, 100)))
	release := holdImportLock(t, pool, guild)
	for _, dry := range []bool{true, false} {
		if _, err := ImportAmari(t.Context(), pool, guild, &f, ImportOptions{DryRun: dry}); !errors.Is(err, ErrImportRunning) {
			t.Errorf("dry %v: err = %v", dry, err)
		}
	}
	if len(allXP(t, pool, guild)) != 0 {
		t.Error("a refused run wrote")
	}
	otherFile := readDoc(t, amariDoc(other, "", amari(0, 100)))
	if _, err := ImportAmari(t.Context(), pool, other, &otherFile, ImportOptions{}); err != nil {
		t.Errorf("another server: %v", err)
	}
	release()
	if rep, err := ImportAmari(t.Context(), pool, guild, &f, ImportOptions{}); err != nil || !rep.Written {
		t.Errorf("after the lock: %+v, %v", rep, err)
	}
}

// TestImportAmariAfterFlush: a write waits for a flush holding the flush row, then reads the XP
// the flush committed as the old XP.
func TestImportAmariAfterFlush(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	guild := snowflake.ID(1215000000000000014)
	f := readDoc(t, amariDoc(guild, "", amari(0, 1655)))
	flush, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = flush.Rollback(context.WithoutCancel(t.Context())) }() // committed below; a no-op then
	var holder int32
	for _, q := range []string{
		`INSERT INTO levels_flush (guild_id, seq) VALUES ($1, 0)`,
		`SELECT seq FROM levels_flush WHERE guild_id = $1 FOR UPDATE`,
		`INSERT INTO xp (guild_id, user_id, xp, messages) VALUES ($1, 1215000000000000700, 20, 1)`,
	} {
		if _, err := flush.Exec(t.Context(), q, db.ID64(guild)); err != nil {
			t.Fatal(err)
		}
	}
	if err := flush.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ImportAmari(t.Context(), pool, guild, &f, ImportOptions{})
		done <- err
	}()
	waitBlockedBy(t, pool, holder, done)
	if err := flush.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got := importChanges(t, pool, guild)
	if len(got) != 1 || got[0].old != 20 || got[0].new != Cum(10) {
		t.Errorf("changes %+v", got)
	}
}

// waitBlockedBy returns once a session waits on a lock the session holder holds; it fails the
// test if the run done reports first.
func waitBlockedBy(t *testing.T, pool *pgxpool.Pool, holder int32, done <-chan error) {
	t.Helper()
	for {
		select {
		case err := <-done:
			t.Fatalf("finished without waiting: %v", err)
		default:
		}
		var n int64
		err := pool.QueryRow(t.Context(),
			`SELECT count(*) FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid))`, holder).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
	}
}
