package antispam

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// fakeGlobal is restlimit.Limiter's pending reset on the bubble's clock.
type fakeGlobal struct {
	mu    sync.Mutex
	until time.Time
}

func (g *fakeGlobal) Until() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.until.After(time.Now()) {
		return time.Time{}
	}
	return g.until
}

func (g *fakeGlobal) set(until time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.until = until
}

// TestGlobalPause: a global reset past the action timeout (ADR 0014 §8, a 429 storm) costs at
// most the running bans, which fail as restlimit fails them, unsent, and give back their claims;
// the rest stay queued with their claims, health says paused, and once the reset passes they
// all run.
func TestGlobalPause(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGlobal{}
		gate := make(chan struct{})
		var sent atomic.Int32
		r := &fakeREST{ban: func(ctx context.Context) error {
			select { // the call in flight when the 429 lands
			case <-gate:
			case <-ctx.Done():
				return ctx.Err()
			}
			// restlimit's Wait: a reset past the deadline fails the call at once, unsent.
			if until := g.Until(); !until.IsZero() {
				if d, ok := ctx.Deadline(); ok && until.After(d) {
					return fmt.Errorf("rest bucket: global rate limit until %s: %w", until.Format(time.RFC3339), context.DeadlineExceeded)
				}
			}
			sent.Add(1)
			return nil
		}}
		m, _ := fakeModule(r, nil, time.Now)
		m.queue = newActionQueue(m.now, actionQueueBytes, g, nil, m.log)
		startQueue(t, m.queue)
		const raiders = 20
		raid(t, m, raiders, 1, 0)
		synctest.Wait() // maxBanActions bans wait on the gate
		until := time.Now().Add(10 * time.Minute)
		g.set(until)
		close(gate)
		synctest.Wait()

		state, detail, fields := m.queue.Health(t.Context())
		if state != core.StateDegraded || !strings.HasPrefix(detail, "paused: global rate limit until ") {
			t.Errorf("health = %v %q, want Degraded paused", state, detail)
		}
		if got := field(fields, "Failed actions"); got != fmt.Sprint(maxBanActions) {
			t.Errorf("failed actions = %s, want the %d running", got, maxBanActions)
		}
		if got := field(fields, "Queued actions"); got != fmt.Sprint(raiders-maxBanActions) {
			t.Errorf("queued actions = %s, want the other %d", got, raiders-maxBanActions)
		}
		if n := sent.Load(); n != 0 {
			t.Errorf("sent %d bans during the reset, want none", n)
		}
		if st := m.queue.Stats(); st.Dropped != 0 {
			t.Errorf("dropped %d, want none: the queue keeps its items", st.Dropped)
		}
		for i := range raiders {
			_, free := m.recent.claimHoneypot(snowflake.ID(1215000000000100000+i), time.Now())
			if ran := i < maxBanActions; free != ran {
				t.Errorf("raider %d: claim free = %v, want %v", i, free, ran)
			}
		}

		time.Sleep(time.Until(until))
		<-m.queue.Settled()
		if n := sent.Load(); n != raiders-maxBanActions {
			t.Errorf("sent %d bans after the reset, want the %d kept", n, raiders-maxBanActions)
		}
		if state, detail, _ := m.queue.Health(t.Context()); strings.HasPrefix(detail, "paused") {
			t.Errorf("health after = %v %q, want no longer paused", state, detail)
		}
	})
}
