package dropnote_test

import (
	"log/slog"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/dropnote"
)

// recorder collects the reports a Period's timer hands to OnClose, with the time of each.
type recorder struct {
	mu      sync.Mutex
	reports []dropnote.Report
	at      []time.Time
}

func (r *recorder) onClose(rep dropnote.Report) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reports = append(r.reports, rep)
	r.at = append(r.at, time.Now())
}

func (r *recorder) get() ([]dropnote.Report, []time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.reports), slices.Clone(r.at)
}

func ids(from, to int) []snowflake.ID {
	out := make([]snowflake.ID, 0, to-from+1)
	for i := from; i <= to; i++ {
		out = append(out, snowflake.ID(i))
	}
	return out
}

// TestQuietMinute: a period opens on the first Note and reports once, a minute after the last.
func TestQuietMinute(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		p := dropnote.NewPeriod(dropnote.Options{OnClose: r.onClose})
		start := time.Now()
		p.Note("queue full", 2, 7)
		time.Sleep(30 * time.Second)
		p.Note("queue full", 1, 8)
		time.Sleep(time.Minute - time.Nanosecond)
		synctest.Wait()
		if reps, _ := r.get(); len(reps) != 0 {
			t.Fatalf("reported %+v before the quiet minute", reps)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		reps, at := r.get()
		if len(reps) != 1 {
			t.Fatalf("%d reports, want 1", len(reps))
		}
		got := reps[0]
		if !got.Since.Equal(start) || !got.Last.Equal(start.Add(30*time.Second)) ||
			!at[0].Equal(start.Add(90*time.Second)) {
			t.Errorf("since %v last %v at %v, want 0 s, 30 s and 90 s after %v", got.Since, got.Last, at[0], start)
		}
		if !slices.Equal(got.Subjects, []snowflake.ID{7, 8}) || got.Distinct != 2 || got.Capped ||
			!maps.Equal(got.Units, map[string]int64{"queue full": 3}) {
			t.Errorf("report = %+v", got)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if reps, _ := r.get(); len(reps) != 1 {
			t.Errorf("%d reports an hour on, want still 1", len(reps))
		}
	})
}

// TestMaxSpan: drops less than a minute apart keep a period open until 10 minutes after it
// opened.
func TestMaxSpan(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		p := dropnote.NewPeriod(dropnote.Options{OnClose: r.onClose})
		start := time.Now()
		for i := range 12 { // at 0, 50, …, 550 s
			if i > 0 {
				time.Sleep(50 * time.Second)
			}
			p.Note("k", 1, 0)
		}
		time.Sleep(time.Until(start.Add(dropnote.MaxSpan)) - time.Nanosecond)
		synctest.Wait()
		if reps, _ := r.get(); len(reps) != 0 {
			t.Fatalf("reported %+v before 10 minutes", reps)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		reps, _ := r.get()
		if len(reps) != 1 || reps[0].Units["k"] != 12 || !reps[0].Last.Equal(start.Add(550*time.Second)) {
			t.Errorf("reports = %+v, want one of 12 drops at 10 minutes", reps)
		}
	})
}

// TestSpacing: drops 61 s apart for an hour give a report at the first quiet minute and then at
// least 10 minutes apart, at most 6 in the hour, every drop in exactly one report.
func TestSpacing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		p := dropnote.NewPeriod(dropnote.Options{OnClose: r.onClose})
		start := time.Now()
		const drops = 60 // at 0, 61, …, 3599 s
		for i := range drops {
			if i > 0 {
				time.Sleep(61 * time.Second)
			}
			p.Note("k", 1, snowflake.ID(i+1))
		}
		time.Sleep(time.Hour) // let the last period close
		synctest.Wait()
		reps, at := r.get()
		if len(reps) == 0 || !at[0].Equal(start.Add(time.Minute)) {
			t.Fatalf("first report at %v, want a minute after %v", at, start)
		}
		inHour, total := 0, int64(0)
		for i, rep := range reps {
			if at[i].Before(start.Add(time.Hour)) {
				inHour++
			}
			if i > 0 {
				if gap := at[i].Sub(at[i-1]); gap < dropnote.Spacing {
					t.Errorf("reports %d and %d %v apart, want at least %v", i-1, i, gap, dropnote.Spacing)
				}
				if !rep.Since.After(reps[i-1].Last) {
					t.Errorf("report %d starts at %v, not after report %d's last drop %v", i, rep.Since, i-1, reps[i-1].Last)
				}
			}
			total += rep.Units["k"]
			if int64(rep.Distinct) != rep.Units["k"] {
				t.Errorf("report %d: %d subjects for %d drops", i, rep.Distinct, rep.Units["k"])
			}
		}
		if inHour > 6 {
			t.Errorf("%d reports in the hour, want at most 6", inHour)
		}
		if total != int64(drops) {
			t.Errorf("reports hold %d drops, want the %d noted", total, drops)
		}
	})
}

// TestHold: a Hold in the future keeps a period open past its quiet minute; the timer re-arms
// for it, also when the hold moves later.
func TestHold(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		start := time.Now()
		var mu sync.Mutex
		until := start.Add(5 * time.Minute)
		hold := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return until
		}
		p := dropnote.NewPeriod(dropnote.Options{OnClose: r.onClose, Hold: hold})
		p.Note("k", 1, 1)
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		if reps, _ := r.get(); len(reps) != 0 {
			t.Fatalf("reported %+v while held", reps)
		}
		mu.Lock()
		until = start.Add(7 * time.Minute)
		mu.Unlock()
		time.Sleep(3*time.Minute - time.Nanosecond)
		synctest.Wait()
		if reps, _ := r.get(); len(reps) != 0 {
			t.Fatalf("reported %+v before the extended hold", reps)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		reps, at := r.get()
		if len(reps) != 1 || !at[0].Equal(start.Add(7*time.Minute)) {
			t.Errorf("reports %+v at %v, want one at the hold's end", reps, at)
		}
	})
}

// TestRecheck: a hold that moved earlier takes effect at Recheck: the timer set for the later
// one is re-armed, and the period reports at its close time as now known; one timer stays
// armed. With no period open, Recheck does nothing.
func TestRecheck(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		start := time.Now()
		var mu sync.Mutex
		until := start.Add(10 * time.Minute)
		hold := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return until
		}
		p := dropnote.NewPeriod(dropnote.Options{OnClose: r.onClose, Hold: hold})
		p.Recheck()
		if n := dropnote.Timers(p); n != 0 {
			t.Fatalf("%d timers after Recheck with none open, want 0", n)
		}
		p.Note("k", 1, 1)
		time.Sleep(2 * time.Minute)
		mu.Lock()
		until = start.Add(3 * time.Minute)
		mu.Unlock()
		p.Recheck()
		if n := dropnote.Timers(p); n != 1 {
			t.Errorf("%d timers after Recheck, want 1", n)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		reps, at := r.get()
		if len(reps) != 1 || !at[0].Equal(start.Add(3*time.Minute)) {
			t.Errorf("reports %+v at %v, want one at the earlier hold's end", reps, at)
		}
		if n := dropnote.Timers(p); n != 0 {
			t.Errorf("%d timers after the report, want 0", n)
		}
	})
	// A timer that fired as Recheck ran is left to re-arm itself: no second timer.
	t.Run("timer fired", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			var r recorder
			start := time.Now()
			var mu sync.Mutex
			until := start.Add(10 * time.Minute)
			hold := func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				return until
			}
			p := dropnote.NewPeriod(dropnote.Options{OnClose: r.onClose, Hold: hold})
			p.Note("k", 1, 1)
			fire := dropnote.FireLater(p)
			mu.Lock()
			until = start.Add(3 * time.Minute)
			mu.Unlock()
			p.Recheck()
			if n := dropnote.Timers(p); n != 1 {
				t.Errorf("%d timers after Recheck beside a fired timer, want only it", n)
			}
			fire() // reads the earlier hold and re-arms for it
			if n := dropnote.Timers(p); n != 1 {
				t.Errorf("%d timers after the fired timer re-armed, want 1", n)
			}
			time.Sleep(time.Hour)
			synctest.Wait()
			reps, at := r.get()
			if len(reps) != 1 || !at[0].Equal(start.Add(3*time.Minute)) {
				t.Errorf("reports %+v at %v, want one at the earlier hold's end", reps, at)
			}
		})
	})
}

// TestSubjects: subjects are deduplicated and listed in first-drop order, the first 100;
// Distinct is exact to 10 000 and Capped past it; Forget removes a held subject, and the 101st
// is then listed.
func TestSubjects(t *testing.T) {
	t.Parallel()
	p := dropnote.NewPeriod(dropnote.Options{})
	for i := 1; i <= dropnote.MaxSubjects; i++ {
		p.Note("k", 1, snowflake.ID(i))
		p.Note("k", 1, snowflake.ID(i)) // a repeat counts its units only
	}
	rep, ok := p.Close()
	if !ok || rep.Distinct != dropnote.MaxSubjects || rep.Capped || !slices.Equal(rep.Subjects, ids(1, 100)) ||
		rep.Units["k"] != 2*dropnote.MaxSubjects {
		t.Fatalf("at the cap: ok %v, distinct %d, capped %v, units %v, listed %v", ok, rep.Distinct, rep.Capped, rep.Units, rep.Subjects)
	}

	// Listed in the order first dropped, not by ID.
	for _, id := range []snowflake.ID{30, 10, 20, 10} {
		p.Note("k", 1, id)
	}
	if got, _ := p.Close(); !slices.Equal(got.Subjects, []snowflake.ID{30, 10, 20}) {
		t.Errorf("listed %v, want first-drop order", got.Subjects)
	}

	for i := 1; i <= dropnote.MaxSubjects+5; i++ {
		p.Note("k", 1, snowflake.ID(i))
	}
	p.Forget(1)
	p.Forget(dropnote.MaxSubjects + 3) // never stored
	rep, _ = p.Close()
	if rep.Distinct != dropnote.MaxSubjects-1 || !rep.Capped || !slices.Equal(rep.Subjects, ids(2, 101)) ||
		rep.Units["k"] != dropnote.MaxSubjects+5 {
		t.Errorf("past the cap, one forgotten: distinct %d, capped %v, units %v, listed %v…", rep.Distinct, rep.Capped,
			rep.Units, rep.Subjects[:3])
	}

	// A subject forgotten and dropped again is listed by its new first drop.
	p.Note("k", 1, 1)
	p.Note("k", 1, 2)
	p.Forget(1)
	p.Note("k", 1, 1)
	if got, _ := p.Close(); !slices.Equal(got.Subjects, []snowflake.ID{2, 1}) {
		t.Errorf("listed %v, want 2 then 1", got.Subjects)
	}
}

// TestAllForgotten: a period whose subjects were all forgotten still reports, with none and its
// units.
func TestAllForgotten(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		p := dropnote.NewPeriod(dropnote.Options{OnClose: r.onClose})
		p.Note("queue full", 1, 1)
		p.Note("queue bytes full", 2, 2)
		p.Forget(1)
		p.Forget(2)
		time.Sleep(dropnote.Quiet)
		synctest.Wait()
		reps, _ := r.get()
		if len(reps) != 1 || reps[0].Distinct != 0 || len(reps[0].Subjects) != 0 ||
			!maps.Equal(reps[0].Units, map[string]int64{"queue full": 1, "queue bytes full": 2}) {
			t.Errorf("reports = %+v, want one with no subjects and both units", reps)
		}
	})
}

// TestUnits: units are counted per kind; subject 0 counts there only.
func TestUnits(t *testing.T) {
	t.Parallel()
	p := dropnote.NewPeriod(dropnote.Options{})
	p.Note("GuildMessageDelete", 1, 0)
	p.Note("GuildMessageDelete", 1, 0)
	p.Note("GuildMemberLeave", 1, 0)
	p.Note("shutdown", 3, 5)
	rep, ok := p.Close()
	want := map[string]int64{"GuildMessageDelete": 2, "GuildMemberLeave": 1, "shutdown": 3}
	if !ok || !maps.Equal(rep.Units, want) || rep.Distinct != 1 || !slices.Equal(rep.Subjects, []snowflake.ID{5}) {
		t.Errorf("report = %+v, want units %v and subject 5 only", rep, want)
	}
}

// TestClose: Close returns the open period's report regardless of spacing and Hold, and its timer
// then reports nothing; with none open it returns false.
func TestClose(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		start := time.Now()
		p := dropnote.NewPeriod(dropnote.Options{
			OnClose: r.onClose,
			Hold:    func() time.Time { return start.Add(time.Hour) },
		})
		if _, ok := p.Close(); ok {
			t.Error("Close with none open = true")
		}
		p.Note("k", 1, 1)
		rep, ok := p.Close()
		if !ok || rep.Units["k"] != 1 || !slices.Equal(rep.Subjects, []snowflake.ID{1}) {
			t.Errorf("Close = %+v, %v; want the open period", rep, ok)
		}
		// Just after a report, under the hold: Close still ends the next period at once.
		time.Sleep(time.Second)
		p.Note("k", 4, 2)
		rep, ok = p.Close()
		if !ok || rep.Units["k"] != 4 {
			t.Errorf("second Close = %+v, %v", rep, ok)
		}
		if _, ok := p.Close(); ok {
			t.Error("Close after Close = true")
		}
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if reps, _ := r.get(); len(reps) != 0 {
			t.Errorf("the timer reported %+v after Close", reps)
		}
	})
}

// TestStaleTimer: Close stops the period's timer; a timer that fired just as Close stopped it
// finds a newer period open and does nothing to it (no early close, no second timer), and the new
// period reports once, at its own time.
func TestStaleTimer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		p := dropnote.NewPeriod(dropnote.Options{OnClose: r.onClose})
		start := time.Now()
		p.Note("k", 1, 1)
		old := dropnote.Seq(p)
		time.Sleep(10 * time.Second)
		if _, ok := p.Close(); !ok {
			t.Fatal("Close = false")
		}
		if n := dropnote.Timers(p); n != 0 {
			t.Errorf("%d timers armed after Close, want it stopped", n)
		}
		time.Sleep(40 * time.Second)
		p.Note("k", 1, 2) // at 50 s: may close at 10 s + Spacing
		time.Sleep(20 * time.Second)
		dropnote.Fire(p, old)
		if reps, _ := r.get(); len(reps) != 0 {
			t.Fatalf("the old period's timer reported %+v", reps)
		}
		if n := dropnote.Timers(p); n != 1 {
			t.Errorf("%d timers armed after the old period's fired, want 1: it must not re-arm for the new period", n)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		reps, at := r.get()
		if len(reps) != 1 || !slices.Equal(reps[0].Subjects, []snowflake.ID{2}) ||
			!at[0].Equal(start.Add(10*time.Second+dropnote.Spacing)) {
			t.Errorf("reports %+v at %v, want the new period once, at 10 minutes after Close", reps, at)
		}
	})
}

// TestOnCloseReenters: OnClose runs without the Period's lock, so it may Note and Forget; the
// Note opens the next period.
func TestOnCloseReenters(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		var p *dropnote.Period
		var calls atomic.Int32
		p = dropnote.NewPeriod(dropnote.Options{OnClose: func(rep dropnote.Report) {
			if calls.Add(1) == 1 {
				p.Note("again", 1, 9)
				p.Forget(9)
			}
			r.onClose(rep)
		}})
		start := time.Now()
		p.Note("k", 1, 1)
		time.Sleep(time.Hour)
		synctest.Wait()
		reps, at := r.get()
		if len(reps) != 2 || reps[1].Units["again"] != 1 || reps[1].Distinct != 0 ||
			!at[1].Equal(start.Add(dropnote.Quiet+dropnote.Spacing)) {
			t.Errorf("reports %+v at %v, want the first and then the one OnClose opened, spaced", reps, at)
		}
	})
}

// TestCloseWaitsForTimerReport: a Close that runs after the timer took its report and before
// OnClose returned waits for OnClose, so when it finds no period open the report has been
// delivered (the host's Shutdown relies on it). The timer is run by hand and held in that gap
// by the hook. Outside synctest: Close then blocks on a mutex, which synctest doesn't count as
// durably blocked. Close gets a short real-time grace to return early, which it may only do
// without the fix; with it the test can't fail, however the goroutines are scheduled.
func TestCloseWaitsForTimerReport(t *testing.T) {
	t.Parallel()
	var now atomic.Int64
	var reported atomic.Bool
	p := dropnote.NewPeriod(dropnote.Options{
		Now:     func() time.Time { return time.Unix(now.Load(), 0) },
		OnClose: func(dropnote.Report) { reported.Store(true) },
	})
	inGap, release := make(chan struct{}), make(chan struct{})
	dropnote.SetBeforeReport(p, func() {
		close(inGap)
		<-release
	})
	p.Note("k", 1, 1)
	now.Add(int64(2 * dropnote.Quiet / time.Second))
	fired := make(chan struct{})
	go func() {
		defer close(fired)
		dropnote.Fire(p, dropnote.Seq(p))
	}()
	<-inGap // the timer took the report; OnClose hasn't run

	type result struct{ open, reported bool }
	closed := make(chan result, 1)
	go func() {
		_, open := p.Close()
		closed <- result{open: open, reported: reported.Load()}
	}()
	select {
	case got := <-closed:
		t.Fatalf("Close returned (open %v) while the timer's report was undelivered", got.open)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	got := <-closed
	<-fired
	if got.open || !got.reported {
		t.Errorf("Close returned open %v with the report delivered %v; want no period open and the report delivered",
			got.open, got.reported)
	}
}

// TestTimerPanics: a panic in Hold (or Now) when the timer fires is logged and the timer re-armed
// a minute later, so the period still closes.
func TestTimerPanics(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		var logs syncBuilder
		var holds atomic.Int32
		p := dropnote.NewPeriod(dropnote.Options{
			OnClose: r.onClose,
			Hold: func() time.Time {
				if holds.Add(1) == 2 { // the first call arms the timer; the second is its firing
					panic("boom") //nolint:forbidigo // the panic under test
				}
				return time.Time{}
			},
			Log: slog.New(slog.NewTextHandler(&logs, nil)),
		})
		start := time.Now()
		p.Note("k", 1, 1)
		time.Sleep(time.Hour)
		synctest.Wait()
		if s := logs.String(); !strings.Contains(s, "drop period timer panicked") || !strings.Contains(s, "stack=") {
			t.Errorf("logs = %s, want the panic with its stack", s)
		}
		reps, at := r.get()
		if len(reps) != 1 || !at[0].Equal(start.Add(2*dropnote.Quiet)) {
			t.Errorf("reports %+v at %v, want one a minute after the panic", reps, at)
		}
	})
}

// TestConcurrent: Note, Forget, the timer and Close from many goroutines report every unit in
// exactly one period (run with -race).
func TestConcurrent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var r recorder
		p := dropnote.NewPeriod(dropnote.Options{OnClose: r.onClose})
		var closedMu sync.Mutex
		var closed []dropnote.Report
		const writers, notes = 8, 400
		var wg sync.WaitGroup
		for w := range writers {
			wg.Go(func() {
				for i := range notes {
					id := snowflake.ID(w*notes + i%50 + 1)
					p.Note("k", 1, id)
					if i%3 == 0 {
						p.Forget(id)
					}
					time.Sleep(time.Duration(w+1) * 7 * time.Second)
				}
			})
		}
		done := make(chan struct{})
		closer := sync.WaitGroup{}
		closer.Go(func() {
			for {
				select {
				case <-done:
					return
				case <-time.After(23 * time.Minute):
				}
				if rep, ok := p.Close(); ok {
					closedMu.Lock()
					closed = append(closed, rep)
					closedMu.Unlock()
				}
			}
		})
		wg.Wait()
		close(done)
		closer.Wait()
		if rep, ok := p.Close(); ok {
			closed = append(closed, rep)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		reps, _ := r.get()
		var total int64
		for _, rep := range slices.Concat(reps, closed) {
			if rep.Units["k"] == 0 {
				t.Errorf("an empty report: %+v", rep)
			}
			total += rep.Units["k"]
		}
		if total != writers*notes {
			t.Errorf("reports hold %d units, want %d", total, writers*notes)
		}
		if len(reps) == 0 || len(closed) == 0 {
			t.Errorf("%d timer reports and %d closed, want both paths exercised", len(reps), len(closed))
		}
	})
}

// TestOnClosePanics: a panicking OnClose is recovered and logged; the Period goes on.
func TestOnClosePanics(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var logs syncBuilder
		var calls atomic.Int32
		p := dropnote.NewPeriod(dropnote.Options{
			OnClose: func(dropnote.Report) {
				calls.Add(1)
				panic("boom") //nolint:forbidigo // the panic under test
			},
			Log: slog.New(slog.NewTextHandler(&logs, nil)),
		})
		p.Note("k", 1, 1)
		time.Sleep(time.Minute)
		synctest.Wait()
		if s := logs.String(); !strings.Contains(s, "drop report panicked") || !strings.Contains(s, "stack=") {
			t.Errorf("logs = %s, want the panic with its stack", s)
		}
		p.Note("k", 1, 1)
		time.Sleep(dropnote.Spacing)
		synctest.Wait()
		if n := calls.Load(); n != 2 {
			t.Errorf("OnClose called %d times, want 2", n)
		}
	})
}

// TestMemory: a period holding 10 000 subjects takes at most 512 KiB of heap. Not parallel, so
// no other test's allocations land in the measurement.
func TestMemory(t *testing.T) { //nolint:paralleltest // measures the heap: a parallel test's allocations would count
	p := dropnote.NewPeriod(dropnote.Options{})
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := 1; i <= dropnote.MaxSubjects+1000; i++ {
		p.Note("queue bytes full", 3, snowflake.ID(1<<62+i))
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	held := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("a period at %d subjects holds %d KiB", dropnote.MaxSubjects, held>>10)
	if held > 512<<10 {
		t.Errorf("a period at %d subjects holds %d bytes, want at most 512 KiB", dropnote.MaxSubjects, held)
	}
	if rep, _ := p.Close(); rep.Distinct != dropnote.MaxSubjects || !rep.Capped {
		t.Errorf("distinct %d, capped %v", rep.Distinct, rep.Capped)
	}
}

// syncBuilder is a strings.Builder safe for the timer's goroutine and the test's.
type syncBuilder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuilder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuilder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
