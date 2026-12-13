package github

import (
	"context"

	"github.com/hazptr/kei-kun/internal/core"
)

// Module is the GitHub module (ADR 0011). This slice holds its settings and health; the index,
// references, search and hints come with later slices.
type Module struct {
	settings core.Source[Settings]
	// token is GITHUB_TOKEN (or GITHUB_TOKEN_FILE's content); "" none. Never logged.
	token string
}

var _ core.Reporter = (*Module)(nil)

// New returns the module. token is the GitHub token, "" when none is configured: the module
// then requests nothing (§3).
func New(settings core.Source[Settings], token string) *Module {
	return &Module{settings: settings, token: token}
}

// Name implements core.Module.
func (*Module) Name() string { return "github" }

// Health implements core.Reporter: Off with no repositories; Degraded, No token, with
// repositories and no token (§3).
func (m *Module) Health(context.Context) core.Health {
	s := m.settings.Current()
	switch {
	case len(s.Repositories) == 0:
		return core.Health{Detail: "Off"}
	case m.token == "":
		return core.Health{State: core.StateDegraded, Detail: "No token"}
	}
	return core.Health{}
}
