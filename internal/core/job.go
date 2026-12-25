package core

import (
	"context"
	"time"
)

// Job is a background job a Worker runs for the process lifetime.
type Job struct {
	// Name is unique within the module; it names the job in logs and shutdown errors.
	Name string
	// Run works until ctx ends. An error or panic earlier restarts it with backoff (1 s
	// doubling to 1 min); nil earlier means done.
	Run func(ctx context.Context) error
}

// Every runs fn now, then waits interval() between runs. interval is read before each wait,
// so a changed setting applies from the next run; one of at most zero counts as a second. An
// error from fn ends Run with that error, and the host restarts it with backoff.
func Every(name string, interval func() time.Duration,
	fn func(ctx context.Context) error,
) Job {
	return Job{Name: name, Run: func(ctx context.Context) error {
		for {
			if err := fn(ctx); err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			d := interval()
			if d <= 0 {
				d = time.Second
			}
			t := time.NewTimer(d)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil
			case <-t.C:
			}
		}
	}}
}

// Wake is a signal for a job that waits, as in Loop. Several sent before the job takes it are one.
type Wake chan struct{}

// NewWake returns a Wake without a signal.
func NewWake() Wake { return make(Wake, 1) }

// Signal ends the job's wait, or its next one. It never blocks.
func (w Wake) Signal() {
	select {
	case w <- struct{}{}:
	default: // one is waiting already
	}
}

// Loop runs step now, and again after the wait it returned or at w's signal; at once when the wait is at
// most zero. A signal during a step isn't lost. It ends with nil when ctx does, whatever step returned then,
// and with an error of step otherwise. A Job calls it in its Run, where the state of one run is kept.
func Loop(ctx context.Context, w Wake, step func(ctx context.Context) (time.Duration, error)) error {
	for ctx.Err() == nil {
		wait, err := step(ctx)
		if ctx.Err() != nil {
			return nil //nolint:nilerr // a stop, not a failure
		}
		if err != nil {
			return err
		}
		if wait <= 0 {
			continue
		}
		select {
		case <-ctx.Done():
		case <-w:
		case <-time.After(wait):
		}
	}
	return nil
}
