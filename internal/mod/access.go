package mod

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// The module's capabilities and scope (ADR 0018 §11): one capability per Discord permission the
// member actions mirror, plus warn and note, which open a case without touching Discord.
const (
	// CapCasesView reads cases: /case, /history and its page buttons, the Moderation section.
	CapCasesView core.CapID = "mod.cases.view"
	// CapCasesEdit edits a case's reason: /reason, a case's page.
	CapCasesEdit core.CapID = "mod.cases.edit"
	// CapCasesVoid voids and un-voids a case.
	CapCasesVoid core.CapID = "mod.cases.void"
	// CapWarn is /warn and /note, and the dashboard's.
	CapWarn core.CapID = "mod.warn"
	// CapTimeout is /timeout and /untimeout, and the dashboard's.
	CapTimeout core.CapID = "mod.timeout"
	// CapKick is /kick, and the dashboard's.
	CapKick core.CapID = "mod.kick"
	// CapBan is /ban, /tempban, /softban and /unban, and the dashboard's.
	CapBan core.CapID = "mod.ban"
	// CapPurge is /purge, Purge to here, their previews' button and the dashboard's Purge.
	CapPurge core.CapID = "mod.purge"
	// CapChannels is /slowmode, /lock and /unlock, and the dashboard's.
	CapChannels core.CapID = "mod.channels"
	// CapLockdown is /lockdown, its preview's button and the dashboard's Lockdown.
	CapLockdown core.CapID = "mod.lockdown"
	// ScopeProtected can't be the target of the mod commands.
	ScopeProtected core.ScopeID = "mod.protected"
	// ScopeLockExempt keeps writing in the channels the bot locked.
	ScopeLockExempt core.ScopeID = "mod.lock_exempt"
)

// scopeChecker is what the module asks the access service (access.Service).
type scopeChecker interface {
	In(m core.Member, s core.ScopeID) bool
	// Roles are the roles of the scope's groups.
	Roles(s core.ScopeID) []snowflake.ID
	// Can is whether m holds the capability, the Discord permission it requires included.
	Can(m core.Member, c core.CapID) bool
	Label(c core.CapID) (core.Msg, bool)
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
		{
			ID: CapPurge, Label: msgCapPurge(), Help: msgCapPurgeHelp(), Default: byHand,
			Permission: discord.PermissionManageMessages, Required: true, Dangerous: true,
		},
		{
			ID: CapChannels, Label: msgCapChannels(), Help: msgCapChannelsHelp(), Default: byHand,
			Permission: discord.PermissionManageChannels, Required: true,
		},
		{
			ID: CapLockdown, Label: msgCapLockdown(), Help: msgCapLockdownHelp(), Default: byHand,
			Permission: discord.PermissionManageChannels, Required: true, Dangerous: true,
		},
	}
}

// Scopes are the module's scopes, Staff by default and edited only with access.manage:
// mod.protected, which decides who the mod commands can reach, and mod.lock_exempt, who writes in a
// locked channel.
func Scopes() []core.Scope {
	return []core.Scope{
		{
			ID: ScopeProtected, Label: msgScopeProtected(), Help: msgScopeProtectedHelp(), Search: msgScopeProtectedSearch(),
			Default: []core.GroupID{core.GroupStaff}, Editor: "access.manage",
		},
		{
			ID: ScopeLockExempt, Label: msgScopeLockExempt(), Help: msgScopeLockExemptHelp(), Search: msgScopeLockExemptSearch(),
			Default: []core.GroupID{core.GroupStaff}, Editor: "access.manage",
		},
	}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }

// Scopes implements core.Scoped.
func (*Module) Scopes() []core.Scope { return Scopes() }

// OffNote is the note the module's mode control shows under Off: the module Off runs nothing, so
// temporary bans and locks end at the next start with it On.
func OffNote() core.Msg { return msgOffNote() }
