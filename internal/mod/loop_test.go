package mod

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// job is the module's job of name, as the host gets it.
func (e lockEnv) job(t *testing.T, name string) core.Job {
	t.Helper()
	jobs := e.mod.Jobs()
	i := slices.IndexFunc(jobs, func(j core.Job) bool { return j.Name == name })
	if i < 0 {
		t.Fatalf("no job %s", name)
	}
	return jobs[i]
}

// TestLoopTimes: the loops that end bans and locks look at start, when a look's wait is over and at
// a wake-up, once for several, and again after a look that was woken during it; a stop ends them at once.
func TestLoopTimes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		job  string
		wake func(*Module)
	}{
		{"unban", (*Module).signal},
		{"locks", func(m *Module) { m.locking.signal() }},
	} {
		t.Run(tt.job, func(t *testing.T) {
			t.Parallel()
			e := newLockEnv(t, false)
			run := e.job(t, tt.job).Run
			synctest.Test(t, func(t *testing.T) {
				e.mod.woken, e.mod.locking.woken = core.NewWake(), core.NewWake() // the bubble's
				start := time.Now()
				var looks []time.Duration
				// Without its own ID the bot looks at nothing and comes back after identityWait.
				e.mod.self = identityFunc(func() snowflake.ID {
					looks = append(looks, time.Since(start))
					if len(looks) == 4 {
						tt.wake(e.mod)
						tt.wake(e.mod)
					}
					return 0
				})
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error, 1)
				go func() { done <- run(ctx) }()
				half := identityWait / 2
				time.Sleep(3 * half)
				tt.wake(e.mod)
				time.Sleep(3 * half)
				cancel()
				if err := <-done; err != nil || time.Since(start) != 6*half {
					t.Errorf("ended after %v: %v", time.Since(start), err)
				}
				if want := []time.Duration{0, 2 * half, 3 * half, 5 * half, 5 * half}; !slices.Equal(looks, want) {
					t.Errorf("looks at %v, want %v", looks, want)
				}
			})
		})
	}
}

// TestLoopErrors: the database's error ends the loops, which the host then starts again; not one that
// comes with a stop.
func TestLoopErrors(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"unban", "locks"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newLockEnv(t, false)
			job := e.job(t, name)
			e.pool.Close()
			if err := job.Run(t.Context()); err == nil {
				t.Error("no error")
			}
			ctx, cancel := context.WithCancel(t.Context())
			self := e.mod.self.ID()
			e.mod.self = identityFunc(func() snowflake.ID { cancel(); return self })
			if err := job.Run(ctx); err != nil {
				t.Errorf("stopped: %v", err)
			}
		})
	}
}

// TestLockLoopDoubts: every run of the loop, the host's restart after an error too, first doubts what the
// one before may have sent.
func TestLockLoopDoubts(t *testing.T) {
	t.Parallel()
	e := newLockEnv(t, false)
	e.lock(t, general, "")
	job, self := e.job(t, "locks"), e.mod.self.ID()
	for run := range 2 {
		if _, err := e.pool.Exec(t.Context(), `UPDATE mod_channel_locks SET plan = '{}', unsure_until = NULL`); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		looks := 0
		e.mod.self = identityFunc(func() snowflake.ID {
			looks++
			if looks == 2 {
				cancel()
			}
			return self
		})
		if err := job.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM mod_channel_locks WHERE unsure_until IS NOT NULL`); n != 1 {
			t.Errorf("run %d: %d locks doubted, want 1", run+1, n)
		}
	}
}
