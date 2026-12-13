// Package allowed makes a blocking call that the test's allow-list permits in one function.
package allowed

import (
	"context"

	"github.com/disgoorg/disgo/rest"

	"example.com/kk/internal/core"
)

type Module struct{ members rest.Members }

type joined struct{ ID uint64 }

func (m *Module) Listen(s *core.Subscriptions) {
	core.On(s, nil, m.onJoin)
	// The same call from another function is not allowed.
	core.On(s, nil, func(ctx context.Context, e joined) error { // want `core.On handler blocks: \(rest.Members\).GetMember`
		return m.members.GetMember(1, e.ID)
	})
}

func (m *Module) onJoin(ctx context.Context, e joined) error {
	return m.members.GetMember(1, e.ID)
}
