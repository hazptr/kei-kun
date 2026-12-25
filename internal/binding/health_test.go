package binding

import (
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// TestHealth: before the bot has a server (waiting, public, unchecked), and leaving the others after.
func TestHealth(t *testing.T) {
	t.Parallel()
	health := func(g *Guard) core.Health { return g.Health(t.Context()) }
	healthtest.Golden(t, []healthtest.Case{
		{Name: "bound", Health: health(&Guard{bound: 10, left: 3})},
		{Name: "leaving", Health: health(&Guard{bound: 10, pending: map[snowflake.ID]entry{11: {leave: true}, 12: {}}})},
		{Name: "members not read", Health: health(&Guard{bound: 10, listFailures: 2})},
		{Name: "members failed once", Health: health(&Guard{bound: 10, listFailures: 1})},
		{Name: "not bound", Health: health(&Guard{})},
		{Name: "public bot", Health: health(&Guard{answered: true, public: true})},
		{Name: "check failing", Health: health(&Guard{failing: "timeout"})},
	})
}
