package levels

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// startJobs runs the module's flush and announcement jobs until the returned stop, which waits
// for them.
func startJobs(t *testing.T, m *Module) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var wg sync.WaitGroup
	for _, j := range []core.Job{job(t, m, "flush"), job(t, m, "actions")} {
		wg.Go(func() {
			if err := j.Run(ctx); err != nil {
				t.Errorf("%s job: %v", j.Name, err)
			}
		})
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	return func() {
		cancel()
		<-done
		if err := m.queue.Drain(context.WithoutCancel(ctx)); err != nil { // stops the queue's workers
			t.Errorf("announcement queue drain: %v", err)
		}
	}
}

// awardOf is user's stored XP, checked to be one award.
func awardOf(t *testing.T, db *fakeDB, user snowflake.ID) int64 {
	t.Helper()
	_, xp, _ := db.state()
	if xp[user] < 15 || xp[user] > 25 {
		t.Errorf("stored XP of %d = %d, want one award (15–25)", user, xp[user])
	}
	return xp[user]
}

func landedEqual(t *testing.T, db *fakeDB, want ...int64) {
	t.Helper()
	seq, _, landed := db.state()
	if len(landed) != len(want) {
		t.Fatalf("landed %v, want %v", landed, want)
	}
	for i := range want {
		if landed[i] != want[i] {
			t.Fatalf("landed %v, want %v", landed, want)
		}
	}
	if len(want) > 0 && seq != want[len(want)-1] {
		t.Errorf("seq = %d, want %d", seq, want[len(want)-1])
	}
}

// TestFlushEvery10s: the job flushes every 10 s, numbering batches from the stored seq + 1;
// with nothing unsaved it makes no statement.
func TestFlushEvery10s(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		stop := startJobs(t, h.m)
		defer stop()
		synctest.Wait() // the first run, at once: nothing held
		if n := h.db.transactions(); n != 0 {
			t.Fatalf("%d transactions with nothing held, want 0", n)
		}
		h.say(t, member1, chanA)
		time.Sleep(flushEvery - time.Millisecond)
		synctest.Wait()
		landedEqual(t, h.db)
		time.Sleep(time.Millisecond)
		synctest.Wait()
		landedEqual(t, h.db, 1) // the first flush loaded seq (0) and wrote batch 1
		awardOf(t, h.db, member1)
		h.say(t, member2, chanA)
		time.Sleep(flushEvery)
		synctest.Wait()
		landedEqual(t, h.db, 1, 2)
		before := h.db.transactions()
		time.Sleep(3 * flushEvery)
		synctest.Wait()
		if n := h.db.transactions(); n != before {
			t.Errorf("%d transactions with nothing unsaved, want none", n-before)
		}
		if n := len(h.logs.At(slog.LevelError, "")); n != 0 {
			t.Errorf("%d error logs, want none", n)
		}
		if hl := h.m.Health(t.Context()); hl.Worst() != core.StateOK || healthtest.Figure(&hl, "Unsaved members") != "" || healthtest.Figure(&hl, "Last save") == "never" {
			t.Errorf("health = %+v, want OK, 0 unsaved, saved", hl)
		}
	})
}

// TestFlushFailedKeptWrittenOnce: a failed flush keeps its batch, health shows its members as
// unsaved and degrades after a minute of failures, and the next run writes it once, before the
// awards that came meanwhile.
func TestFlushFailedKeptWrittenOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.say(t, member1, chanA)
		h.db.fail(faultBefore) // loading the seq fails
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		// The load failed: the batch is kept unnumbered.
		if h.m.kept == nil || h.m.kept.n != 0 || h.m.seqLoaded {
			t.Fatalf("kept %+v, loaded %v after a failed load; want the batch unnumbered, not loaded", h.m.kept, h.m.seqLoaded)
		}
		h.db.fail(faultBefore)
		if err := h.m.flush(t.Context()); err != nil { // its settle fails
			t.Fatal(err)
		}
		if h.m.kept == nil || h.m.kept.n != 0 {
			t.Fatalf("kept = %+v, want it still unnumbered", h.m.kept)
		}
		h.say(t, member1, chanA) // inside the cooldown: a message, in the buffer and the kept batch
		h.say(t, member2, chanA)
		hl := h.m.Health(t.Context())
		if hl.Worst() != core.StateOK || healthtest.Figure(&hl, "Unsaved members") != "2" || healthtest.Figure(&hl, "Last save") != "never" {
			t.Errorf("health = %+v, want OK under a minute, 2 unsaved (member 1 once), never flushed", hl)
		}
		h.db.fail(faultBefore, faultBefore, faultBefore, faultBefore, faultBefore, faultBefore)
		for range 6 {
			time.Sleep(flushEvery)
			if err := h.m.flush(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		hl = h.m.Health(t.Context())
		if hl.Worst() != core.StateDegraded || healthtest.Problems(&hl) != "XP not saved for 1m. Check the database" {
			t.Errorf("health = %+v, want Degraded, XP not saved for 1m", hl)
		}
		if n := len(h.logs.At(slog.LevelWarn, "flush failed")); n != 2 {
			t.Errorf("%d flush failed warnings over 60 s, want 2 (one a minute)", n)
		}
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		landedEqual(t, h.db, 1, 2)
		awardOf(t, h.db, member1)
		awardOf(t, h.db, member2)
		if hl := h.m.Health(t.Context()); hl.Worst() != core.StateOK || healthtest.Figure(&hl, "Unsaved members") != "" {
			t.Errorf("health = %+v, want OK, 0 unsaved", hl)
		}
	})
}

// TestFlushCommitThenError: a commit that landed but reported an error (a timed-out commit) is
// found landed by the next run and not written twice.
func TestFlushCommitThenError(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.say(t, member1, chanA)
		h.db.fail(faultNone, faultCommit) // the load, then batch 1 commits and errors
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if h.m.kept == nil || h.m.kept.n != 1 {
			t.Fatalf("kept = %+v, want batch 1", h.m.kept)
		}
		landedEqual(t, h.db, 1)
		stored := awardOf(t, h.db, member1)
		time.Sleep(flushEvery)
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		landedEqual(t, h.db, 1)
		if got := awardOf(t, h.db, member1); got != stored || h.m.kept != nil || h.m.seq != 1 {
			t.Errorf("XP %d (was %d), kept %v, seq %d; want unchanged, none, 1", got, stored, h.m.kept, h.m.seq)
		}
		if n := len(h.logs.At(slog.LevelInfo, "flush batch had landed")); n != 1 {
			t.Errorf("%d landed logs, want 1", n)
		}
		// The next award goes on as batch 2.
		time.Sleep(time.Minute)
		h.say(t, member1, chanA)
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		landedEqual(t, h.db, 1, 2)
	})
}

// TestFlushHang: a transaction that hangs is cut at 15 s and its batch kept.
func TestFlushHang(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.say(t, member1, chanA)
		h.db.fail(faultNone, faultHang)
		start := time.Now()
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took != flushTimeout || h.m.kept == nil {
			t.Fatalf("took %v, kept %v; want %v and the batch kept", took, h.m.kept, flushTimeout)
		}
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		landedEqual(t, h.db, 1)
		awardOf(t, h.db, member1)
	})
}

// TestFlushSeqMismatch: a conditional advance matching no row (the stored seq moved: a restore,
// a second instance) is logged at error, the seq reloaded and the batch renumbered on it, landing
// once; a kept batch finding a foreign seq is renumbered the same way.
func TestFlushSeqMismatch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.say(t, member1, chanA)
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		landedEqual(t, h.db, 1)
		h.db.setSeq(41)
		h.say(t, member2, chanA)
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		landedEqual(t, h.db, 1, 42)
		awardOf(t, h.db, member2)
		if n := len(h.logs.At(slog.LevelError, "flush sequence mismatch")); n != 1 {
			t.Errorf("%d mismatch errors, want 1", n)
		}
		// A kept batch against a foreign seq.
		h.say(t, member3, chanA)
		h.db.fail(faultBefore)
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if h.m.kept == nil || h.m.kept.n != 43 {
			t.Fatalf("kept = %+v, want batch 43", h.m.kept)
		}
		h.db.setSeq(7)
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		landedEqual(t, h.db, 1, 42, 8)
		awardOf(t, h.db, member3)
		if n := len(h.logs.At(slog.LevelError, "flush sequence mismatch")); n != 2 {
			t.Errorf("%d mismatch errors, want 2", n)
		}
	})
}

// TestBoundRefusesAndNotes: at the bound a new member's message counts nothing, is counted,
// degrades health for a minute and is noted; the period's notice goes to the mod log a minute
// after the last refusal, an ordinary post naming the member. Held members still earn.
func TestBoundRefusesAndNotes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, 2)
		h.say(t, member1, chanA)
		h.say(t, member2, chanA)
		h.say(t, member3, chanA)
		h.say(t, member3, chanA)
		h.say(t, member1, chanA)
		if _, ok := h.entry(member3); ok || h.m.refused.Load() != 2 {
			t.Fatalf("member 3 held %v, refused %d; want not held, 2", ok, h.m.refused.Load())
		}
		if e, _ := h.entry(member1); e.msgs != 2 {
			t.Errorf("member 1: %d messages, want 2", e.msgs)
		}
		hl := h.m.Health(t.Context())
		if hl.Worst() != core.StateDegraded || healthtest.Problems(&hl) != "Too much unsaved XP: some was lost" {
			t.Errorf("health = %+v, want Degraded, Buffer full", hl)
		}
		time.Sleep(time.Minute - time.Millisecond)
		synctest.Wait()
		if n := len(h.posts.all()); n != 0 {
			t.Fatalf("%d posts before the period closed, want 0", n)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		posts := h.posts.all()
		if len(posts) != 1 || posts[0].channel != modLog || posts[0].post.First {
			t.Fatalf("posts = %+v, want one ordinary post to the mod log", posts)
		}
		text := noticeText(posts)
		if !strings.Contains(text, "XP not recorded for 1 member") || !strings.Contains(text, member3.String()) {
			t.Errorf("notice = %q, want the title and member 3", text)
		}
		if hl := h.m.Health(t.Context()); hl.Worst() != core.StateOK {
			t.Errorf("health = %+v a minute later, want OK", hl)
		}
		if n := len(h.logs.At(slog.LevelWarn, "members with xp dropped")); n != 1 {
			t.Errorf("%d warnings, want 1", n)
		}
	})
}

// TestEviction: an entry stays while it has unsaved counts or an award inside the cooldown and
// goes at the first flush after both end.
func TestEviction(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.Now, maxHeld)
	h.say(t, member1, chanA)
	clk.Advance(flushEvery)
	if err := h.m.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e, ok := h.entry(member1); !ok || e.unsaved() {
		t.Fatalf("after the flush: %+v (held %v), want held with nothing unsaved", e, ok)
	}
	clk.Advance(time.Minute - flushEvery - time.Millisecond)
	if err := h.m.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.entry(member1); !ok {
		t.Fatal("evicted inside the cooldown")
	}
	clk.Advance(time.Millisecond)
	if err := h.m.flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.entry(member1); ok {
		t.Error("held past the cooldown with nothing unsaved")
	}
}

// TestDrain: Drain settles a kept batch (dropped when it landed, else written first) and writes
// the final batch in the same transaction.
func TestDrain(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		fault fault
		want  []int64
	}{
		{name: "kept landed", fault: faultCommit, want: []int64{1, 2}},
		{name: "kept not landed", fault: faultBefore, want: []int64{1, 2}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t, enabled(), time.Now, maxHeld)
				h.say(t, member1, chanA)
				h.db.fail(faultNone, tt.fault)
				if err := h.m.flush(t.Context()); err != nil {
					t.Fatal(err)
				}
				h.say(t, member2, chanA)
				before := h.db.transactions()
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				if err := h.m.Drain(ctx); err != nil {
					t.Fatal(err)
				}
				if n := h.db.transactions() - before; n != 1 {
					t.Errorf("%d transactions, want 1", n)
				}
				landedEqual(t, h.db, tt.want...)
				awardOf(t, h.db, member1)
				awardOf(t, h.db, member2)
				if posts := h.posts.all(); len(posts) != 0 {
					t.Errorf("posts = %+v, want none", posts)
				}
				if n := len(h.logs.At(slog.LevelError, "")); n != 0 {
					t.Errorf("%d error logs, want none", n)
				}
			})
		})
	}
}

// TestDrainDatabaseDown: when Drain's transaction fails, the members of the kept and the final
// batch are noted and posted before Drain returns, with the not-recorded period closed into the
// same post; a hung database is cut at deadline − min(5 s, remaining/2).
func TestDrainDatabaseDown(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		f    fault
		took time.Duration
	}{
		{name: "down", f: faultBefore},
		{name: "hung", f: faultHang, took: 5 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t, enabled(), time.Now, 2)
				h.say(t, member1, chanA)
				h.db.fail(faultNone, faultBefore)
				if err := h.m.flush(t.Context()); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Minute) // member 1's cooldown ends: the next flush evicts nothing unsaved
				h.say(t, member2, chanA)
				h.say(t, member3, chanA) // refused: member 1 is still held
				h.db.fail(tt.f)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				start := time.Now()
				err := h.m.Drain(ctx)
				if err == nil || (tt.f == faultBefore && !errors.Is(err, errDown)) {
					t.Fatalf("Drain = %v, want the database's error", err)
				}
				if took := time.Since(start); took != tt.took {
					t.Errorf("Drain took %v, want %v", took, tt.took)
				}
				posts := h.posts.all()
				if len(posts) != 1 || len(posts[0].post.Embeds) != 2 {
					t.Fatalf("posts = %+v, want one with two embeds", posts)
				}
				text := noticeText(posts)
				for _, want := range []string{"XP not recorded for 1 member", "XP lost for 2 members", member1.String(), member2.String(), member3.String()} {
					if !strings.Contains(text, want) {
						t.Errorf("notice lacks %q:\n%s", want, text)
					}
				}
			})
		})
	}
}

// TestFlushMessageBeforeTake: a message arriving after the run began, when nothing was held, is
// in a batch numbered on the loaded seq: on a database whose row reads 1 (a restart) a failed
// write keeps it as batch 2, which the next run writes rather than taking it for landed.
func TestFlushMessageBeforeTake(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.db.setSeq(1)
		h.m.testBeforeTake = func() {
			h.m.testBeforeTake = nil
			h.say(t, member1, chanA)
		}
		h.db.fail(faultNone, faultBefore) // the load, then the batch fails
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if h.m.kept == nil || h.m.kept.n != 2 {
			t.Fatalf("kept = %+v, want batch 2", h.m.kept)
		}
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		landedEqual(t, h.db, 2)
		awardOf(t, h.db, member1)
		if n := len(h.logs.At(slog.LevelInfo, "flush batch had landed")); n != 0 {
			t.Errorf("%d landed logs, want none", n)
		}
	})
}

// TestFlushUnnumbered: a batch whose advance matched nothing stays unnumbered when the reload
// fails or the rewrite matches nothing again: it is kept, never taken for landed, and the next run
// numbers it on the seq it reads and lands it once.
func TestFlushUnnumbered(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		faults []fault // after the first write's mismatch: the reload, the rewrite
		errs   int     // mismatch errors logged
		want   int64   // the batch it lands as
	}{
		{name: "reload fails", faults: []fault{faultNone, faultBefore}, errs: 1, want: 42},
		{name: "second mismatch", faults: []fault{faultNone, faultNone, faultBump}, errs: 2, want: 52},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t, enabled(), time.Now, maxHeld)
				h.say(t, member1, chanA)
				if err := h.m.flush(t.Context()); err != nil {
					t.Fatal(err)
				}
				h.db.setSeq(41)
				h.say(t, member2, chanA)
				h.db.fail(tt.faults...)
				if err := h.m.flush(t.Context()); err != nil {
					t.Fatal(err)
				}
				if h.m.kept == nil || h.m.kept.n != 0 || len(h.m.kept.rows) != 1 {
					t.Fatalf("kept = %+v, want member 2's batch unnumbered", h.m.kept)
				}
				if _, xp, _ := h.db.state(); xp[member2] != 0 {
					t.Fatalf("member 2 stored %d XP before the batch landed", xp[member2])
				}
				if err := h.m.flush(t.Context()); err != nil {
					t.Fatal(err)
				}
				landedEqual(t, h.db, 1, tt.want)
				awardOf(t, h.db, member2)
				if h.m.kept != nil || h.m.seq != tt.want {
					t.Errorf("kept %+v, seq %d; want none, %d", h.m.kept, h.m.seq, tt.want)
				}
				if n := len(h.logs.At(slog.LevelError, "flush sequence mismatch")); n != tt.errs {
					t.Errorf("%d mismatch errors, want %d", n, tt.errs)
				}
				if n := len(h.logs.At(slog.LevelInfo, "flush batch had landed")); n != 0 {
					t.Errorf("%d landed logs, want none", n)
				}
			})
		})
	}
}

// TestFlushCancelled: a run cut by shutdown logs at debug, not a flush failed warning, and keeps
// its batch for Drain.
func TestFlushCancelled(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.say(t, member1, chanA)
		h.db.fail(faultHang)
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		if err := h.m.flush(ctx); err != nil {
			t.Fatal(err)
		}
		if h.m.kept == nil {
			t.Fatal("the batch was not kept")
		}
		if w, d := len(h.logs.At(slog.LevelWarn, "flush failed")), len(h.logs.At(slog.LevelDebug, "flush cancelled")); w != 0 || d != 1 {
			t.Errorf("%d warnings, %d debug logs; want 0, 1", w, d)
		}
		dctx, dcancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer dcancel()
		if err := h.m.Drain(dctx); err != nil {
			t.Fatal(err)
		}
		landedEqual(t, h.db, 1)
		awardOf(t, h.db, member1)
	})
}

// TestDrainNotAcquired: when a flush run still holds the flush state at the cut, Drain notes the
// final batch's members as lost and posts them.
func TestDrainNotAcquired(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.say(t, member1, chanA)
		h.m.sem <- struct{}{} // a run holding it
		defer h.m.release()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		start := time.Now()
		if err := h.m.Drain(ctx); err == nil {
			t.Fatal("Drain = nil, want the cut")
		}
		if took := time.Since(start); took != 5*time.Second {
			t.Errorf("Drain took %v, want 5s", took)
		}
		if n := h.db.transactions(); n != 0 {
			t.Errorf("%d transactions, want none", n)
		}
		posts := h.posts.all()
		text := noticeText(posts)
		if len(posts) != 1 || !strings.Contains(text, "XP lost for 1 member") || !strings.Contains(text, member1.String()) {
			t.Errorf("posts = %q, want the lost notice naming member 1", text)
		}
	})
}

// TestDrainKeptLandedFinalFails: a kept batch found landed is not noted when the final batch's
// write in the same transaction fails; only the final batch's members are.
func TestDrainKeptLandedFinalFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), time.Now, maxHeld)
		h.say(t, member1, chanA)
		h.db.fail(faultNone, faultCommit) // batch 1 lands, reported failed
		if err := h.m.flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		h.say(t, member2, chanA)
		h.db.fail(faultAddXP)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := h.m.Drain(ctx); !errors.Is(err, errDown) {
			t.Fatalf("Drain = %v, want the database's error", err)
		}
		landedEqual(t, h.db, 1)
		text := noticeText(h.posts.all())
		if !strings.Contains(text, "XP lost for 1 member") || !strings.Contains(text, member2.String()) ||
			strings.Contains(text, member1.String()) {
			t.Errorf("notice = %q, want member 2 alone lost", text)
		}
	})
}

// TestFlushStorm: members' messages from many goroutines while flushes run, some failing,
// landing ambiguously or hitting a foreign seq: after Drain every message is stored exactly once.
func TestFlushStorm(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.Now, maxHeld)
	const (
		senders = 8
		perSend = 300
	)
	faults := make([]fault, 0, 20*6)
	for range 20 {
		faults = append(faults, faultNone, faultCommit, faultNone, faultBefore, faultBump, faultAddXP)
	}
	h.db.fail(faults...)
	stop := make(chan struct{})
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		for {
			select {
			case <-stop:
				return
			default:
			}
			clk.Advance(time.Second)
			if err := h.m.flush(t.Context()); err != nil {
				t.Error(err)
			}
			h.m.Health(t.Context())
		}
	}()
	var wg sync.WaitGroup
	for s := range senders {
		msgs := make([]*core.Message, 4)
		for i := range msgs {
			msgs[i] = &core.Message{Event: discordtest.GuildMessage(h.client, discord.Message{
				ChannelID: chanA, Author: discord.User{ID: snowflake.ID(1<<40 + s*len(msgs) + i)},
			})}
		}
		wg.Go(func() {
			for i := range perSend {
				if _, err := h.m.OnMessage(t.Context(), msgs[i%len(msgs)]); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	close(stop)
	<-flushed
	h.db.mu.Lock() // clear the faults left for Drain
	h.db.faults = nil
	h.db.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := h.m.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	h.db.mu.Lock()
	defer h.db.mu.Unlock()
	var total int64
	for _, n := range h.db.msgs {
		total += n
	}
	if total != senders*perSend || len(h.db.msgs) != senders*4 {
		t.Errorf("%d messages stored for %d members, want %d for %d", total, len(h.db.msgs), senders*perSend, senders*4)
	}
}
