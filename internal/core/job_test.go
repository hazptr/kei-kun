package core_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
)

// TestLoop: when the steps run, and how the loop ends. Step n returns waits[n], then a minute.
func TestLoop(t *testing.T) {
	t.Parallel()
	errStep := errors.New("step failed")
	const second = time.Second
	for _, tt := range []struct {
		name    string
		waits   []time.Duration
		took    time.Duration // by each step
		wakes   []time.Duration
		failAt  time.Duration // the step that ends then fails; 0 none
		stop    time.Duration
		steps   []time.Duration
		end     time.Duration
		wantErr error
	}{
		{name: "now, then after each wait", waits: []time.Duration{second, 3 * second}, stop: 10 * second, steps: []time.Duration{0, second, 4 * second}, end: 10 * second},
		{name: "at once without a wait", waits: []time.Duration{0, -second}, stop: second, steps: []time.Duration{0, 0, 0}, end: second},
		{name: "woken", wakes: []time.Duration{second}, stop: 62 * second, steps: []time.Duration{0, second, 61 * second}, end: 62 * second},
		{
			name: "woken twice during a step", took: 5 * second, wakes: []time.Duration{second, 2 * second}, stop: 20 * second,
			steps: []time.Duration{0, 5 * second}, end: 20 * second,
		},
		{
			name: "woken during a step without a wait", waits: []time.Duration{0}, took: 5 * second, wakes: []time.Duration{second}, stop: 20 * second,
			steps: []time.Duration{0, 5 * second, 10 * second}, end: 20 * second,
		},
		{name: "an error", waits: []time.Duration{second}, failAt: second, stop: 5 * second, steps: []time.Duration{0, second}, end: second, wantErr: errStep},
		{name: "stopped during a step, which ends first", took: 5 * second, stop: second, steps: []time.Duration{0}, end: 5 * second},
		{name: "an error at the stop", took: 5 * second, failAt: 5 * second, stop: second, steps: []time.Duration{0}, end: 5 * second},
		{name: "stopped before", stop: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				start, w := time.Now(), core.NewWake()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tt.stop == 0 {
					cancel()
				}
				time.AfterFunc(tt.stop, cancel)
				for _, at := range tt.wakes {
					time.AfterFunc(at, w.Signal)
				}
				var steps []time.Duration
				err := core.Loop(ctx, w, func(context.Context) (time.Duration, error) {
					steps = append(steps, time.Since(start))
					time.Sleep(tt.took)
					if tt.failAt != 0 && time.Since(start) == tt.failAt {
						return 0, errStep
					}
					if n := len(steps); n <= len(tt.waits) {
						return tt.waits[n-1], nil
					}
					return time.Minute, nil
				})
				if !errors.Is(err, tt.wantErr) || time.Since(start) != tt.end {
					t.Errorf("ended after %v: %v, want after %v: %v", time.Since(start), err, tt.end, tt.wantErr)
				}
				if !slices.Equal(steps, tt.steps) {
					t.Errorf("steps at %v, want %v", steps, tt.steps)
				}
			})
		})
	}
}

// TestWake: signals before a look are one, and none blocks.
func TestWake(t *testing.T) {
	t.Parallel()
	w := core.NewWake()
	for range 3 {
		w.Signal()
	}
	if len(w) != 1 {
		t.Errorf("%d signals wait, want 1", len(w))
	}
}
