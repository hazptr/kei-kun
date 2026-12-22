package tags

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// CapManage creates, edits, deletes, aliases and exports tags: the commands, their
// modals and name autocomplete, and the dashboard's changes (ADR 0018 §13). Staff, and members
// holding Manage Messages (a hand grant); turning the hand grant off is ADR 0016's "a manager
// role set".
const CapManage core.CapID = "tags.manage"

// CapImport imports a tags file on the dashboard (ADR 0016 tags-io, ADR 0018's catalog): owner and
// Administrators only, dangerous, since a replacing import overwrites bodies. The CLI import needs
// no capability: it runs with the database's credentials.
const CapImport core.CapID = "tags.import"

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

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }
