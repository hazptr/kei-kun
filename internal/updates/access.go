package updates

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// CapManage opens the section: it writes, posts, edits and ends status updates, in the one channel of the
// settings (ADR 0044 §3). Staff, and members holding Manage Messages (a hand grant).
const CapManage core.CapID = "updates.manage"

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

// OffNote is the note the module's mode control shows under Off: the posts stay where they are.
func OffNote() core.Msg { return msgOffNote() }
