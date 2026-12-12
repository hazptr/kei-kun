package binding

import (
	"context"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// SetURL points the check at a test server.
func SetURL(a *AppCheck, url string) { a.url = url }

// SetClock replaces the check's local clock.
func SetClock(a *AppCheck, now func() time.Time) { a.now = now }

// WakeLen is the number of wakes waiting for the job.
func WakeLen(g *Guard) int { return len(g.wake) }

// Refresh runs the application check as the job does; false when it failed.
func Refresh(ctx context.Context, g *Guard) bool {
	_, ok := g.refresh(ctx)
	return ok
}

// Pending is the pending map: "decision" or "leave <reason>" per server.
func Pending(g *Guard) map[snowflake.ID]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[snowflake.ID]string{}
	for id, e := range g.pending {
		if e.leave {
			out[id] = "leave " + e.reason
		} else {
			out[id] = "decision"
		}
	}
	return out
}
