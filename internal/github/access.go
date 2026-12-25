package github

import (
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/github/filing"
)

// The module's scopes (ADR 0018 §11).
const (
	// ScopeHintExempt never triggers support hints.
	ScopeHintExempt core.ScopeID = "github.hint_exempt"
	// ScopeReferenceLimitExempt isn't counted against the per-member reference limit.
	ScopeReferenceLimitExempt core.ScopeID = "github.reference_limit_exempt"
	// ScopeFixedNoPing is never pinged by a fixed reply (ADR 0027 §2).
	ScopeFixedNoPing core.ScopeID = "github.fixed_no_ping"
)

// accessChecker is what the module asks the access service (access.Service).
type accessChecker interface {
	In(m core.Member, s core.ScopeID) bool
}

// Capabilities are the module's capabilities, all of them filing's.
func Capabilities() []core.Capability { return filing.Capabilities() }

// Scopes are the module's scopes, Staff by default, edited by settings.github, then filing's.
func Scopes() []core.Scope {
	staff := []core.GroupID{core.GroupStaff}
	return append([]core.Scope{
		{ID: ScopeHintExempt, Label: msgScopeHintExempt(), Help: msgScopeHintExemptHelp(), Search: msgScopeHintExemptSearch(), Default: staff},
		{
			ID: ScopeReferenceLimitExempt, Label: msgScopeReferenceLimitExempt(), Help: msgScopeReferenceLimitExemptHelp(), Search: msgScopeReferenceLimitExemptSearch(),
			Default: staff,
		},
		{ID: ScopeFixedNoPing, Label: msgScopeFixedNoPing(), Help: msgScopeFixedNoPingHelp(), Search: msgScopeFixedNoPingSearch(), Default: staff},
	}, filing.Scopes()...)
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }

// Scopes implements core.Scoped.
func (*Module) Scopes() []core.Scope { return Scopes() }
