// Package actionq stands in for kei-kun's.
package actionq

import "context"

type Item struct {
	Run  func(ctx context.Context) error
	Drop func() int
}

type Queue struct{}

func (*Queue) Enqueue(ctx context.Context, it Item) {}

func (*Queue) Drain(ctx context.Context) error { return nil }

// Later is not in Config.Enqueue: the function it is given counts as called.
func Later(f func()) {}
