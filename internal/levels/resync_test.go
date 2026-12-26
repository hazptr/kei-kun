package levels

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestResyncConcurrent: two resyncs of the server at once (two staff pressing Resync roles, or the
// button beside the CLI) merge: one row per member, each merged once, the count beforehand equal
// to what each queued.
func TestResyncConcurrent(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	addReward(t, pool, g, rLow, 5)
	const many = resyncPage*2 + 500
	exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp) SELECT $1, $2::bigint + n, $3 FROM generate_series(1, $4) AS n`,
		db.ID64(g), db.ID64(member1), Cum(5), many)
	putXP(t, pool, g, member1, Cum(5)-1, false) // below the lowest reward
	resyncTwice(t, pool, g, many)
}

// resyncTwice counts guild's resync, runs two at once, and checks each queued the count and that
// they merged into one row per member, each merged once.
func resyncTwice(t *testing.T, pool *pgxpool.Pool, g snowflake.ID, members int64) {
	t.Helper()
	ctx := t.Context()
	p := pgRoles{pool: pool, guild: g}
	if n, err := p.resyncCount(ctx, 0); err != nil || n != members {
		t.Fatalf("count %d, %v; want %d", n, err, members)
	}
	var wg sync.WaitGroup
	got := make([]int64, 2)
	errs := make([]error, 2)
	for i := range got {
		wg.Go(func() { got[i], errs[i] = p.resync(ctx, 0) })
	}
	wg.Wait()
	for i := range got {
		if errs[i] != nil || got[i] != members {
			t.Errorf("resync %d: %d, %v; want %d", i, got[i], errs[i], members)
		}
	}
	var rows, minGen, maxGen int64
	if err := pool.QueryRow(ctx, `SELECT count(*), min(gen), max(gen) FROM level_role_syncs WHERE guild_id = $1`,
		db.ID64(g)).Scan(&rows, &minGen, &maxGen); err != nil {
		t.Fatal(err)
	}
	if rows != members || minGen != maxGen {
		t.Errorf("%d rows, gen %d to %d; want %d rows, each merged once", rows, minGen, maxGen, members)
	}
}

// TestScaleResync: the dashboard's resync of a server of 50,000 members at or past the lowest
// reward (and 10,000 below it or gone) answers inside the dashboard's request timeout (15 s, ADR
// 0006): the count, the resync, and two resyncs at once.
func TestScaleResync(t *testing.T) { //nolint:paralleltest // times the routes
	testdb.Scale(t)
	pool := testdb.Pool(t)
	g := discordtest.GuildID
	const members, others = 50_000, 10_000
	const timeout = 15 * time.Second
	addReward(t, pool, g, rLow, 5)
	left := time.Now()
	testdb.Seed(t, pool, "xp", []string{"guild_id", "user_id", "xp", "messages", "left_at"}, members+others, func(i int) []any {
		switch {
		case i >= members+others/2:
			return []any{db.ID64(g), int64(1<<40 + i*7), Cum(30), int64(10), &left}
		case i >= members:
			return []any{db.ID64(g), int64(1<<40 + i*7), Cum(5) - 1, int64(10), nil}
		}
		return []any{db.ID64(g), int64(1<<40 + i*7), Cum(5) + int64(i%1000), int64(10), nil}
	})
	h := newSectionHarness(t)
	h.m.roles = pgRoles{pool: pool, guild: g}
	h.set.Change(func(s *Settings) { s.RewardRoles = true })
	timed := func(c sectionCall) *httptest.ResponseRecorder {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		defer cancel()
		c.ctx, c.viewer = ctx, staffViewer()
		start := time.Now()
		rec, _ := h.serve(t, c)
		t.Logf("%s %s: %v", c.method, c.pattern, time.Since(start))
		return rec
	}
	preview := timed(sectionCall{method: http.MethodGet, pattern: PathResync})
	if got := decodeAs[ResyncPreview](t, preview, http.StatusOK); got.Members != members {
		t.Errorf("preview %+v, want %d", got, members)
	}
	resynced := timed(sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{}})
	if got := decodeAs[Resynced](t, resynced, http.StatusOK); got.Queued != members || got.Outbox.Due != members {
		t.Errorf("resync %+v, want %d queued and due", got, members)
	}
	exec(t, pool, `DELETE FROM level_role_syncs WHERE guild_id = $1`, db.ID64(g))
	start := time.Now()
	resyncTwice(t, pool, g, members)
	took := time.Since(start)
	t.Logf("count and two resyncs at once: %v", took)
	if took > timeout {
		t.Errorf("took %v, want under %v", took, timeout)
	}
}
