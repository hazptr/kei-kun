package antispam

import "github.com/hazptr/kei-kun/internal/core"

// The module's capability and scope (ADR 0018 §11).
const (
	// CapHits reads honeypot hits, their content and attachment copies.
	CapHits core.CapID = "antispam.hits"
	// ScopeExempt is skipped by every anti-spam rule.
	ScopeExempt core.ScopeID = "antispam.exempt"
)

// scopeChecker is what the module asks the access service (access.Service).
type scopeChecker interface {
	In(m core.Member, s core.ScopeID) bool
}

// Capabilities are the module's capabilities.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapHits, Label: msgCapHits(), Help: msgCapHitsHelp(),
		Default: core.Grant{Groups: []core.GroupID{core.GroupStaff}}, Sensitive: true,
	}}
}

// Scopes are the module's scopes: antispam.exempt, Staff by default. Only access.manage changes it: whoever
// is taken out can be banned.
func Scopes() []core.Scope {
	return []core.Scope{{
		ID: ScopeExempt, Label: msgScopeExempt(), Help: msgScopeExemptHelp(), Search: msgScopeExemptSearch(), Default: []core.GroupID{core.GroupStaff},
		Editor: "access.manage",
	}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }

// Scopes implements core.Scoped.
func (*Module) Scopes() []core.Scope { return Scopes() }

// OffNote is the note anti-spam's mode control shows under Off (ADR 0021 §4): the module Off
// leaves a posted honeypot notice in place.
func OffNote() core.Msg { return msgOffNote() }
