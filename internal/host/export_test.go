package host

import (
	"context"
	"reflect"
	"time"

	"github.com/disgoorg/disgo/events"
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
func Sizer() func(ev any) int64 { return newSizer().Of }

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

// Visits is how many nodes an unbudgeted estimate of ev visits.
func Visits(ev any) int { return newSizer().Visits(ev) }

// HasDropPeriod reports whether the module named name records its protected drops (ADR 0014
// G17): only a core.DropObserver with subscriptions does.
func HasDropPeriod(h *Host, name string) bool {
	for _, m := range h.mods {
		if m.name == name {
			return m.notes != nil
		}
	}
	return false
}

// ProtectedDrop returns the host's push of a GuildMessageDelete for the module named name, on
// shard key 1, as the gateway loop runs it. Once that shard is full, each call is the
// protected drop path: counted, warned at most once a minute and noted in the drop period.
func ProtectedDrop(h *Host, name string) func() {
	var m *module
	for _, mod := range h.mods {
		if mod.name == name {
			m = mod
		}
	}
	info := h.events[reflect.TypeFor[*events.GuildMessageDelete]()]
	it := item{t: func() {}, size: 64}
	return func() { h.push(m.shards, &m.c, m.log, m.notes, 1, it, info) }
}
