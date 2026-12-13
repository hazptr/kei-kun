package tags

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// CapManage creates, edits, deletes, aliases, exports and imports tags: the commands, their
// modals and name autocomplete, and the dashboard's changes (ADR 0018 §13). Staff, and members
// holding Manage Messages (a hand grant); turning the hand grant off is ADR 0016's "a manager
// role set".
const CapManage core.CapID = "tags.manage"

// Capabilities are the module's capabilities.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapManage, Label: msgCapManage(), Help: msgCapManageHelp(),
		Default:    core.Grant{Groups: []core.GroupID{core.GroupStaff}, Hand: true},
		Permission: discord.PermissionManageMessages,
	}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }
