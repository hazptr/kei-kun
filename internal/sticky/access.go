package sticky

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// CapManage creates, edits, switches and deletes stickies on the dashboard (ADR 0024). Staff, and
// members holding Manage Messages (a hand grant).
const CapManage core.CapID = "sticky.manage"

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

// OffNote is the note the module's mode control shows under Off: the module Off runs nothing, so
// the posted copies stay.
func OffNote() core.Msg { return msgOffNote() }
