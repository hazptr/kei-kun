package core

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// Access control (ADR 0018): modules declare capabilities (actions some members may take) and
// scopes (members a feature applies to differently); one service answers every check from
// memory; the access settings group holds the groups, the grant overrides and the scope
// overrides. Modules declare, they don't check: a command path, a component pattern and a
// dashboard route each name the capability gating it, and the host and the dashboard check it
// before the handler runs.

// CapID names a capability: "<declarer>.<name>", [a-z0-9_.], the declarer's Name() first
// ("tags.manage"). Stable: grants are stored by it.
type CapID string

// ScopeID names a scope, the same way ("levels.no_xp").
type ScopeID string

// GroupID names a role group: "staff", "moderators", or a custom slug.
type GroupID string

// The built-in groups (ADR 0018 §3). Staff holds its roles, the Moderators' roles, the owner and
// Administrators; Moderators holds its roles.
const (
	GroupStaff      GroupID = "staff"
	GroupModerators GroupID = "moderators"
)

// Public marks a command path or component pattern open to every member, on purpose. It is no
// capability: the access service never sees it, and a dashboard route can't name it (a public
// route says webapi.Public).
const Public CapID = "public"

// Capability is an action a module lets some members take.
type Capability struct {
	ID    CapID
	Label Msg // catalog message: "Manage tags"
	Help  Msg // catalog message: one sentence, what holding it allows
	// Default is the grant in force while the access document has no override for this
	// capability.
	Default Grant
	// Permission is the Discord permission that matches the action (Ban Members for a ban); 0 for
	// none. With Required it is needed besides the grant (ADR 0013 P1); a Grant's Hand lets
	// holding it grant the capability.
	Permission discord.Permissions
	Required   bool
	// Dangerous: hard to undo, or widens what the bot does for its holder.
	Dangerous bool
	// Locked: the owner and Administrators only; no grant may name it.
	Locked bool
	// Sensitive: a read of other members' content or records (messages, honeypot hits, cases).
	Sensitive bool
	// EveryoneOK: a grant may reach @everyone (the role whose ID is the guild's), which then
	// means every member. Without it no grant reaches @everyone, directly or through a group
	// (ADR 0018 slice 2b): such a record is refused on save and ignored when stored. Never with
	// Dangerous, Sensitive or Locked.
	EveryoneOK bool
}

// Grant is who holds a capability, besides the owner and Administrators.
type Grant struct {
	Groups []GroupID
	Roles  []snowflake.ID // stored overrides only; defaults name groups
	Hand   bool           // holding the capability's Permission grants it
}

// Scope is a set of members a feature applies to differently: skipped, exempt, protected.
type Scope struct {
	ID      ScopeID
	Label   Msg
	Help    Msg
	Default []GroupID
	// Editor may change the scope's groups; "" is the declaring module's settings capability
	// ("settings.<module>"), else name one (access.manage for a module without a settings group).
	Editor CapID
}

// ScopeAssignment is a scope's groups in force, as a settings page names them (ADR 0018 §8):
// its label, the groups' names in the assignment's order (none for an empty one), and whether
// the scope runs on its default.
type ScopeAssignment struct {
	Label   Msg
	Groups  []Msg
	Default bool
}

// Capable is a module (or editor, or dashboard provider) that declares capabilities. The list
// is static: it doesn't read settings or state, so settings.Unavailable can return it while the
// module is down.
type Capable interface {
	Capabilities() []Capability
}

// Scoped is a module that declares scopes, statically as Capable.
type Scoped interface {
	Scopes() []Scope
}
