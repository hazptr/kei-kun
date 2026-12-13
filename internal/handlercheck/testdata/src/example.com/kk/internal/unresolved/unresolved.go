// Package unresolved gives roots the pass can't follow: each is reported as unchecked.
package unresolved

import (
	"context"
	"time"

	"example.com/kk/internal/actionq"
	"example.com/kk/internal/core"
)

type ev struct{}

type handler interface {
	Handle(ctx context.Context, e ev) error
}

type Module struct {
	h     func(ctx context.Context, e ev) error
	iface handler
	q     *actionq.Queue
}

func (m *Module) sleepy(ctx context.Context, e ev) error { // want sleepy:"reaches time.Sleep"
	time.Sleep(time.Second)
	return nil
}

func (m *Module) mk() func(ctx context.Context, e ev) error { return m.sleepy }

func wrap(h func(ctx context.Context, e ev) error) func(ctx context.Context, e ev) error { return h }

func (m *Module) Listen(s *core.Subscriptions) { // want Listen:`reaches \(\*unresolved.Module\).sleepy → time.Sleep`
	local := m.sleepy
	core.On(s, nil, local)          // want `core.On handler unchecked`
	core.On(s, nil, m.mk())         // want `core.On handler unchecked`
	core.On(s, nil, wrap(m.sleepy)) // want `core.On handler unchecked`
	core.On(s, nil, m.h)            // want `core.On handler unchecked`
	core.On(s, nil, m.iface.Handle) // want `core.On handler unchecked`
	on := core.On[ev]               // want `core.On used other than in a direct call`
	on(s, nil, m.sleepy)
	forward(s, m.sleepy)
	// nil passes, typed or not.
	core.On[ev](s, nil, nil)
	core.On(s, nil, (func(ctx context.Context, e ev) error)(nil))
}

func forward(s *core.Subscriptions, h func(ctx context.Context, e ev) error) {
	core.On(s, nil, h) // want `core.On handler unchecked`
}

func (m *Module) queue(ctx context.Context, drop func() int) {
	m.q.Enqueue(ctx, actionq.Item{Drop: drop}) // want `actionq.Item.Drop unchecked`
}
