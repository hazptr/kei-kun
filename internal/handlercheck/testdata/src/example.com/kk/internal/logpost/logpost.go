// Package logpost stands in for kei-kun's.
package logpost

import "context"

type Poster struct{}

func (*Poster) EnqueueEdit(ctx context.Context, update func(ctx context.Context) error) {}
