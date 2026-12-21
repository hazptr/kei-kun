package emoji

import (
	"strconv"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// CapAdd is adding emoji (ADR 0022 §9): every command, component and write route of the module.
const CapAdd core.CapID = "emoji.add"

// Capabilities are the module's: emoji.add, Staff and whoever Discord lets add by hand, Create
// Expressions required besides the grant (ADR 0018 Q3: a grant never lets a member make the bot
// do what Discord wouldn't let them do by hand). Not dangerous (an emoji is one click to delete),
// not sensitive.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapAdd, Label: msgCapAdd(), Help: msgCapAddHelp(),
		Default:    core.Grant{Groups: []core.GroupID{core.GroupStaff}, Hand: true},
		Permission: discord.PermissionCreateGuildExpressions, Required: true,
	}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }

func itoa(n int) string { return strconv.Itoa(n) }
