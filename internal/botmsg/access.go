package botmsg

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// CapSend opens the section: it sends messages as the bot, and edits and deletes them, in the channels
// where the viewer may write themselves (ADR 0041). Staff, and members holding Manage Messages (a hand
// grant).
const CapSend core.CapID = "botmsg.send"

// Capabilities are the module's capabilities.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapSend, Label: msgCapSend(), Help: msgCapSendHelp(),
		Default:    core.Grant{Groups: []core.GroupID{core.GroupStaff}, Hand: true},
		Permission: discord.PermissionManageMessages,
	}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }

// OffNote is the note the module's mode control shows under Off: the messages stay where they are.
func OffNote() core.Msg { return msgOffNote() }
