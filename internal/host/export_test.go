package host

import (
	"context"
	"reflect"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// SetClock replaces the host's clock (drop warnings, Degraded, job backoff reset).
func SetClock(h *Host, now func() time.Time) { h.now = now }

// SetSleep replaces the wait between job restarts.
func SetSleep(h *Host, sleep func(ctx context.Context, d time.Duration) error) { h.sleep = sleep }

// SetWithTimeout replaces how the host bounds calls, so tests can see each timeout.
func SetWithTimeout(h *Host, f func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc)) {
	h.withTimeout = f
}

// ShardOf is the shard a key goes to among n.
func ShardOf(k snowflake.ID, n int) int { return shardOf(k, n) }

// SleepCtx is the default wait between job restarts.
func SleepCtx(ctx context.Context, d time.Duration) error { return sleepCtx(ctx, d) }

// Sizer returns the estimator the host runs on each event, with its own type cache.
func Sizer() func(ev any) int64 {
	s := &sizer{}
	return s.size
}

// EventMax is each supported event's largest estimate, by name.
func EventMax() map[string]int64 {
	out := make(map[string]int64)
	for _, info := range supportedEvents() {
		out[info.name] = info.max
	}
	return out
}

// SetSize replaces the host's event size estimate.
func SetSize(h *Host, size func(ev any) int64) { h.size = size }

// MaxVisits is one estimate's visit budget.
const MaxVisits = maxVisits

// Visits is how many nodes an unbudgeted walk of ev visits.
func Visits(ev any) int {
	const unbounded = 1 << 40
	s := &sizer{}
	w := &walker{s: s, left: unbounded}
	v := reflect.ValueOf(ev)
	w.walk(v, s.info(v.Type()), 0)
	return unbounded - w.left
}
