package levels

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// The module's capabilities (ADR 0018 §11, §13). Nothing on main gates on them yet: /xp and the
// reward routes declare them in their Caps and Need when they land.
const (
	// CapXP is /xp set, add and remove.
	CapXP core.CapID = "levels.xp"
	// CapRewards adds and removes role rewards; Manage Roles is required besides the grant.
	CapRewards core.CapID = "levels.rewards"
)

// Capabilities are the module's capabilities.
func Capabilities() []core.Capability {
	staff := core.Grant{Groups: []core.GroupID{core.GroupStaff}}
	return []core.Capability{
		{ID: CapXP, Label: msgCapXp(), Help: msgCapXpHelp(), Default: staff},
		{
			ID: CapRewards, Label: msgCapRewards(), Help: msgCapRewardsHelp(), Default: staff,
			Permission: discord.PermissionManageRoles, Required: true,
		},
	}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }
