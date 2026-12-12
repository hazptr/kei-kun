package binding

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

type logRow struct {
	action string
	guild  int64
}

// logRows reads binding_log back with plain SQL, oldest first.
func logRows(tb testing.TB, pool *pgxpool.Pool) []logRow {
	tb.Helper()
	rows, err := pool.Query(tb.Context(), `SELECT action, guild_id FROM binding_log ORDER BY id`)
	if err != nil {
		tb.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (l logRow, scanErr error) {
		scanErr = r.Scan(&l.action, &l.guild)
		return l, scanErr
	})
	if err != nil {
		tb.Fatal(err)
	}
	return got
}

// load calls Load, failing on an error.
func load(tb testing.TB, s *Store) (Binding, bool) {
	tb.Helper()
	b, ok, err := s.Load(tb.Context())
	if err != nil {
		tb.Fatalf("Load: %v", err)
	}
	return b, ok
}

// rejectLog makes the test schema refuse every binding_log insert.
func rejectLog(tb testing.TB, pool *pgxpool.Pool) {
	tb.Helper()
	if _, err := pool.Exec(tb.Context(), `CREATE FUNCTION reject_log() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'log rejected'; END $$;
		CREATE TRIGGER reject_log BEFORE INSERT ON binding_log FOR EACH ROW EXECUTE FUNCTION reject_log()`); err != nil {
		tb.Fatal(err)
	}
}

// writer is Bind or Adopt.
type writer struct {
	name   string
	via    Via
	action string
	write  func(s *Store, ctx context.Context, g snowflake.ID) (Binding, bool, error)
}

func writers() []writer {
	return []writer{
		{"Bind", ViaJoin, actionBound, (*Store).Bind},
		{"Adopt", ViaAdopt, actionAdopted, (*Store).Adopt},
	}
}

func TestLoadUnbound(t *testing.T) {
	t.Parallel()
	if b, ok := load(t, NewStore(testdb.Pool(t))); ok || b != (Binding{}) {
		t.Errorf("Load = %+v, %v; want none", b, ok)
	}
}

func TestWriteOneTransaction(t *testing.T) {
	t.Parallel()
	for _, w := range writers() {
		t.Run(w.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			s := NewStore(pool)
			b, inserted, err := w.write(s, t.Context(), 7)
			want := Binding{Guild: 7, Via: w.via}
			if err != nil || !inserted || b != want {
				t.Errorf("%s = %+v, %v, %v; want %+v, inserted", w.name, b, inserted, err, want)
			}
			if got, ok := load(t, s); !ok || got != want {
				t.Errorf("Load = %+v, %v", got, ok)
			}
			if got := logRows(t, pool); !slices.Equal(got, []logRow{{w.action, 7}}) {
				t.Errorf("log = %+v", got)
			}
			// now() is the transaction's start: equal times mean one transaction.
			var boundAt, at time.Time
			if err := pool.QueryRow(t.Context(), `SELECT b.bound_at, l.at FROM binding b, binding_log l`).Scan(&boundAt, &at); err != nil {
				t.Fatal(err)
			}
			if !boundAt.Equal(at) {
				t.Errorf("bound_at %v, log at %v: not one transaction", boundAt, at)
			}
		})
	}
}

func TestWriteLogFails(t *testing.T) {
	t.Parallel()
	for _, w := range writers() {
		t.Run(w.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			rejectLog(t, pool)
			s := NewStore(pool)
			if b, inserted, err := w.write(s, t.Context(), 7); err == nil || inserted || b != (Binding{}) {
				t.Errorf("%s = %+v, %v, %v; want an error", w.name, b, inserted, err)
			}
			if b, ok := load(t, s); ok {
				t.Errorf("binding left behind: %+v", b)
			}
		})
	}
}

func TestStoredBindingWins(t *testing.T) {
	t.Parallel()
	for _, first := range writers() {
		for _, again := range writers() {
			t.Run(first.name+" then "+again.name, func(t *testing.T) {
				t.Parallel()
				pool := testdb.Pool(t)
				s := NewStore(pool)
				want, _, err := first.write(s, t.Context(), 1)
				if err != nil {
					t.Fatal(err)
				}
				for _, g := range []snowflake.ID{2, 1} {
					if got, inserted, err := again.write(s, t.Context(), g); err != nil || inserted || got != want {
						t.Errorf("second write of %d = %+v, %v, %v; want %+v, not inserted", g, got, inserted, err, want)
					}
				}
				if got, ok := load(t, s); !ok || got != want {
					t.Errorf("Load = %+v, %v; want %+v", got, ok, want)
				}
				if got := logRows(t, pool); len(got) != 1 {
					t.Errorf("log = %+v, want the first write only", got)
				}
			})
		}
	}
}

func TestBindConcurrent(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := NewStore(pool)
	got := make([]Binding, 8)
	inserted := make([]bool, len(got))
	errs := make([]error, len(got))
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() { got[i], inserted[i], errs[i] = s.Bind(t.Context(), snowflake.ID(i+1)) })
	}
	wg.Wait()
	winners := 0
	for i := range got {
		if errs[i] != nil || got[i] != got[0] {
			t.Errorf("Bind %d = %+v, %v; want %+v", i+1, got[i], errs[i], got[0])
		}
		if inserted[i] {
			winners++
		}
	}
	if winners != 1 {
		t.Errorf("%d calls inserted, want 1", winners)
	}
	if logs := logRows(t, pool); len(logs) != 1 || logs[0].guild != int64(got[0].Guild) {
		t.Errorf("log = %+v, want one row for %d", logs, got[0].Guild)
	}
}

// TestBindConflictGone: the binding an insert conflicted with is gone when it is read.
func TestBindConflictGone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		gone  int // rereads that find nothing
		bound bool
	}{
		{"once", 1, true},
		{"every attempt", storeAttempts, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			s := NewStore(pool)
			if _, _, err := s.Adopt(t.Context(), 1); err != nil {
				t.Fatal(err)
			}
			calls := 0
			s.reread = func(ctx context.Context, q db.DBTX) (Binding, bool, error) {
				calls++
				if calls > tc.gone {
					return readBinding(ctx, q)
				}
				// Removed in between: really once, so the next insert succeeds; else only
				// unseen, so every insert conflicts.
				if tc.bound {
					if _, err := q.Exec(ctx, `DELETE FROM binding`); err != nil {
						return Binding{}, false, err
					}
				}
				return Binding{}, false, nil
			}
			b, inserted, err := s.Bind(t.Context(), 2)
			if calls != tc.gone {
				t.Errorf("%d rereads, want %d", calls, tc.gone)
			}
			if tc.bound {
				if want := (Binding{Guild: 2, Via: ViaJoin}); err != nil || !inserted || b != want {
					t.Errorf("Bind = %+v, %v, %v; want %+v, inserted", b, inserted, err, want)
				}
				return
			}
			if !errors.Is(err, errUnsettled) {
				t.Errorf("Bind = %v; want errUnsettled", err)
			}
			if got, ok := load(t, s); !ok || got != (Binding{Guild: 1, Via: ViaAdopt}) {
				t.Errorf("after the failed Bind: Load = %+v, %v; want the adopted binding", got, ok)
			}
		})
	}
}

func TestGuildZero(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := NewStore(pool)
	for _, w := range writers() {
		if _, _, err := w.write(s, t.Context(), 0); !errors.Is(err, errNoGuild) {
			t.Errorf("%s(0) = %v", w.name, err)
		}
	}
	if _, _, err := s.Unbind(t.Context(), 0); !errors.Is(err, errNoGuild) {
		t.Errorf("Unbind(0) = %v", err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO binding (guild_id, via) VALUES (0, 'join')`); err == nil {
		t.Error("the table took guild 0")
	}
}

func TestUnbind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		bound  snowflake.ID // 0: none
		unbind snowflake.ID
		found  bool
		stays  bool
	}{
		{"bound ID", 5, 5, true, false},
		{"another ID", 5, 6, true, true},
		{"none", 0, 5, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pool := testdb.Pool(t)
			s := NewStore(pool)
			var want []logRow
			if tc.bound != 0 {
				if _, _, err := s.Bind(t.Context(), tc.bound); err != nil {
					t.Fatal(err)
				}
				want = append(want, logRow{actionBound, int64(tc.bound)})
			}
			b, found, err := s.Unbind(t.Context(), tc.unbind)
			if err != nil || found != tc.found || (found && b != (Binding{Guild: tc.bound, Via: ViaJoin})) {
				t.Errorf("Unbind = %+v, %v, %v; want found %v of %d", b, found, err, tc.found, tc.bound)
			}
			got, ok := load(t, s)
			if ok != tc.stays || (ok && got.Guild != tc.bound) {
				t.Errorf("after Unbind: Load = %+v, %v", got, ok)
			}
			if tc.found && !tc.stays {
				want = append(want, logRow{actionUnbound, int64(tc.unbind)})
			}
			if got := logRows(t, pool); !slices.Equal(got, want) {
				t.Errorf("log = %+v, want %+v", got, want)
			}
		})
	}
}

func TestUnbindLogFails(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := NewStore(pool)
	if _, _, err := s.Bind(t.Context(), 5); err != nil {
		t.Fatal(err)
	}
	rejectLog(t, pool)
	if b, found, err := s.Unbind(t.Context(), 5); err == nil || found || b != (Binding{}) {
		t.Errorf("Unbind = %+v, %v, %v; want an error", b, found, err)
	}
	if got, ok := load(t, s); !ok || got.Guild != 5 {
		t.Errorf("after the failed Unbind: Load = %+v, %v; want 5 kept", got, ok)
	}
}

func TestBindAfterUnbind(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := NewStore(pool)
	ctx := t.Context()
	if _, _, err := s.Adopt(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.Unbind(ctx, 1); err != nil || !found {
		t.Fatalf("Unbind = %v, %v", found, err)
	}
	if b, inserted, err := s.Bind(ctx, 2); err != nil || !inserted || b != (Binding{Guild: 2, Via: ViaJoin}) {
		t.Errorf("Bind after Unbind = %+v, %v, %v", b, inserted, err)
	}
	want := []logRow{{actionAdopted, 1}, {actionUnbound, 1}, {actionBound, 2}}
	if got := logRows(t, pool); !slices.Equal(got, want) {
		t.Errorf("log = %+v, want %+v", got, want)
	}
}
