package autoresp

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// The module's capability and scope (ADR 0023, ADR 0018).
const (
	// CapManage creates, edits, switches, tests and deletes rules: the dashboard's changes. Staff,
	// and members holding Manage Messages (a hand grant).
	CapManage core.CapID = "autoresp.manage"
	// CapImport imports Carl-bot's triggers on the dashboard: owner and Administrators only,
	// dangerous, since a replacing import overwrites rules.
	CapImport core.CapID = "autoresp.import"
	// ScopeExempt gets no auto responses; no group by default. The module has no settings group,
	// so access.manage changes its groups.
	ScopeExempt core.ScopeID = "autoresp.exempt"
)

// scopeChecker is what the module asks the access service (access.Service).
type scopeChecker interface {
	In(m core.Member, s core.ScopeID) bool
}

// Capabilities are the module's capabilities.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapManage, Label: msgCapManage(), Help: msgCapManageHelp(),
		Default:    core.Grant{Groups: []core.GroupID{core.GroupStaff}, Hand: true},
		Permission: discord.PermissionManageMessages,
	}, {
		ID: CapImport, Label: msgCapImport(), Help: msgCapImportHelp(), Dangerous: true,
	}}
}

// Scopes are the module's scopes.
func Scopes() []core.Scope {
	return []core.Scope{{ID: ScopeExempt, Label: msgScopeExempt(), Help: msgScopeExemptHelp(), Search: msgScopeExemptSearch(), Editor: "access.manage"}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }

// Scopes implements core.Scoped.
func (*Module) Scopes() []core.Scope { return Scopes() }
