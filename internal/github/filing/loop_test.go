package filing

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
)

// runUntil runs j and ends it at the service's n-th look at the clock.
func (e *env) runUntil(j core.Job, n int) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.t.Context())
	defer cancel()
	e.s.Now = func() time.Time {
		n--
		if n == 0 {
			cancel()
		}
		return e.clk.now()
	}
	if err := j.Run(ctx); err != nil {
		e.t.Errorf("%s stopped: %v", j.Name, err)
	}
}

// TestJobErrors: the database's error ends the jobs, which the host then starts again.
func TestJobErrors(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.pool.Close()
	for _, j := range []core.Job{e.s.Job(), e.s.SendJob()} {
		if err := j.Run(t.Context()); err == nil {
			t.Errorf("%s: no error", j.Name)
		}
	}
}

// TestJobRestarts: a job started again begins anew: it reads the stored forms and drops what is old, and
// has what was being sent looked for.
func TestJobRestarts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ready()
	e.file(alice, "Broken")
	job, send := e.s.Job(), e.s.SendJob()
	for range 2 {
		e.sql(`INSERT INTO github_filing_blocks (guild_id, user_id, until, reason, blocked_by, blocked_at) VALUES ($1, 5, $2, 'spam', 6, $2)`,
			int64(testGuild), e.clk.now().Add(-time.Hour))
		e.s.mu.Lock()
		e.s.forms = nil
		e.s.mu.Unlock()
		e.runUntil(job, 3) // the step's, the drop's and the next
		var blocks int
		if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM github_filing_blocks`).Scan(&blocks); err != nil {
			t.Fatal(err)
		}
		if blocks != 0 || len(e.s.parsedForms()) == 0 {
			t.Errorf("%d old blocks, %d forms", blocks, len(e.s.parsedForms()))
		}
		e.sql(`UPDATE github_filings SET status = 'sending', attempt_at = $1, search_from = $1`, e.clk.now())
		e.runUntil(send, 1)
		e.wantState("Broken", "unclear")
	}
}

// TestJobWaits: the job waits a second at least, whatever is due.
func TestJobWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	looks, last, waited := 0, time.Now(), false
	e.s.Now = func() time.Time { // each look finds the next step long due
		looks++
		waited = waited || time.Since(last) >= time.Second
		if last = time.Now(); waited || looks == 100 {
			cancel()
		}
		return e.clk.now().Add(time.Duration(looks) * 2 * checkEvery)
	}
	if err := e.s.Job().Run(ctx); err != nil || !waited {
		t.Errorf("waited %t in %d looks: %v", waited, looks, err)
	}
}

// TestJobKicked: each kick has a job look at once; the clock stands still, so nothing else does.
func TestJobKicked(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		job  func(*Service) core.Job
		kick func(*Service)
	}{
		{(*Service).Job, (*Service).kick},
		{(*Service).SendJob, (*Service).kickSend},
	} {
		e := newEnv(t)
		var reads atomic.Int64
		e.s.Now = func() time.Time { reads.Add(1); return e.clk.now() }
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- tt.job(e.s).Run(ctx) }()
		for kick := range 30 { // more than the reads of the first step, which may answer the first
			before := reads.Load()
			tt.kick(e.s)
			for range 2000 {
				if reads.Load() > before {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if reads.Load() == before {
				t.Fatalf("%s: not looked at kick %d", tt.job(e.s).Name, kick+1)
			}
		}
		stop()
		if err := <-done; err != nil {
			t.Errorf("job ended with %v", err)
		}
	}
}
