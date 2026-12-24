package host

import (
	"context"
	"log/slog"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
)

// Services are the Config.Modules entries of the core services this package can't ask for a label:
// everything registered that is neither a feature module nor has a settings group.
func Services() map[string]core.ModuleInfo {
	return map[string]core.ModuleInfo{
		"binding":     {Label: msgServiceBinding()},
		"logpost":     {Label: msgServiceLogpost()},
		"imagetext":   {Label: msgServiceImagetext()},
		"shadowlog":   {Label: msgServiceShadowlog()},
		"botprofile":  {Label: msgServiceBotprofile()},
		"status":      {Label: msgServiceStatus()},
		"healthcheck": {Label: msgServiceHealthcheck()},
		"permissions": {Label: msgServicePermissions()},
		"cmdsync":     {Label: msgServiceCmdsync()},
		"dashboard":   {Label: msgServiceDashboard()},
	}
}

// Health returns a row per module, in registration order, then the chain's row (with a
// chain) and the router's. A row holds what Config.Modules says of the module, its own report (OK for
// a module that isn't a Reporter, which gets 2 s to answer) and what the host measured. A module that
// dropped events in the last minute has a problem saying so (naming deletes and member events
// after a protected drop), beside its own; a call running for 10 s or more is a figure. A row's
// state is the worst of its problems.
func (h *Host) Health(ctx context.Context) []core.ModuleHealth {
	now := h.now()
	long := h.running.long(now)
	out := make([]core.ModuleHealth, 0, len(h.mods)+2)
	for _, m := range h.mods {
		flushDrops(&m.c, m.log, now, false)
		mh := core.ModuleHealth{
			Module: m.name, Label: m.info.Label, Group: m.info.Group, Mode: m.info.Mode, Host: m.c.stats(m.shards),
		}
		if r, ok := m.mod.(core.Reporter); ok {
			mh.Health = h.report(ctx, m, r)
		}
		if c, ok := long[m.name]; ok {
			mh.Health.AddGroups([]core.Group{{Title: msgHealthRunning(), Figures: []core.Figure{
				{Label: core.Literal(c.what), Value: core.At(c.since), Technical: true},
			}}})
		}
		addDrops(&mh.Health, &m.c, m.shards, now)
		mh.State = mh.Health.Worst()
		out = append(out, mh)
	}
	if h.chain != nil {
		flushDrops(&h.chain.c, h.chain.log, now, false)
		mh := core.ModuleHealth{Module: chainName, Label: msgServiceChain(), Host: h.chain.c.stats(h.chain.shards)}
		addDrops(&mh.Health, &h.chain.c, h.chain.shards, now)
		mh.State = mh.Health.Worst()
		out = append(out, mh)
	}
	router := core.ModuleHealth{Module: routerName, Label: msgServiceRouter()}
	if n := h.notFound.Load(); n > 0 {
		router.Health.Technical(msgHealthNotFound(), n)
	}
	return append(out, router)
}

// report calls the module's Health under recover with a short timeout: a panicking report
// is Down, not a crash.
func (h *Host) report(ctx context.Context, m *module, r core.Reporter) (hl core.Health) {
	ctx, cancel := h.withTimeout(ctx, reportTimeout)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			m.log.ErrorContext(ctx, "health report panicked", slog.Any("panic", p))
			hl = core.Health{Problems: []core.Problem{{State: core.StateDown, Text: core.MsgHealthNoStatus()}}}
		}
	}()
	return r.Health(ctx)
}

// addDrops adds a problem to hl for a minute after a drop; after a protected drop it names what
// is being lost: deletes and member events for an owner of both classes, whose content gave them
// the reserve, server events for an owner of protected ones alone (cmdsync's).
func addDrops(hl *core.Health, c *counters, s *shards, now time.Time) {
	dropped, prot := c.dropping(now)
	if !dropped {
		return
	}
	text := msgHealthDropped()
	switch {
	case prot && s != nil && s.reserve:
		text = msgHealthDroppedContent()
	case prot:
		text = msgHealthDroppedGuild()
	}
	hl.Add(core.Problem{State: core.StateDegraded, Text: text})
}
