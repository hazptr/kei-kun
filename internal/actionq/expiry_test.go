package actionq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dropnote"
)

// Config.MaxAge (ADR 0014 G3a): items waiting longer are expired rather than run. Each test runs
// in a synctest bubble, so the workers' timers and the queue's clock are one.

const maxAge = time.Minute

// expiringConfig is a queue of workers workers expiring items at maxAge, paused by g (nil:
// never), with caps, on the bubble's clock.
func expiringConfig(workers int, g GlobalLimit, caps map[Class]int) Config {
	cfg := Config{
		Workers: workers, MaxItems: actionQueueSize, Caps: caps, Timeout: time.Hour, Bookkeeping: 5 * time.Second,
		BacklogDepth: 500, BacklogAge: time.Hour, MaxBytes: actionQueueBytes, MaxAge: maxAge,
	}
	if g != nil { // a nil *fakeGlobal in the interface would read as set
		cfg.Global = g
	}
	return cfg
}

// staleItem is an item on key named name that counts its Drop calls in dropped and fails the
// test if it runs.
func staleItem(t *testing.T, key snowflake.ID, name string, dropped *atomic.Int32) Item {
	t.Helper()
	return Item{
		Key: key, Name: name, Size: 100,
		Run:  func(context.Context) error { t.Errorf("%s ran past its max age", name); return nil },
		Drop: func() int { dropped.Add(1); return 1 },
	}
}

// holdingItem is an item on key that runs until release is closed.
func holdingItem(key snowflake.ID, class Class, release <-chan struct{}) Item {
	return Item{Key: key, Class: class, Name: "hold", Run: func(context.Context) error { <-release; return nil }}
}

// expiredLines is the attributes of each "actions expired" line, in order, and whether each
// was at info.
func (l *logRecorder) expiredLines() []map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]string
	for i := range l.records {
		if l.records[i].Message == "actions expired" {
			a := attrs(l.records[i])
			a["level"] = l.records[i].Level.String()
			out = append(out, a)
		}
	}
	return out
}

// TestExpireAtTake: an item older than MaxAge when the worker reaches it is expired (its Drop
// run once, its bytes released, Expired actions 1, never run, health OK), and the key's next,
// fresh item runs.
func TestExpireAtTake(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(expiringConfig(1, nil, nil), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		release := make(chan struct{})
		q.Enqueue(t.Context(), holdingItem(9, "", release)) // the only worker: nobody waits
		synctest.Wait()
		var dropped atomic.Int32
		r := &recorder{}
		q.Enqueue(t.Context(), staleItem(t, 1, "stale", &dropped))
		time.Sleep(50 * time.Second)
		q.Enqueue(t.Context(), r.item(1, "fresh"))
		time.Sleep(15 * time.Second) // stale 65 s old, fresh 15 s
		if st := q.Stats(); st.Expired != 0 || st.Bytes != 200 {
			t.Fatalf("stats before the take = %+v, want nothing expired, 200 bytes", st)
		}
		close(release)
		waitFor(t, q.Settled(), "idle queue")
		if got := r.got(); !slices.Equal(got, []string{"fresh"}) {
			t.Errorf("ran %v, want the fresh item", got)
		}
		if n := dropped.Load(); n != 1 {
			t.Errorf("Drop ran %d times, want once", n)
		}
		if st := q.Stats(); st.Expired != 1 || st.Bytes != 0 || st.Dropped != 0 {
			t.Errorf("stats = %+v, want 1 expired, 0 bytes, nothing dropped", st)
		}
		state, detail, fields := q.Health(t.Context())
		if state != core.StateOK || field(fields, "Expired actions") != "1" || field(fields, "Dropped actions") != "0" {
			t.Errorf("health = %v %q %v, want OK with 1 expired", state, detail, fields)
		}
	})
}

// TestExpireBehindRunning: stale items behind their key's running item expire when a worker
// reaches them: with one worker once the running item finishes, with a second worker waiting at
// their MaxAge; a later fresh item of the key runs.
func TestExpireBehindRunning(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		workers int
		run     time.Duration // how long the running item runs
		freshAt time.Duration // when the fresh item is queued
		at      time.Duration // when the stale ones expire
	}{
		{1, 2 * time.Minute, 90 * time.Second, 2 * time.Minute}, // reached when the running item finishes
		{2, 70 * time.Second, 30 * time.Second, maxAge},         // the idle worker's wait ends at their expiry
	} {
		t.Run(fmt.Sprint(tt.workers), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				q := New(expiringConfig(tt.workers, nil, nil), time.Now, slog.New(&logRecorder{}))
				startQueue(t, q)
				start := time.Now()
				q.Enqueue(t.Context(), Item{Key: 1, Name: "running", Run: func(context.Context) error {
					time.Sleep(tt.run)
					return nil
				}})
				synctest.Wait()
				var dropped atomic.Int32
				q.Enqueue(t.Context(), staleItem(t, 1, "a", &dropped))
				q.Enqueue(t.Context(), staleItem(t, 1, "b", &dropped))
				time.Sleep(tt.freshAt)
				r := &recorder{}
				q.Enqueue(t.Context(), r.item(1, "fresh"))
				time.Sleep(tt.at - time.Since(start) - time.Second)
				synctest.Wait()
				if n := dropped.Load(); n != 0 {
					t.Fatalf("%d expired a second early", n)
				}
				time.Sleep(time.Second)
				synctest.Wait()
				if n := dropped.Load(); n != 2 {
					t.Errorf("%d expired at %v, want 2", n, tt.at)
				}
				waitFor(t, q.Settled(), "idle queue")
				if got := r.got(); !slices.Equal(got, []string{"fresh"}) {
					t.Errorf("ran %v, want the fresh item", got)
				}
				if st := q.Stats(); st.Expired != 2 || st.Bytes != 0 {
					t.Errorf("stats = %+v, want 2 expired, 0 bytes", st)
				}
			})
		})
	}
}

// TestExpireWhilePaused: with a global reset pending for 10 minutes, each waiting item expires
// at its own MaxAge, its slot and bytes freed long before the reset passes; nothing runs.
func TestExpireWhilePaused(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		q := New(expiringConfig(actionWorkers, g, nil), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		g.set(10 * time.Minute)
		var dropped atomic.Int32
		q.Enqueue(t.Context(), staleItem(t, 1, "a", &dropped))
		q.Enqueue(t.Context(), staleItem(t, 2, "b", &dropped))
		time.Sleep(30 * time.Second)
		q.Enqueue(t.Context(), staleItem(t, 3, "c", &dropped))
		time.Sleep(30*time.Second - time.Nanosecond)
		synctest.Wait()
		if n := dropped.Load(); n != 0 {
			t.Fatalf("%d expired before their max age", n)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if st := q.Stats(); dropped.Load() != 2 || st.Expired != 2 || st.Bytes != 100 {
			t.Errorf("at a's and b's max age: %d dropped, stats %+v; want 2 expired, c's 100 bytes left", dropped.Load(), st)
		}
		time.Sleep(30 * time.Second)
		synctest.Wait()
		st := q.Stats()
		if dropped.Load() != 3 || st.Expired != 3 || st.Bytes != 0 {
			t.Errorf("at c's max age: %d dropped, stats %+v; want 3 expired, 0 bytes", dropped.Load(), st)
		}
		state, detail, fields := q.Health(t.Context())
		if state != core.StateDegraded || field(fields, "Queued actions") != "0" || field(fields, "Expired actions") != "3" {
			t.Errorf("health = %v %q %v, want paused, nothing queued, 3 expired", state, detail, fields)
		}
		if g.Until().IsZero() {
			t.Error("the reset passed already: the test proves nothing")
		}
	})
}

// TestExpireHeldAtCap: with every ready head at its class's cap, a waiting item still expires at
// its MaxAge.
func TestExpireHeldAtCap(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(expiringConfig(2, nil, map[Class]int{"ban": 1}), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		release := make(chan struct{})
		defer close(release)
		q.Enqueue(t.Context(), holdingItem(9, "ban", release))
		synctest.Wait()
		var dropped atomic.Int32
		held := staleItem(t, 1, "held", &dropped)
		held.Class = "ban"
		q.Enqueue(t.Context(), held)
		time.Sleep(maxAge - time.Second)
		synctest.Wait()
		if n := dropped.Load(); n != 0 {
			t.Fatalf("%d expired early", n)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if st := q.Stats(); dropped.Load() != 1 || st.Expired != 1 || st.Bytes != 0 {
			t.Errorf("%d dropped, stats %+v; want the held item expired at its max age", dropped.Load(), st)
		}
	})
}

// TestExpireLogged: `actions expired` is logged at info at most once a minute, with the count
// since the last line and the last item's name; Health logs what the minute held back.
func TestExpireLogged(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		logs := &logRecorder{}
		q := New(expiringConfig(1, g, nil), time.Now, slog.New(logs))
		startQueue(t, q)
		g.set(10 * time.Minute)
		var dropped atomic.Int32
		q.Enqueue(t.Context(), staleItem(t, 1, "a", &dropped)) // expires at 60 s
		time.Sleep(10 * time.Second)
		q.Enqueue(t.Context(), staleItem(t, 2, "b", &dropped)) // at 70 s
		time.Sleep(10 * time.Second)
		q.Enqueue(t.Context(), staleItem(t, 3, "c", &dropped)) // at 80 s
		time.Sleep(time.Minute)
		synctest.Wait()
		lines := logs.expiredLines()
		if len(lines) != 1 || lines[0]["expired"] != "1" || lines[0]["action"] != "a" || lines[0]["level"] != "INFO" {
			t.Fatalf("lines at 80 s = %v, want a's alone, at info", lines)
		}
		time.Sleep(39 * time.Second) // 119 s: a minute since the first line not yet passed
		q.Health(t.Context())
		if n := len(logs.expiredLines()); n != 1 {
			t.Fatalf("%d lines within the minute, want 1", n)
		}
		time.Sleep(time.Second)
		q.Health(t.Context())
		lines = logs.expiredLines()
		if len(lines) != 2 || lines[1]["expired"] != "2" || lines[1]["action"] != "c" {
			t.Errorf("lines = %v, want b and c counted in a second line naming c", lines)
		}
		if logs.count(slog.LevelWarn) != 0 {
			t.Error("expiry warned: it is no drop")
		}
	})
}

// TestExpireNever: with MaxAge 0 nothing expires, through an hour's pause, and health has no
// Expired actions field.
func TestExpireNever(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		cfg := expiringConfig(1, g, nil)
		cfg.MaxAge = 0
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		g.set(time.Hour + time.Second)
		r := &recorder{}
		q.Enqueue(t.Context(), r.item(1, "kept"))
		time.Sleep(time.Hour)
		synctest.Wait()
		if st := q.Stats(); st.Expired != 0 || st.Bytes != 100 {
			t.Errorf("stats after an hour = %+v, want nothing expired", st)
		}
		if _, _, fields := q.Health(t.Context()); slices.ContainsFunc(fields, func(f core.Field) bool { return f.Name == "Expired actions" }) {
			t.Errorf("fields = %v, want no Expired actions", fields)
		}
		time.Sleep(time.Second)
		waitFor(t, q.Settled(), "idle queue")
		if got := r.got(); !slices.Equal(got, []string{"kept"}) {
			t.Errorf("ran %v, want the item once the reset passed", got)
		}
	})
}

// TestExpireDrain: Drain expires stale items rather than run them and runs the fresh ones;
// with a reset pending it expires the stale ones before it drops what the pause holds, so they
// count as expired, not as shutdown drops.
func TestExpireDrain(t *testing.T) {
	t.Parallel()
	for _, paused := range []bool{false, true} {
		t.Run(fmt.Sprint("paused=", paused), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g := &fakeGlobal{}
				q := New(expiringConfig(actionWorkers, g, nil), time.Now, slog.New(&logRecorder{})) // not started
				var expired, shut atomic.Int32
				q.Enqueue(t.Context(), staleItem(t, 1, "stale", &expired))
				time.Sleep(maxAge + time.Second)
				r := &recorder{}
				fresh := []Item{r.item(1, "fresh1"), r.item(2, "fresh2")}
				if paused {
					g.set(time.Minute)
					fresh = []Item{pausedItem(t, 1, false, &shut), pausedItem(t, 2, false, &shut)}
				}
				for _, it := range fresh {
					q.Enqueue(t.Context(), it)
				}
				err := q.Drain(t.Context())
				st := q.Stats()
				if expired.Load() != 1 || st.Expired != 1 || st.Bytes != 0 {
					t.Errorf("expired %d, stats %+v; want the stale item expired, 0 bytes", expired.Load(), st)
				}
				if paused {
					if !errors.Is(err, errGlobalLimit) || err.Error() != "global rate limit; 2 actions dropped" ||
						shut.Load() != 2 || st.Dropped != 2 || st.Reason != "shutdown" {
						t.Errorf("drain = %v, %d dropped, stats %+v; want the 2 fresh dropped at the pause", err, shut.Load(), st)
					}
					return
				}
				if err != nil || st.Dropped != 0 {
					t.Errorf("drain = %v, stats %+v; want nil and nothing dropped", err, st)
				}
				if got := r.got(); len(got) != 2 {
					t.Errorf("ran %v, want both fresh items", got)
				}
			})
		})
	}
}

// TestExpireNoted: an expired item that is not Low and has a Subject is noted into the full
// period with kind expired and reported with it; a Low one and one without a Subject are not.
func TestExpireNoted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		cfg := expiringConfig(1, nil, nil)
		cfg.Report = r.report
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		r.mu.Lock()
		r.q = q
		r.mu.Unlock()
		low := subjectItem(11, 1)
		low.Low = true
		anon := subjectItem(12, 1)
		anon.Subject = 0
		for _, it := range []Item{subjectItem(10, 1), low, anon} {
			q.Enqueue(t.Context(), it)
		}
		time.Sleep(maxAge)
		start := time.Now()
		startQueue(t, q) // the worker's first take expires all three
		synctest.Wait()
		if st := q.Stats(); st.Expired != 3 || st.Dropped != 0 {
			t.Fatalf("stats = %+v, want 3 expired, none dropped", st)
		}
		time.Sleep(dropnote.Quiet)
		synctest.Wait()
		got := r.all()
		if len(got) != 1 {
			t.Fatalf("reports = %+v, want one", got)
		}
		full := got[0].Full
		if !slices.Equal(full.Subjects, []snowflake.ID{10}) || full.Units[expiredKind] != 1 || len(full.Units) != 1 ||
			!full.Since.Equal(start) {
			t.Errorf("full = %+v, want subject 10, 1 unit expired, since the take", full)
		}
	})
}

// TestNewValidatesMaxAge: a negative MaxAge is a programming error.
func TestNewValidatesMaxAge(t *testing.T) {
	t.Parallel()
	defer func() {
		if recover() == nil {
			t.Error("New didn't panic")
		}
	}()
	New(Config{Workers: 1, Timeout: time.Minute, MaxBytes: 1, MaxAge: -time.Second}, clock, slog.New(&logRecorder{}))
}

// TestExpireAtCut: an item that turns stale while Drain waits, behind a hung item, is expired at
// the cut, not dropped: counted Expired, left out of Drain's error, noted as expired in Full;
// the fresh item behind it is dropped at shutdown and noted in Shutdown.
func TestExpireAtCut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		cfg := expiringConfig(1, nil, nil)
		cfg.Report = r.report
		q := New(cfg, time.Now, slog.New(&logRecorder{}))
		endJob := startQueue(t, q)
		q.Enqueue(t.Context(), blockingItem(1, nil)) // runs until the cut
		synctest.Wait()
		q.Enqueue(t.Context(), subjectItem(1, 1)) // waited 60 s by the cut at 64 s
		time.Sleep(59 * time.Second)
		fresh := subjectItem(1, 1)
		fresh.Subject = 2
		q.Enqueue(t.Context(), fresh)
		endJob()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second) // the cut 5 s before
		defer cancel()
		err := q.Drain(ctx)
		if !errors.Is(err, context.DeadlineExceeded) || err.Error() != "context deadline exceeded; 1 actions dropped" {
			t.Errorf("drain = %v, want the fresh item alone dropped", err)
		}
		if st := q.Stats(); st.Expired != 1 || st.Dropped != 1 || st.Bytes != 0 {
			t.Errorf("stats = %+v, want 1 expired, 1 dropped, 0 bytes", st)
		}
		got := r.all()
		if len(got) != 1 {
			t.Fatalf("reports = %+v, want Drain's one", got)
		}
		full, shut := got[0].Full, got[0].Shutdown
		if !slices.Equal(full.Subjects, []snowflake.ID{1}) || full.Units[expiredKind] != 1 || len(full.Units) != 1 {
			t.Errorf("full = %+v, want subject 1 expired", full)
		}
		if !slices.Equal(shut.Subjects, []snowflake.ID{2}) || shut.Units["shutdown"] != 1 || len(shut.Units) != 1 {
			t.Errorf("shutdown = %+v, want subject 2 dropped", shut)
		}
	})
}

// TestExpirePauseEndsFirst: a waiting worker wakes at a reset ending before the item's MaxAge
// and runs it then.
func TestExpirePauseEndsFirst(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		q := New(expiringConfig(1, g, nil), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		g.set(30 * time.Second)
		r := &recorder{}
		q.Enqueue(t.Context(), r.item(1, "x"))
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if got := r.got(); !slices.Equal(got, []string{"x"}) || q.Stats().Expired != 0 {
			t.Errorf("ran %v, expired %d at the reset's end; want x run, nothing expired", got, q.Stats().Expired)
		}
	})
}

// TestExpireBehindRunningPaused: during a global reset, a stale item behind its key's running
// item expires at its MaxAge.
func TestExpireBehindRunningPaused(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		q := New(expiringConfig(2, g, nil), time.Now, slog.New(&logRecorder{}))
		startQueue(t, q)
		release := make(chan struct{})
		defer close(release)
		q.Enqueue(t.Context(), holdingItem(1, "", release))
		synctest.Wait()
		g.set(10 * time.Minute)
		var dropped atomic.Int32
		q.Enqueue(t.Context(), staleItem(t, 1, "behind", &dropped))
		time.Sleep(maxAge)
		synctest.Wait()
		if st := q.Stats(); dropped.Load() != 1 || st.Expired != 1 {
			t.Errorf("%d dropped, stats %+v; want the item behind the running one expired", dropped.Load(), st)
		}
	})
}

// TestExpireUnits: Expired counts the units each Drop gives up, as Dropped does: 3 for a Drop
// returning 3, none for one returning 0; the line counts the same.
func TestExpireUnits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs := &logRecorder{}
		q := New(expiringConfig(1, nil, nil), time.Now, slog.New(logs)) // not started: Drain expires
		for i, n := range []int{3, 0} {
			q.Enqueue(t.Context(), Item{Key: snowflake.ID(i + 1), Name: "batch", Run: noop, Drop: func() int { return n }})
		}
		time.Sleep(maxAge)
		if err := q.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		if st := q.Stats(); st.Expired != 3 {
			t.Errorf("expired = %d, want 3 units", st.Expired)
		}
		if lines := logs.expiredLines(); len(lines) != 1 || lines[0]["expired"] != "3" {
			t.Errorf("lines = %v, want one counting 3", lines)
		}
	})
}

// TestExpireDrainFlushesLog: Drain logs the expiries the minute held back before it returns.
func TestExpireDrainFlushesLog(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		logs := &logRecorder{}
		q := New(expiringConfig(1, g, nil), time.Now, slog.New(logs))
		endJob := startQueue(t, q)
		g.set(10 * time.Minute)
		var dropped atomic.Int32
		q.Enqueue(t.Context(), staleItem(t, 1, "a", &dropped)) // expires at 60 s, logged
		time.Sleep(10 * time.Second)
		q.Enqueue(t.Context(), staleItem(t, 2, "b", &dropped)) // at 70 s, held back
		time.Sleep(time.Minute)
		synctest.Wait()
		endJob()
		if err := q.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		lines := logs.expiredLines()
		if len(lines) != 2 || lines[1]["expired"] != "1" || lines[1]["action"] != "b" {
			t.Errorf("lines = %v, want b's logged by Drain", lines)
		}
	})
}

// TestExpireOldestFirst: items expired together, across keys, are noted (and Dropped) oldest
// first, whatever the keys' order.
func TestExpireOldestFirst(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		cfg := expiringConfig(1, nil, nil)
		cfg.Report = r.report
		q := New(cfg, time.Now, slog.New(&logRecorder{})) // not started: Drain expires them at once
		want := make([]snowflake.ID, 64)                  // past a map's first group, so its order is not the keys'
		for i := range want {
			want[i] = snowflake.ID((i*37)%64 + 1)
		}
		for _, s := range want {
			q.Enqueue(t.Context(), subjectItem(s, 1))
			time.Sleep(time.Second)
		}
		time.Sleep(maxAge)
		if err := q.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		got := r.all()
		if len(got) != 1 || !slices.Equal(got[0].Full.Subjects, want) {
			t.Errorf("reports = %+v, want Full listing %v in enqueue order", got, want)
		}
	})
}

// TestExpireSettledAfterDrop: Settled closes only once an expired item's Drop has returned and
// been counted.
func TestExpireSettledAfterDrop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		q := New(expiringConfig(1, nil, nil), time.Now, slog.New(&logRecorder{}))
		var dropped atomic.Bool
		q.Enqueue(t.Context(), Item{Key: 1, Run: noop, Drop: func() int {
			time.Sleep(time.Second) // a slow Drop: Settled must wait for it
			dropped.Store(true)
			return 1
		}})
		time.Sleep(maxAge)
		startQueue(t, q)
		<-q.Settled()
		if !dropped.Load() || q.Stats().Expired != 1 {
			t.Errorf("settled with Drop done %v, expired %d; want both", dropped.Load(), q.Stats().Expired)
		}
	})
}
