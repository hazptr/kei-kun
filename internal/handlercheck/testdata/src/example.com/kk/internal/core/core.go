// Package core stands in for kei-kun's.
package core

import "context"

type Subscriptions struct{}

func On[E any](s *Subscriptions, key func(E) uint64, h func(ctx context.Context, e E) error) {}

type Message struct{ Content string }

type Verdict int

type Trigger interface {
	OnMessage(ctx context.Context, m *Message) (Verdict, error)
}

type EventDrops struct{ Discarded int64 }

type DropObserver interface {
	EventsDropped(ctx context.Context, d EventDrops)
}
