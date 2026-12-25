package emoji

import (
	"strconv"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// CapAdd is adding emoji (ADR 0022 §9): every add command, component and route of the module.
const CapAdd core.CapID = "emoji.add"

// CapManage is renaming and deleting emoji and restricting them to roles (ADR 0022, managing
// the server's emoji): every manage command, component and route.
const CapManage core.CapID = "emoji.manage"

// Capabilities are the module's, each Staff and whoever Discord lets do it by hand, its
// permission required besides the grant (ADR 0018 §4: a grant never lets a member make the bot
// do what Discord wouldn't let them do by hand): emoji.add (Create Expressions; not dangerous:
// an emoji is one click to delete) and emoji.manage (Manage Expressions; dangerous: a deleted
// emoji is gone with its image). Neither is sensitive.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapAdd, Label: msgCapAdd(), Help: msgCapAddHelp(),
		Default:    core.Grant{Groups: []core.GroupID{core.GroupStaff}, Hand: true},
		Permission: discord.PermissionCreateGuildExpressions, Required: true,
	}, {
		ID: CapManage, Label: msgCapManage(), Help: msgCapManageHelp(),
		Default:    core.Grant{Groups: []core.GroupID{core.GroupStaff}, Hand: true},
		Permission: discord.PermissionManageGuildExpressions, Required: true, Dangerous: true,
	}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }

func itoa(n int) string { return strconv.Itoa(n) }
