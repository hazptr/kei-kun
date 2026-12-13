package db

import (
	"context"
	"time"
)

// HandlerTimeout bounds all of one event handler call's database statements together (ADR 0014
// §3): a hung database costs a handler call this long, not the host's whole handler timeout.
const HandlerTimeout = 2 * time.Second

// Bound returns ctx with a deadline HandlerTimeout from now, or ctx's own if that is sooner, for
// every statement of one handler call; the caller derives it once per call and defers cancel.
func Bound(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, HandlerTimeout)
}
