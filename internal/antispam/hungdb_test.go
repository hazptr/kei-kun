package antispam

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// hungDB is a pool that never answers: every statement waits until its context ends, and
// records how long it waited.
type hungDB struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (h *hungDB) hang(ctx context.Context) error {
	start := time.Now()
	<-ctx.Done()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.waits = append(h.waits, time.Since(start))
	return ctx.Err()
}

func (h *hungDB) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, h.hang(ctx)
}

func (h *hungDB) Query(ctx context.Context, _ string, _ ...any) (pgx.Rows, error) {
	return nil, h.hang(ctx)
}

func (h *hungDB) QueryRow(ctx context.Context, _ string, _ ...any) pgx.Row {
	return hungRow{h.hang(ctx)}
}

type hungRow struct{ err error }

func (r hungRow) Scan(...any) error { return r.err }

// nopCasePoster is the cases service's mod log: it posts nothing.
type nopCasePoster struct{ nopPoster }

func (nopCasePoster) EnqueueEdit(context.Context, snowflake.ID, logpost.Edit) {}

// TestHungDatabase: with a pool that never answers, each statement of an action (the case, the
// hit row) waits no longer than its bookkeeping context, the Discord action still happens, and
// the queue settles (ADR 0014 §8, a hung database).
func TestHungDatabase(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var bans atomic.Int32
		r := &fakeREST{ban: func(context.Context) error { bans.Add(1); return nil }}
		m, logs := fakeModule(r, nil, time.Now)
		hung := &hungDB{}
		m.db = hung
		m.cases = cases.NewService(hung, m.shared, nopCasePoster{}, &discordtest.Rest{}, m.now, m.log)
		startQueue(t, m.queue)

		start := time.Now()
		hit(t, m, 1, userID) // honeypot: ban, case, hit row, alert
		const dupUser = userID + 1
		for i, ch := range []snowflake.ID{chanA, chanB, chanC} { // duplicates: timeout, case, deletes, alert
			ev := discordtest.GuildMessage(nil, messageFrom(10+i, dupUser, ch, spamText))
			if _, err := m.OnMessage(t.Context(), &core.Message{Event: ev}); err != nil {
				t.Fatal(err)
			}
		}
		<-m.queue.Settled()
		took := time.Since(start)

		hung.mu.Lock()
		waits := slices.Clone(hung.waits)
		hung.mu.Unlock()
		// The honeypot's case and hit row, and the duplicate run's case, one after the other per
		// member; the two members' actions at once.
		if len(waits) != 3 {
			t.Fatalf("statements = %d (%v), want 3: two cases and a hit row", len(waits), waits)
		}
		for _, w := range waits {
			if w > bookkeepingTimeout {
				t.Errorf("a statement waited %v, past the bookkeeping bound %v", w, bookkeepingTimeout)
			}
		}
		if took > 2*bookkeepingTimeout {
			t.Errorf("queue settled after %v, want within two bookkeeping bounds (the honeypot's case and hit row)", took)
		}
		t.Logf("hung database: statements waited %v; queue settled after %v", waits, took)
		if n := bans.Load(); n != 1 {
			t.Errorf("bans = %d, want 1: the action stands without its case", n)
		}
		if got := r.deletedIDs(); len(got) != 3 {
			t.Errorf("deleted = %v, want the duplicate run's 3 copies", got)
		}
		if n := len(logs.Errors()); n != 2 {
			t.Errorf("errors logged = %d, want one failed action per member", n)
		}
	})
}
