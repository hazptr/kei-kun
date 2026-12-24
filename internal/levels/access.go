package levels

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// The module's capabilities and scope (ADR 0018 §11, §13): the dashboard's reward and resync
// routes need CapRewards, the cards' look CapCards, the Amari import's CapImport (section.go), /xp and
// the member page's Adjust XP CapXP.
const (
	// CapXP is /xp set, add and remove, and Adjust XP on the member page.
	CapXP core.CapID = "levels.xp"
	// CapRewards adds and removes role rewards; Manage Roles is required besides the grant.
	CapRewards core.CapID = "levels.rewards"
	// CapCards changes how the rank and leaderboard cards look.
	CapCards core.CapID = "levels.cards"
	// CapImport runs the Amari import; dangerous, the owner and Administrators only.
	CapImport core.CapID = "levels.import"
	// ScopeNoXP earns no XP; no group by default (staff earn like anyone), edited by
	// settings.levels.
	ScopeNoXP core.ScopeID = "levels.no_xp"
)

// scopeChecker is what the module asks the access service (access.Service).
type scopeChecker interface {
	In(m core.Member, s core.ScopeID) bool
}

// Capabilities are the module's capabilities.
func Capabilities() []core.Capability {
	staff := core.Grant{Groups: []core.GroupID{core.GroupStaff}}
	return []core.Capability{
		{ID: CapXP, Label: msgCapXp(), Help: msgCapXpHelp(), Default: staff},
		{
			ID: CapRewards, Label: msgCapRewards(), Help: msgCapRewardsHelp(), Default: staff,
			Permission: discord.PermissionManageRoles, Required: true,
		},
		{ID: CapCards, Label: msgCapCards(), Help: msgCapCardsHelp(), Default: staff},
		{ID: CapImport, Label: msgCapImport(), Help: msgCapImportHelp(), Dangerous: true},
	}
}

// Scopes are the module's scopes.
func Scopes() []core.Scope {
	return []core.Scope{{ID: ScopeNoXP, Label: msgScopeNoXp(), Help: msgScopeNoXpHelp(), Search: msgScopeNoXpSearch()}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }

// Scopes implements core.Scoped.
func (*Module) Scopes() []core.Scope { return Scopes() }
