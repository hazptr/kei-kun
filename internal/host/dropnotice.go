package host

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dropnote"
)

// Drop notices (ADR 0014 G17): an owner whose module is a core.DropObserver gets a dropnote
// period that counts its protected drops per event type, and is told of each period when its
// timer closes it, and once more at Shutdown with what is still open and what was discarded.
// The host neither reads settings nor posts: what the notice says and where is the module's.

// observe gives m a drop period when its module is a core.DropObserver with subscriptions;
// other owners record nothing.
func (h *Host) observe(m *module) {
	o, ok := m.mod.(core.DropObserver)
	if !ok || m.shards == nil {
		return
	}
	m.notes = dropnote.NewPeriod(dropnote.Options{
		Now:     func() time.Time { return h.now() },
		OnClose: func(r dropnote.Report) { h.notify(m, o, eventDrops(r, 0)) },
		Log:     m.log,
	})
}

// eventDrops is the notice for a closed period and a discard count; a zero report gives only
// the count.
func eventDrops(r dropnote.Report, discarded int64) core.EventDrops {
	return core.EventDrops{Since: r.Since, Last: r.Last, Events: r.Units, Discarded: discarded}
}

// notify calls o under recover, on the module context without its cancellation: the call
// outlives Shutdown's cancelling of it, and a module may only hand the notice off.
func (h *Host) notify(m *module, o core.DropObserver, d core.EventDrops) {
	ctx := context.WithoutCancel(h.base)
	defer func() {
		if p := recover(); p != nil {
			m.c.panics.Add(1)
			m.log.LogAttrs(ctx, slog.LevelError, "drop notice panicked", slog.Any("panic", p),
				slog.String("stack", string(debug.Stack())))
		}
	}()
	o.EventsDropped(ctx, d)
}

// noticeAtShutdown closes each observing owner's period and tells its module, synchronously,
// what the period held and how many events were discarded, if either is nonzero. Shutdown
// calls it once the shards have returned or been discarded, before Drain.
func (h *Host) noticeAtShutdown() {
	for _, m := range h.mods {
		if m.notes == nil {
			continue
		}
		r, open := m.notes.Close()
		discarded := m.c.discarded.Load()
		if !open && discarded == 0 {
			continue
		}
		o, _ := m.mod.(core.DropObserver) // observe checked it
		h.notify(m, o, eventDrops(r, discarded))
	}
}
