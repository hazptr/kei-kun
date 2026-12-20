package host

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
)

// Health returns a row per module, in registration order, then the chain's row (with a
// chain) and the router's. A row holds the module's own report (OK for a module that isn't a
// Reporter, which gets 2 s to answer) and what the host measured. A module that dropped events
// in the last minute is at least Degraded (its detail naming deletes and member events after
// a protected drop); a call running for 10 s or more is shown as a field. A row's Mode is the
// module's Config.Modes entry.
func (h *Host) Health(ctx context.Context) []core.ModuleHealth {
	now := h.now()
	long := h.running.long(now)
	out := make([]core.ModuleHealth, 0, len(h.mods)+2)
	for _, m := range h.mods {
		flushDrops(&m.c, m.log, now, false)
		mh := core.ModuleHealth{Module: m.name, Mode: m.mode, Host: m.c.stats(m.shards)}
		if r, ok := m.mod.(core.Reporter); ok {
			mh.Health = h.report(ctx, m, r)
		}
		if c, ok := long[m.name]; ok {
			mh.Health.Fields = append(mh.Health.Fields, core.Field{
				Name:  "Running",
				Value: fmt.Sprintf("%s for %d s", c.what, int64(now.Sub(c.since).Seconds())),
			})
		}
		degrade(&mh.Health, &m.c, m.shards, now)
		out = append(out, mh)
	}
	if h.chain != nil {
		flushDrops(&h.chain.c, h.chain.log, now, false)
		mh := core.ModuleHealth{Module: chainName, Host: h.chain.c.stats(h.chain.shards)}
		degrade(&mh.Health, &h.chain.c, h.chain.shards, now)
		out = append(out, mh)
	}
	out = append(out, core.ModuleHealth{Module: routerName, Health: core.Health{Fields: []core.Field{
		{Name: "Not found", Value: strconv.FormatInt(h.notFound.Load(), 10)},
	}}})
	return out
}

// report calls the module's Health under recover with a short timeout: a panicking report
// is Down, not a crash.
func (h *Host) report(ctx context.Context, m *module, r core.Reporter) (hl core.Health) {
	ctx, cancel := h.withTimeout(ctx, reportTimeout)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			m.log.ErrorContext(ctx, "health report panicked", slog.Any("panic", p))
			hl = core.Health{State: core.StateDown, Detail: "health report panicked"}
		}
	}()
	return r.Health(ctx)
}

// degrade makes hl at least Degraded for a minute after a drop; after a protected drop the
// detail names what is being lost: deletes and member events for an owner of both classes,
// whose content gave them the reserve, protected events for an owner of protected ones alone
// (cmdsync's guild events).
func degrade(hl *core.Health, c *counters, s *shards, now time.Time) {
	dropped, prot := c.dropping(now)
	if !dropped {
		return
	}
	hl.State = max(hl.State, core.StateDegraded)
	if hl.Detail != "" {
		return
	}
	hl.Detail = "queue full, dropping events"
	switch {
	case prot && s != nil && s.reserve:
		hl.Detail = "queue full, dropping deletes and member events"
	case prot:
		hl.Detail = "queue full, dropping protected events"
	}
}
