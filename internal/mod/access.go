package mod

import (
	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// The module's capabilities and scope (ADR 0018 §11): one capability per Discord permission the
// member actions mirror, plus warn and note, which open a case without touching Discord.
const (
	// CapCasesView reads cases: /case, /history and its page buttons, the Moderation section.
	CapCasesView core.CapID = "mod.cases.view"
	// CapCasesEdit edits a case's reason: /reason.
	CapCasesEdit core.CapID = "mod.cases.edit"
	// CapCasesVoid voids and un-voids a case.
	CapCasesVoid core.CapID = "mod.cases.void"
	// CapWarn is /warn and /note.
	CapWarn core.CapID = "mod.warn"
	// CapTimeout is /timeout and /untimeout.
	CapTimeout core.CapID = "mod.timeout"
	// CapKick is /kick.
	CapKick core.CapID = "mod.kick"
	// CapBan is /ban, /softban and /unban.
	CapBan core.CapID = "mod.ban"
	// ScopeProtected can't be the target of the mod commands.
	ScopeProtected core.ScopeID = "mod.protected"
)

// memberCap is the capability gating the member action name.
func memberCap(name string) core.CapID {
	switch name {
	case cmdTimeout, cmdUntimeout:
		return CapTimeout
	case cmdKick:
		return CapKick
	default: // ban, softban, unban
		return CapBan
	}
}

// scopeChecker is what the module asks the access service (access.Service).
type scopeChecker interface {
	In(m core.Member, s core.ScopeID) bool
}

// Capabilities are the module's capabilities. Defaults follow ADR 0013 §4: cases for all Staff,
// voiding for Admins only, the actions for Moderators and whoever Discord lets act by hand, the
// Discord permission required besides the grant.
func Capabilities() []core.Capability {
	staff := core.Grant{Groups: []core.GroupID{core.GroupStaff}}
	mods := core.Grant{Groups: []core.GroupID{core.GroupModerators}}
	byHand := core.Grant{Groups: []core.GroupID{core.GroupModerators}, Hand: true}
	return []core.Capability{
		{ID: CapCasesView, Label: msgCapCasesView(), Help: msgCapCasesViewHelp(), Default: staff, Sensitive: true},
		{ID: CapCasesEdit, Label: msgCapCasesEdit(), Help: msgCapCasesEditHelp(), Default: staff},
		{ID: CapCasesVoid, Label: msgCapCasesVoid(), Help: msgCapCasesVoidHelp(), Dangerous: true},
		{ID: CapWarn, Label: msgCapWarn(), Help: msgCapWarnHelp(), Default: mods},
		{
			ID: CapTimeout, Label: msgCapTimeout(), Help: msgCapTimeoutHelp(), Default: byHand,
			Permission: discord.PermissionModerateMembers, Required: true,
		},
		{
			ID: CapKick, Label: msgCapKick(), Help: msgCapKickHelp(), Default: byHand,
			Permission: discord.PermissionKickMembers, Required: true, Dangerous: true,
		},
		{
			ID: CapBan, Label: msgCapBan(), Help: msgCapBanHelp(), Default: byHand,
			Permission: discord.PermissionBanMembers, Required: true, Dangerous: true,
		},
	}
}

// Scopes are the module's scopes: mod.protected, Staff by default, edited only with
// access.manage (it decides who the mod commands can reach).
func Scopes() []core.Scope {
	return []core.Scope{{
		ID: ScopeProtected, Label: msgScopeProtected(), Help: msgScopeProtectedHelp(),
		Default: []core.GroupID{core.GroupStaff}, Editor: "access.manage",
	}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }

// Scopes implements core.Scoped.
func (*Module) Scopes() []core.Scope { return Scopes() }
