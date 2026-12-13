// Package observer has the other roots: a DropObserver's EventsDropped and actionq.Item's Drop.
package observer

import (
	"context"
	"time"

	"example.com/kk/internal/actionq"
	"example.com/kk/internal/core"
)

type Module struct{ q *actionq.Queue }

var _ core.DropObserver = (*Module)(nil)

func (m *Module) EventsDropped(ctx context.Context, d core.EventDrops) { // want EventsDropped:"reaches time.Sleep" `DropObserver.EventsDropped blocks: time.Sleep`
	time.Sleep(time.Second)
}

func (m *Module) release() int { // want release:"reaches time.Sleep"
	time.Sleep(time.Second)
	return 1
}

func (m *Module) enqueue(ctx context.Context) {
	m.q.Enqueue(ctx, actionq.Item{
		Run: func(ctx context.Context) error { time.Sleep(time.Second); return nil }, // queued: passes
		Drop: func() int { // want `actionq.Item.Drop blocks: time.Sleep`
			time.Sleep(time.Second)
			return 1
		},
	})
	m.q.Enqueue(ctx, actionq.Item{nil, m.release}) // want `actionq.Item.Drop blocks: \(\*observer.Module\).release → time.Sleep`
	it := actionq.Item{}
	it.Drop = m.release // want `actionq.Item.Drop blocks: \(\*observer.Module\).release → time.Sleep`
	it.Drop = func() int { return 0 }
	m.q.Enqueue(ctx, it)
}
