package actionq

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/dropnote"
)

// The drop reports of ADR 0014 G5b: the subjects of protected items the queue dropped, in a
// period per bound drop and one for shutdown. Each test runs in a synctest bubble, so the
// periods' timers and the queue's clock are one.

// reports records each Config.Report call. Each call also reads the queue's stats, which
// deadlocks if Report is called with the queue's lock held.
type reports struct {
	mu   sync.Mutex
	q    *Queue
	got  []DropReport
	errs []error // each call's context's error when called
}

func (r *reports) report(ctx context.Context, d DropReport) {
	r.mu.Lock()
	q := r.q
	r.mu.Unlock()
	if q != nil {
		q.Stats()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, d)
	r.errs = append(r.errs, ctx.Err())
}

func (r *reports) all() []DropReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

// ctxErrs is each call's context's error.
func (r *reports) ctxErrs() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.errs)
}

// newReportQueue is a queue of workers workers, maxItems slots and maxBytes, reporting to r and
// paused by g (nil: never), on the bubble's clock.
func newReportQueue(workers, maxItems int, maxBytes int64, g GlobalLimit, r *reports, log *slog.Logger) *Queue {
	// Timeout is past every wait in these tests, so no item's timeout fires with a period's timer.
	cfg := Config{
		Workers: workers, MaxItems: maxItems, Timeout: time.Hour, Bookkeeping: 5 * time.Second,
		BacklogDepth: 500, BacklogAge: backlogAge, MaxBytes: maxBytes, Global: g,
	}
	if r != nil {
		cfg.Report = r.report
	}
	q := New(cfg, time.Now, log)
	if r != nil {
		r.mu.Lock()
		r.q = q
		r.mu.Unlock()
	}
	return q
}

// subjectItem is an item for subject, keyed by it, of size bytes, whose Run does nothing.
func subjectItem(subject snowflake.ID, size int64) Item {
	return Item{Key: subject, Subject: subject, Name: "ban", Size: size, Run: func(context.Context) error { return nil }}
}

// blockingItem is an item for subject that runs until release is closed or its context ends.
func blockingItem(subject snowflake.ID, release <-chan struct{}) Item {
	return Item{Key: subject, Subject: subject, Name: "ban", Size: 1, Run: func(ctx context.Context) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}}
}

// sorted is ids sorted.
func sorted(ids []snowflake.ID) []snowflake.ID {
	s := slices.Clone(ids)
	slices.Sort(s)
	return s
}

// listed is the subjects of every part of every report, in order.
func listed(rs []DropReport) []snowflake.ID {
	var ids []snowflake.ID
	for i := range rs {
		ids = append(ids, rs[i].Full.Subjects...)
		ids = append(ids, rs[i].Shutdown.Subjects...)
	}
	return ids
}

// TestReportFull: protected items with a subject dropped at queue full and at queue bytes full
// are reported in Full once their period closes, a minute after the last drop: listed once each
// in the order first dropped, the units per reason, on a context that isn't cancelled, without
// the queue's lock; nothing is reported before, and Drain then has nothing left to report.
func TestReportFull(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		maxItems int
		maxBytes int64
	}{
		{"queue full", 3, 1 << 20},
		{"queue bytes full", 1000, 300},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := &reports{}
				q := newReportQueue(1, tt.maxItems, tt.maxBytes, nil, r, slog.New(&logRecorder{}))
				for s := range snowflake.ID(3) { // not started: they wait
					q.Enqueue(t.Context(), subjectItem(s+1, 100))
				}
				start := time.Now()
				dropped := 0
				drop := func(s snowflake.ID) {
					it := subjectItem(s, 100)
					it.Drop = func() int { dropped++; return 1 }
					q.Enqueue(t.Context(), it)
				}
				drop(10)
				time.Sleep(30 * time.Second)
				drop(11)
				drop(10)
				if st := q.Stats(); st.ProtectedReason != tt.name || dropped != 3 {
					t.Fatalf("drops at %q, %d Drop calls; want %q and 3", st.ProtectedReason, dropped, tt.name)
				}
				time.Sleep(dropnote.Quiet - time.Second)
				synctest.Wait()
				if got := r.all(); len(got) != 0 {
					t.Fatalf("reported %+v before the quiet minute", got)
				}
				time.Sleep(time.Second)
				synctest.Wait()
				got := r.all()
				if len(got) != 1 {
					t.Fatalf("reports = %+v, want one", got)
				}
				full := got[0].Full
				if !slices.Equal(full.Subjects, []snowflake.ID{10, 11}) || full.Distinct != 2 || full.Capped ||
					full.Units[tt.name] != 3 || len(full.Units) != 1 {
					t.Errorf("full = %+v, want 10 and 11, 3 units at %q", full, tt.name)
				}
				if !full.Since.Equal(start) || !full.Last.Equal(start.Add(30*time.Second)) {
					t.Errorf("span %v to %v, want %v to 30 s later", full.Since, full.Last, start)
				}
				if !got[0].Shutdown.Since.IsZero() {
					t.Errorf("shutdown part %+v outside Drain", got[0].Shutdown)
				}
				if errs := r.ctxErrs(); errs[0] != nil {
					t.Errorf("report context: %v, want not cancelled", errs[0])
				}
				if err := q.Drain(t.Context()); err != nil {
					t.Fatal(err)
				}
				if n := len(r.all()); n != 1 {
					t.Errorf("reports after Drain = %d, want still one: nothing was left", n)
				}
			})
		})
	}
}

// TestReportSkips: a Low item, a refused Charge and an item without a Subject are not
// reported, nor is anything with Report nil; with nothing recorded neither the timer nor Drain
// calls Report.
func TestReportSkips(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		report bool
		drop   func(t *testing.T, q *Queue)
	}{
		{"low item", true, func(t *testing.T, q *Queue) {
			t.Helper()
			it := subjectItem(10, 1)
			it.Low = true
			q.Enqueue(t.Context(), it)
		}},
		{"refused charge", true, func(t *testing.T, q *Queue) {
			t.Helper()
			if q.Charge(t.Context(), 1<<30, false) {
				t.Error("charge admitted")
			}
		}},
		{"no subject", true, func(t *testing.T, q *Queue) {
			t.Helper()
			it := subjectItem(10, 1)
			it.Subject = 0
			q.Enqueue(t.Context(), it)
		}},
		{"report nil", false, func(t *testing.T, q *Queue) {
			t.Helper()
			q.Enqueue(t.Context(), subjectItem(10, 1))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := &reports{}
				var rep *reports
				if tt.report {
					rep = r
				}
				q := newReportQueue(1, 2, 1<<20, nil, rep, slog.New(&logRecorder{}))
				q.Enqueue(t.Context(), subjectItem(1, 1))
				q.Enqueue(t.Context(), subjectItem(2, 1)) // full, and the low share too
				before := q.Stats().Dropped
				tt.drop(t, q)
				if q.Stats().Dropped != before+1 {
					t.Fatalf("dropped %d, want one more than %d", q.Stats().Dropped, before)
				}
				time.Sleep(time.Hour)
				synctest.Wait()
				if err := q.Drain(t.Context()); err != nil {
					t.Fatal(err)
				}
				if got := r.all(); len(got) != 0 {
					t.Errorf("reports = %+v, want none", got)
				}
				if !tt.report && (q.full != nil || q.shutdown != nil) {
					t.Error("periods built without Report")
				}
			})
		})
	}
}

// TestReportForgetsAdmitted: a dropped subject whose later item is admitted is taken off the
// open period; a Low item admitted for a subject doesn't take it off.
func TestReportForgetsAdmitted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		q := newReportQueue(1, 4, 1<<20, nil, r, slog.New(&logRecorder{}))
		for s := range snowflake.ID(4) {
			q.Enqueue(t.Context(), subjectItem(s+1, 1))
		}
		for _, s := range []snowflake.ID{10, 11, 12} {
			q.Enqueue(t.Context(), subjectItem(s, 1))
		}
		for range 4 { // the slots free, as workers taking the items would leave them
			q.mu.Lock()
			it, ok := q.nextLocked(q.now())
			q.mu.Unlock()
			if !ok {
				t.Fatal("nothing to take")
			}
			q.finish(&it)
		}
		q.Enqueue(t.Context(), subjectItem(10, 1)) // admitted: forgotten
		low := subjectItem(11, 1)
		low.Low = true
		q.Enqueue(t.Context(), low) // admitted, but low: not forgotten
		if q.Stats().Dropped != 3 {
			t.Fatalf("dropped %d, want the 3 earlier drops only", q.Stats().Dropped)
		}
		time.Sleep(dropnote.Quiet)
		synctest.Wait()
		got := r.all()
		if len(got) != 1 {
			t.Fatalf("reports = %+v, want one", got)
		}
		if full := got[0].Full; !slices.Equal(full.Subjects, []snowflake.ID{11, 12}) || full.Distinct != 2 ||
			full.Units["queue full"] != 3 {
			t.Errorf("full = %+v, want 11 and 12 (10 admitted again), the 3 units kept", full)
		}
		if err := q.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

// TestReportHeldByGlobal: with a global reset pending, the full period stays open past its quiet
// minute (the timer re-arming) and reports once the reset has passed, collecting what drops
// meanwhile.
func TestReportHeldByGlobal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		r := &reports{}
		q := newReportQueue(1, 2, 1<<20, g, r, slog.New(&logRecorder{}))
		startQueue(t, q)
		until := g.set(4 * time.Minute)
		synctest.Wait()
		q.Enqueue(t.Context(), subjectItem(1, 1))
		q.Enqueue(t.Context(), subjectItem(2, 1)) // paused: they wait, the queue is full
		q.Enqueue(t.Context(), subjectItem(10, 1))
		time.Sleep(2 * time.Minute)
		q.Enqueue(t.Context(), subjectItem(11, 1))
		time.Sleep(2*time.Minute - time.Second) // 1 s before the reset, past both quiet minutes
		synctest.Wait()
		if got := r.all(); len(got) != 0 {
			t.Fatalf("reported %+v while the reset was pending", got)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		got := r.all()
		if len(got) != 1 {
			t.Fatalf("reports = %+v, want one once the reset passed", got)
		}
		if !time.Now().Equal(until) {
			t.Errorf("reported at %v, want at the reset %v", time.Now(), until)
		}
		if full := got[0].Full; !slices.Equal(full.Subjects, []snowflake.ID{10, 11}) {
			t.Errorf("full = %+v, want 10 and 11", full)
		}
	})
}

// TestReportShutdown: shutdown drops from the cut, from the pause at Drain, from runOne after
// the context ended and from Enqueue after close are reported in Shutdown, by one call before
// Drain returns, on a context that isn't cancelled even when Drain's has ended; items
// cancelled at the cut and low items are not listed, and Drain returns by its deadline.
func TestReportShutdown(t *testing.T) {
	t.Parallel()
	t.Run("cut", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &reports{}
			q := newReportQueue(1, 100, 1<<20, nil, r, slog.New(&logRecorder{}))
			endJob := startQueue(t, q)
			q.Enqueue(t.Context(), blockingItem(1, nil)) // runs until the cut cancels it
			synctest.Wait()
			q.Enqueue(t.Context(), subjectItem(2, 1))
			q.Enqueue(t.Context(), subjectItem(3, 1))
			low := subjectItem(4, 1)
			low.Low = true
			q.Enqueue(t.Context(), low)
			none := subjectItem(5, 1)
			none.Subject = 0
			q.Enqueue(t.Context(), none)
			endJob()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := q.Drain(ctx); err == nil {
				t.Error("drain = nil, want the waiting items dropped")
			}
			if ctx.Err() != nil {
				t.Error("Drain returned after its deadline")
			}
			got := r.all()
			if len(got) != 1 {
				t.Fatalf("reports when Drain returned = %+v, want one", got)
			}
			sh := got[0].Shutdown
			if s := sorted(sh.Subjects); !slices.Equal(s, []snowflake.ID{2, 3}) || sh.Distinct != 2 || sh.Units["shutdown"] != 2 {
				t.Errorf("shutdown = %+v, want 2 and 3: not the cut item 1, the low 4 or the subjectless", sh)
			}
			if !got[0].Full.Since.IsZero() {
				t.Errorf("full = %+v, want none", got[0].Full)
			}
		})
	})
	t.Run("pause at Drain", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			g := &fakeGlobal{}
			r := &reports{}
			q := newReportQueue(1, 100, 1<<20, g, r, slog.New(&logRecorder{}))
			endJob := startQueue(t, q)
			g.set(time.Hour)
			synctest.Wait()
			q.Enqueue(t.Context(), subjectItem(2, 1))
			q.Enqueue(t.Context(), subjectItem(3, 1))
			endJob()
			if err := q.Drain(t.Context()); err == nil {
				t.Error("drain = nil, want the waiting items dropped at the pause")
			}
			if got := r.all(); len(got) != 1 || !slices.Equal(sorted(got[0].Shutdown.Subjects), []snowflake.ID{2, 3}) {
				t.Errorf("reports = %+v, want one listing 2 and 3", got)
			}
		})
	})
	t.Run("runOne after the context ended", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &reports{}
			q := newReportQueue(1, 100, 1<<20, nil, r, slog.New(&logRecorder{}))
			q.Enqueue(t.Context(), subjectItem(2, 1))
			q.Enqueue(t.Context(), subjectItem(3, 1))
			ended, cancel := context.WithCancel(t.Context())
			cancel()
			q.mu.Lock()
			it, _ := q.nextLocked(q.now())
			q.mu.Unlock()
			q.runOne(ended, &it) // as a worker whose context ended after it took the item
			q.finish(&it)
			if err := q.Drain(t.Context()); err != nil { // runs 3
				t.Fatal(err)
			}
			if got := r.all(); len(got) != 1 || !slices.Equal(got[0].Shutdown.Subjects, []snowflake.ID{2}) {
				t.Errorf("reports = %+v, want one listing 2", got)
			}
		})
	})
	t.Run("Enqueue after close", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &reports{}
			q := newReportQueue(1, 100, 1<<20, nil, r, slog.New(&logRecorder{}))
			endJob := startQueue(t, q)
			release := make(chan struct{})
			q.Enqueue(t.Context(), blockingItem(1, release))
			synctest.Wait()
			endJob()
			drained := make(chan error)
			go func() { drained <- q.Drain(t.Context()) }()
			synctest.Wait() // Drain waits on the running item
			q.Enqueue(t.Context(), subjectItem(9, 1))
			synctest.Wait()
			if got := r.all(); len(got) != 0 {
				t.Fatalf("reported %+v before Drain's end", got)
			}
			close(release)
			if err := <-drained; err != nil {
				t.Fatal(err)
			}
			if got := r.all(); len(got) != 1 || !slices.Equal(got[0].Shutdown.Subjects, []snowflake.ID{9}) {
				t.Errorf("reports = %+v, want one listing 9", got)
			}
		})
	})
	t.Run("Drain's context ended", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &reports{}
			q := newReportQueue(1, 100, 1<<20, nil, r, slog.New(&logRecorder{}))
			q.Enqueue(t.Context(), subjectItem(2, 1))
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := q.Drain(ctx); err == nil {
				t.Error("drain = nil, want the item dropped")
			}
			if errs := r.ctxErrs(); len(errs) != 1 || errs[0] != nil {
				t.Errorf("report contexts' errors = %v, want one call, not cancelled", errs)
			}
		})
	})
}

// TestReportDrainRace: a bound drop whose refusal was decided before Drain began but noted
// after it set closed (Enqueue releases the lock to run Drop) is in Drain's report, in Full.
func TestReportDrainRace(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		q := newReportQueue(1, 1, 1<<20, nil, r, slog.New(&logRecorder{}))
		endJob := startQueue(t, q)
		release := make(chan struct{})
		q.Enqueue(t.Context(), blockingItem(1, release))
		synctest.Wait()
		q.Enqueue(t.Context(), subjectItem(2, 1)) // waits: the queue is full
		endJob()
		drained := make(chan error, 1)
		raced := subjectItem(10, 1)
		raced.Drop = func() int { // refused at queue full; Drain begins before it is noted
			go func() { drained <- q.Drain(t.Context()) }()
			synctest.Wait()
			q.mu.Lock()
			closed := q.closed
			q.mu.Unlock()
			if !closed {
				t.Error("Drain didn't begin")
			}
			return 1
		}
		q.Enqueue(t.Context(), raced)
		close(release)
		if err := <-drained; err != nil {
			t.Fatal(err)
		}
		got := r.all()
		if len(got) != 1 || !slices.Equal(got[0].Full.Subjects, []snowflake.ID{10}) || got[0].Full.Units["queue full"] != 1 {
			t.Errorf("reports = %+v, want Drain's listing 10 in Full", got)
		}
	})
}

// TestReportTimerDuringDrain: the full period's timer firing while Drain waits reports what
// it held, and Drain's report holds only what came after: each subject in exactly one report.
// When Drain ends first, its report holds the full period and the timer reports nothing.
func TestReportTimerDuringDrain(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		waitFor time.Duration // how long Drain waits on the running item
		reports int
	}{
		{"timer first", 2 * time.Minute, 2},
		{"Drain first", 10 * time.Second, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				r := &reports{}
				q := newReportQueue(1, 1, 1<<20, nil, r, slog.New(&logRecorder{}))
				endJob := startQueue(t, q)
				release := make(chan struct{})
				q.Enqueue(t.Context(), blockingItem(1, release))
				synctest.Wait()
				q.Enqueue(t.Context(), subjectItem(2, 1))
				for _, s := range []snowflake.ID{10, 11} {
					q.Enqueue(t.Context(), subjectItem(s, 1)) // queue full
				}
				endJob()
				drained := make(chan error, 1)
				go func() { drained <- q.Drain(t.Context()) }()
				synctest.Wait()
				q.Enqueue(t.Context(), subjectItem(12, 1)) // after close: shutdown
				time.Sleep(tt.waitFor)
				close(release)
				if err := <-drained; err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Hour) // any timer left fires
				synctest.Wait()
				got := r.all()
				if len(got) != tt.reports {
					t.Fatalf("reports = %+v, want %d", got, tt.reports)
				}
				if ids := sorted(listed(got)); !slices.Equal(ids, []snowflake.ID{10, 11, 12}) {
					t.Errorf("listed %v, want 10, 11 and 12 once each", ids)
				}
				if last := got[len(got)-1]; !slices.Equal(last.Shutdown.Subjects, []snowflake.ID{12}) {
					t.Errorf("Drain's report %+v, want 12 in Shutdown", last)
				}
			})
		})
	}
}

// TestReportAfterDrain: a drop after Drain reported (an Enqueue from a handler the host gave up
// on) is counted and logged at warn with its key, subject and reason, and reports nothing.
func TestReportAfterDrain(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		logs := &logRecorder{}
		q := newReportQueue(1, 100, 1<<20, nil, r, slog.New(logs))
		if err := q.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		it := subjectItem(10, 1)
		it.Key = 7
		q.Enqueue(t.Context(), it)
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := r.all(); len(got) != 0 {
			t.Errorf("reports = %+v, want none", got)
		}
		if st := q.Stats(); st.Protected != 1 || st.ProtectedReason != "shutdown" {
			t.Errorf("stats = %+v, want the drop counted", st)
		}
		logs.mu.Lock()
		defer logs.mu.Unlock()
		var found map[string]string
		for i := range logs.records {
			if rec := logs.records[i]; rec.Message == "action dropped after drop report" && rec.Level == slog.LevelWarn {
				found = attrs(rec)
			}
		}
		if found["key"] != "7" || found["subject"] != "10" || found["reason"] != "shutdown" {
			t.Errorf("warning = %v, want key 7, subject 10, reason shutdown", found)
		}
	})
}

// TestReportMemory: both periods at 10 000 subjects (a raid of 20 000 distinct members dropped
// at the bound, then as many at shutdown) take at most 512 KiB of heap each, and report
// Capped. Not parallel, so no other test's allocations land in the measurement.
func TestReportMemory(t *testing.T) { //nolint:paralleltest // measures the heap: a parallel test's allocations would count
	r := &reports{}
	q := newReportQueue(1, 1, 1<<20, nil, r, slog.New(slog.DiscardHandler))
	q.Enqueue(t.Context(), subjectItem(1, 1))
	var before, mid, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range dropnote.MaxSubjects + 100 {
		q.Enqueue(t.Context(), subjectItem(snowflake.ID(1<<62+i), 1))
	}
	runtime.GC()
	runtime.ReadMemStats(&mid)
	q.mu.Lock()
	q.closed = true // as Drain begins: what is refused now drops at shutdown
	q.mu.Unlock()
	for i := range dropnote.MaxSubjects + 100 {
		q.Enqueue(t.Context(), subjectItem(snowflake.ID(1<<61+i), 1))
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	full := int64(mid.HeapAlloc) - int64(before.HeapAlloc)
	shut := int64(after.HeapAlloc) - int64(mid.HeapAlloc)
	t.Logf("full period %d KiB, shutdown period %d KiB at %d subjects", full>>10, shut>>10, dropnote.MaxSubjects)
	if full > 512<<10 || shut > 512<<10 {
		t.Errorf("periods hold %d and %d bytes, want at most 512 KiB each", full, shut)
	}
	rep, ok := q.closePeriods()
	if !ok || rep.Full.Distinct != dropnote.MaxSubjects || !rep.Full.Capped || rep.Shutdown.Distinct != dropnote.MaxSubjects ||
		!rep.Shutdown.Capped || len(rep.Full.Subjects) != dropnote.Listed {
		t.Errorf("full %d capped %v, shutdown %d capped %v", rep.Full.Distinct, rep.Full.Capped,
			rep.Shutdown.Distinct, rep.Shutdown.Capped)
	}
}

// TestReportJobContext: a full period the timer closes after the job's context ended (shutdown
// begun) but before Drain reports on a context that isn't cancelled.
func TestReportJobContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		q := newReportQueue(1, 1, 1<<20, nil, r, slog.New(&logRecorder{}))
		endJob := startQueue(t, q)
		release := make(chan struct{})
		defer close(release)
		q.Enqueue(t.Context(), blockingItem(1, release))
		synctest.Wait()
		q.Enqueue(t.Context(), subjectItem(2, 1))
		q.Enqueue(t.Context(), subjectItem(10, 1)) // queue full
		endJob()
		time.Sleep(dropnote.Quiet)
		synctest.Wait()
		got, errs := r.all(), r.ctxErrs()
		if len(got) != 1 || !slices.Equal(got[0].Full.Subjects, []snowflake.ID{10}) || errs[0] != nil {
			t.Errorf("reports = %+v, errors %v; want one listing 10 on a live context", got, errs)
		}
	})
}

// TestReportUnits: the units an item's Drop gives up are what is noted for its reason.
func TestReportUnits(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &reports{}
		q := newReportQueue(1, 1, 1<<20, nil, r, slog.New(&logRecorder{}))
		q.Enqueue(t.Context(), subjectItem(1, 1))
		it := subjectItem(10, 1)
		it.Drop = func() int { return 3 }
		q.Enqueue(t.Context(), it)
		time.Sleep(dropnote.Quiet)
		synctest.Wait()
		if got := r.all(); len(got) != 1 || got[0].Full.Units["queue full"] != 3 || q.Stats().Protected != 3 {
			t.Errorf("reports = %+v, protected %d; want 3 units at queue full", got, q.Stats().Protected)
		}
		if err := q.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

// TestDrainWaitsForTimerReport: Drain returns only after a report the full period's timer is
// delivering has returned, and closes the periods without the queue's lock, so that report can
// still read the queue: each report reaches the module before Drain returns, none after.
func TestDrainWaitsForTimerReport(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var (
			mu      sync.Mutex
			events  []string
			q       *Queue
			entered = make(chan struct{})
			release = make(chan struct{})
		)
		first := true
		report := func(_ context.Context, d DropReport) {
			mu.Lock()
			timer := first // the first report is the timer's
			first = false
			mu.Unlock()
			if timer {
				close(entered)
				<-release
				q.Stats() // takes the queue's lock: deadlocks if Drain closes under it
			}
			mu.Lock()
			defer mu.Unlock()
			events = append(events, fmt.Sprintf("report %v %v", d.Full.Subjects, d.Shutdown.Subjects))
		}
		q = New(Config{
			Workers: 1, MaxItems: 1, Timeout: time.Hour, Bookkeeping: 5 * time.Second,
			BacklogDepth: 500, BacklogAge: backlogAge, MaxBytes: 1 << 20, Report: report,
		}, time.Now, slog.New(&logRecorder{}))
		q.Enqueue(t.Context(), subjectItem(1, 1))
		q.Enqueue(t.Context(), subjectItem(10, 1)) // queue full
		time.Sleep(dropnote.Quiet)
		<-entered                                  // the timer took its report and is delivering it
		q.Enqueue(t.Context(), subjectItem(11, 1)) // a new period, for Drain
		drained := make(chan error, 1)
		go func() { drained <- q.Drain(t.Context()) }()
		// Drain blocks on a mutex (dropnote's firing), which synctest.Wait doesn't count as
		// blocked: spin until Drain has set reported and let go of the lock, then give it time
		// to return if it wouldn't wait.
		for reported := false; !reported; {
			runtime.Gosched()
			q.mu.Lock()
			reported = q.reported
			q.mu.Unlock()
		}
		for range 1000 {
			runtime.Gosched()
		}
		select {
		case err := <-drained:
			t.Fatalf("Drain returned (%v) while the timer's report was in flight", err)
		default:
		}
		close(release)
		if err := <-drained; err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		got := slices.Clone(events)
		mu.Unlock()
		if want := []string{"report [10] []", "report [11] []"}; !slices.Equal(got, want) {
			t.Errorf("reports when Drain returned = %q, want %q", got, want)
		}
	})
}
