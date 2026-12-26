package host_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/events"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/host"
)

// drainer is a module with work queued past its handlers.
type drainer struct {
	name  string
	drain func(ctx context.Context) error
}

var _ core.Drainer = (*drainer)(nil)

func (m *drainer) Name() string                    { return m.name }
func (m *drainer) Drain(ctx context.Context) error { return m.drain(ctx) }

type shutdownKey struct{}

// TestShutdownDrainsAfterCalls: the host calls every Drainer once its shards and jobs have
// returned, all at once, with Shutdown's context, and returns their errors named by module.
func TestShutdownDrainsAfterCalls(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, _ := newHost(t, host.Config{Shards: 1})
		release := make(chan struct{})
		var handled, jobDone atomic.Bool
		entered := make(chan context.Context, 2)
		proceed := make(chan struct{})
		drains := func(name string, err error) *drainer {
			return &drainer{name: name, drain: func(ctx context.Context) error {
				if !handled.Load() || !jobDone.Load() {
					t.Errorf("%s drained before the handler and the job returned", name)
				}
				entered <- ctx
				<-proceed // returns only once both have entered: they run concurrently
				return err
			}}
		}
		mustRegister(t, h,
			onMessages("busy", func(context.Context, *events.GuildMessageCreate) error {
				<-release
				handled.Store(true)
				return nil
			}),
			&worker{name: "w", jobs: []core.Job{{Name: "slow", Run: func(context.Context) error {
				<-release // ignores ctx: still working when the jobs are cancelled
				jobDone.Store(true)
				return nil
			}}}},
			drains("a", nil), drains("b", errors.New("2 actions dropped")))
		start(t, h)
		h.OnEvent(msg(1, 1, 1))

		ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), shutdownKey{}, "shutdown"), 10*time.Second)
		defer cancel()
		done := make(chan error)
		go func() { done <- h.Shutdown(ctx) }()
		synctest.Wait()
		if n := len(entered); n != 0 {
			t.Fatalf("%d Drains called while the handler and the job run, want none", n)
		}
		close(release)
		synctest.Wait()
		if n := len(entered); n != 2 {
			t.Fatalf("%d Drains running at once, want both", n)
		}
		want, _ := ctx.Deadline()
		for range 2 {
			got := <-entered
			if d, _ := got.Deadline(); got.Value(shutdownKey{}) != "shutdown" || !d.Equal(want) {
				t.Errorf("Drain's context has value %v and deadline %v, want Shutdown's", got.Value(shutdownKey{}), d)
			}
		}
		close(proceed)
		err := <-done
		if err == nil || err.Error() != "drain b: 2 actions dropped" {
			t.Errorf("Shutdown = %v, want b's Drain error named", err)
		}
	})
}

// TestShutdownDrainsAfterMissedDeadline: when the shards miss the deadline, the host discards
// what they queued and still calls Drain, with the ended context, without waiting for the stuck
// call; its error joins the Drain error to the calls still running.
func TestShutdownDrainsAfterMissedDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, _ := newHost(t, host.Config{Shards: 1})
		started := make(chan struct{})
		release := make(chan struct{})
		var returned atomic.Bool
		var drainCtxErr error
		mustRegister(t, h,
			onMessages("stuck", func(context.Context, *events.GuildMessageCreate) error {
				close(started)
				<-release // ignores ctx: a stuck call
				returned.Store(true)
				return nil
			}),
			&drainer{name: "d", drain: func(ctx context.Context) error {
				if returned.Load() {
					t.Error("Drain waited for the stuck call")
				}
				drainCtxErr = ctx.Err()
				return errors.New("3 actions dropped")
			}})
		start(t, h)
		h.OnEvent(msg(1, 1, 1))
		h.OnEvent(msg(2, 1, 1)) // queued behind the stuck call
		<-started

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		deadline, _ := ctx.Deadline()
		err := h.Shutdown(ctx)
		if !time.Now().Equal(deadline) {
			t.Errorf("Shutdown returned %v after its deadline", time.Since(deadline))
		}
		if !errors.Is(drainCtxErr, context.DeadlineExceeded) {
			t.Errorf("Drain's context error = %v, want it ended at the deadline", drainCtxErr)
		}
		if !errors.Is(err, context.DeadlineExceeded) ||
			!strings.Contains(err.Error(), "still running: stuck (GuildMessageCreate)") ||
			!strings.Contains(err.Error(), "drain d: 3 actions dropped") {
			t.Errorf("Shutdown = %v, want the stuck call and d's Drain error", err)
		}
		if got := healthOf(t, h, "stuck").Host; got.Discarded != 1 {
			t.Errorf("stats = %+v, want the queued event discarded", got)
		}
		close(release)
		synctest.Wait()
	})
}

// TestShutdownDrainPanics: a panic in one Drain is logged with its stack and returned as that
// module's error; the other Drainers still run.
func TestShutdownDrainPanics(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, logs, _ := newHost(t, host.Config{})
		var ran atomic.Bool
		mustRegister(t, h,
			&drainer{name: "boom", drain: func(context.Context) error {
				panic("kaboom") //nolint:forbidigo // the panic under test
			}},
			&drainer{name: "ok", drain: func(context.Context) error {
				ran.Store(true)
				return nil
			}})
		start(t, h)
		err := h.Shutdown(t.Context())
		if err == nil || err.Error() != "drain boom: panicked: kaboom" {
			t.Errorf("Shutdown = %v, want boom's panic named", err)
		}
		if !ran.Load() {
			t.Error("the other Drainer didn't run")
		}
		recs := logs.At(slog.LevelError, "drain panicked")
		if len(recs) != 1 || recs[0].Attrs["module"] != "boom" || recs[0].Attrs["panic"] != "kaboom" ||
			!strings.Contains(recs[0].Attrs["stack"], "goroutine") {
			t.Errorf("panic logs = %+v, want one for boom with its stack", recs)
		}
	})
}

// TestShutdownGivesUpOnStuckDrainer: a Drainer that ignores its context is given up on half a
// second past the deadline and named as still running; the others' errors are kept.
func TestShutdownGivesUpOnStuckDrainer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, _ := newHost(t, host.Config{})
		release := make(chan struct{})
		mustRegister(t, h,
			&drainer{name: "stuck", drain: func(context.Context) error {
				<-release // ignores ctx
				return nil
			}},
			&drainer{name: "cut", drain: func(ctx context.Context) error {
				<-ctx.Done()
				return errors.New("1 actions dropped")
			}})
		start(t, h)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		deadline, _ := ctx.Deadline()
		err := h.Shutdown(ctx)
		if late := time.Since(deadline); late != 500*time.Millisecond {
			t.Errorf("Shutdown returned %v after its deadline, want the 500ms grace", late)
		}
		if err == nil || !strings.Contains(err.Error(), "drain stuck: still running") ||
			!strings.Contains(err.Error(), "drain cut: 1 actions dropped") {
			t.Errorf("Shutdown = %v, want stuck named as still running and cut's error", err)
		}
		close(release)
		synctest.Wait()
	})
}

// queueModule is a module whose side effects run on an actionq.Queue, as anti-spam's do.
type queueModule struct{ q *actionq.Queue }

func (m *queueModule) Name() string                    { return "queue" }
func (m *queueModule) Jobs() []core.Job                { return []core.Job{m.q.Job()} }
func (m *queueModule) Drain(ctx context.Context) error { return m.q.Drain(ctx) }

// TestShutdownReturnsByDeadlineWithQueuedWork: a Drainer with work left (an action that runs
// until cancelled, whose bookkeeping hangs, and actions waiting behind it) doesn't keep
// Shutdown past its deadline, whether the shards left Drain its time or used it all.
func TestShutdownReturnsByDeadlineWithQueuedWork(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		stuck bool // a handler ignores its context: the shards miss the deadline
	}{
		{name: "time left"},
		{name: "shards missed the deadline", stuck: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h, _, _ := newHost(t, host.Config{Shards: 1})
				q := actionq.New(actionq.Config{
					Workers: 1, MaxItems: 100, Timeout: time.Minute, Bookkeeping: 5 * time.Second,
					BacklogDepth: 50, BacklogAge: time.Minute, MaxBytes: 1 << 20,
				}, time.Now, slog.New(slog.DiscardHandler))
				handlerStarted := make(chan struct{})
				release := make(chan struct{})
				mods := []core.Module{&queueModule{q: q}}
				if tt.stuck {
					mods = append(mods, onMessages("stuck", func(context.Context, *events.GuildMessageCreate) error {
						close(handlerStarted)
						<-release
						return nil
					}))
				}
				mustRegister(t, h, mods...)
				start(t, h)
				running := make(chan struct{})
				q.Enqueue(t.Context(), actionq.Item{Key: 1, Name: "ban", Run: func(ctx context.Context) error {
					close(running)
					<-ctx.Done()
					bctx, cancel := q.Bookkeeping(ctx)
					defer cancel()
					<-bctx.Done() // a database write that never answers
					return nil
				}})
				for range 4 {
					q.Enqueue(t.Context(), actionq.Item{Key: 1, Name: "ban", Run: func(context.Context) error {
						t.Error("an action ran after the cut")
						return nil
					}})
				}
				<-running
				if tt.stuck {
					h.OnEvent(msg(1, 1, 1))
					<-handlerStarted
				}

				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				deadline, _ := ctx.Deadline()
				err := h.Shutdown(ctx)
				if late := time.Since(deadline); late > 0 {
					t.Errorf("Shutdown returned %v after its deadline", late)
				}
				if err == nil || !strings.Contains(err.Error(), "drain queue: context deadline exceeded; 4 actions dropped") {
					t.Errorf("Shutdown = %v, want the queue's 4 dropped actions", err)
				}
				if s := q.Stats(); s.Dropped != 4 || s.Reason != "shutdown" {
					t.Errorf("queue stats = %+v, want 4 dropped at shutdown", s)
				}
				close(release)
				synctest.Wait()
			})
		})
	}
}
