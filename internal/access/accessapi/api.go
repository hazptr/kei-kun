package accessapi

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Access page's API (ADR 0018 §8): paths and wire types. tygo turns this file into
// web/src/api/gen/accessapi.ts (tygo.yaml); it holds only types and constants that go on the
// wire.

// The routes, the dashboard's own (not a section's). Every one needs dashboard.use; a PATCH
// also needs, per difference it makes, access.manage or a scope's editor.
const (
	// PathAccess is GET: the page (Access); PATCH: a change (Patch), answered with the page.
	PathAccess = "/api/access"
	// PathCheck is GET: what one member holds and why (Check).
	PathCheck = "/api/access/check/{user}"
	// PathHistory is GET: the access group's revisions, newest first (History); ?before= (a
	// revision) and ?limit=.
	PathHistory = "/api/access/history"
)

// Access is GET /api/access: the catalog, the stored document resolved against it, and what the
// viewer may change. Also PATCH's answer and a 409 conflict's data.
type Access struct {
	// Revision is the stored document's version: a PATCH sends it back as baseRevision.
	Revision int64 `json:"revision"`
	// UpdatedAt is when the revision was saved; null before the first save.
	UpdatedAt *time.Time `json:"updatedAt" tstype:"string | null,required"`
	// UpdatedBy is the member who saved it; "" for the first start or a CLI write naming nobody.
	UpdatedBy string `json:"updatedBy"`
	Via       string `json:"via"` // "seed", "cli" or "dashboard"; "" unknown
	// Restart: the bot runs on the owner and Administrators only since start (the stored
	// document was invalid then); a saved document applies at the next restart.
	Restart bool `json:"restart"`
	// Problems are the stored document's problems, rendered; a document with any isn't in use,
	// and only resetKeys may change it. [] none.
	Problems []webapi.FieldError `json:"problems"`
	// Everyone is @everyone's role ID, the server's.
	Everyone snowflake.ID `json:"everyone"`
	// Manage: the viewer holds access.manage (groups, grants, removing skipped records).
	Manage bool `json:"manage"`
	// Roles are the server's roles from the bot's cache, highest first, @everyone last; a role a
	// group or grant names that isn't here is deleted. RolesKnown is false while the server
	// isn't cached: nothing then shows as deleted, and adding a role is refused.
	Roles      []Role `json:"roles"`
	RolesKnown bool   `json:"rolesKnown"`
	// Groups are Staff, Moderators, then the custom groups in stored order.
	Groups []Group `json:"groups"`
	// Declarers are the capabilities and scopes, by declarer in the catalog's order; none is empty.
	Declarers []Declarer `json:"declarers"`
	// Skipped are the stored records the running code doesn't apply: stale (nothing declares
	// their capability or scope) and ignored ones. [] none.
	Skipped []Skipped `json:"skipped"`
	Limits  Limits    `json:"limits"`
}

// Limits are the document's bounds.
type Limits struct {
	CustomGroups int `json:"customGroups"`
	GroupRoles   int `json:"groupRoles"`
	GroupID      int `json:"groupId"`
	GroupName    int `json:"groupName"`
}

// Role is one of the server's roles.
type Role struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Color    int          `json:"color"` // RGB; 0 none
	Position int          `json:"position"`
	Managed  bool         `json:"managed"` // an integration's: nobody is given it by hand
}

// Group is a role group.
type Group struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"` // a built-in group's, rendered
	Builtin bool           `json:"builtin"`
	Roles   []snowflake.ID `json:"roles"`
	// UsedBy are the capabilities and scopes whose stored records name the group: a custom
	// group can't be deleted while any does. [] none.
	UsedBy []string `json:"usedBy"`
}

// Declarer is one module's (or the dashboard's, the settings', access's) declarations; a module's
// settings capabilities are among its own.
type Declarer struct {
	Name   string       `json:"name"`
	Title  string       `json:"title"`
	Caps   []Capability `json:"caps"`
	Scopes []Scope      `json:"scopes"`
}

// Grant is who holds a capability, besides the owner and Administrators.
type Grant struct {
	Groups []string       `json:"groups"`
	Roles  []snowflake.ID `json:"roles"`
	Hand   bool           `json:"hand"` // members holding the capability's permission
}

// Capability is one capability as the page shows it.
type Capability struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Help    string `json:"help"`
	Default Grant  `json:"default"`
	// Grant is the grant in force: the stored override when it applies, else the default.
	Grant Grant `json:"grant"`
	// Changed: a stored override applies.
	Changed bool `json:"changed"`
	// Stored is the stored override, applied or not; null none.
	Stored *Grant `json:"stored" tstype:"Grant | null,required"`
	// Ignored is why the stored override doesn't apply, rendered; "" when it does or there is
	// none.
	Ignored string `json:"ignored"`
	// Permission is the Discord permission matching the action, by Discord's name; "" none.
	// Hand grants are offered only with one.
	Permission string `json:"permission"`
	Required   bool   `json:"required"` // Permission is needed besides the grant
	Dangerous  bool   `json:"dangerous"`
	Locked     bool   `json:"locked"`
	Sensitive  bool   `json:"sensitive"`
	EveryoneOK bool   `json:"everyoneOk"` // a grant may reach @everyone
	// Picker: it gates a command Discord's picker shows only to members with one of these
	// permissions, by Discord's names; [] none.
	Picker []string `json:"picker"`
}

// Scope is one scope as the page shows it.
type Scope struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Help  string `json:"help"`
	// Search holds other words people use for it, separated by commas, for the dashboard's search.
	Search  string  `json:"search"`
	Default Members `json:"default"`
	// Members are who is in it: the stored record's when it applies, else the default.
	Members Members `json:"members"`
	// Changed: a stored record applies.
	Changed bool `json:"changed"`
	// Ignored is why the stored record doesn't apply, rendered; "" when it does or there is none.
	Ignored string `json:"ignored"`
	// Editor is the capability that changes it; Editable whether the viewer may.
	Editor   string `json:"editor"`
	Editable bool   `json:"editable"`
}

// Members are who is in a scope: groups, and roles of their own.
type Members struct {
	Groups []string       `json:"groups"`
	Roles  []snowflake.ID `json:"roles"`
}

// Skipped is a stored record the running code doesn't apply.
type Skipped struct {
	Kind   string `json:"kind"` // "grant" or "scope"
	ID     string `json:"id"`
	Stale  bool   `json:"stale"`
	Reason string `json:"reason"` // rendered
}

// Patch is PATCH /api/access's body: changes to the document at BaseRevision. Groups, Grants and
// Scopes add or replace records by ID; the Remove and Reset lists delete them (a grant or scope
// record: back to its default; a skipped record: gone). ResetKeys put whole keys back to their
// defaults ("staff_roles", "moderator_roles", "groups", "grants", "scopes"), the only change an
// invalid stored document takes. An ID may appear once across a kind's lists.
type Patch struct {
	BaseRevision   int64           `json:"baseRevision"`
	StaffRoles     *[]snowflake.ID `json:"staffRoles,omitzero" tstype:"string[],optional"`
	ModeratorRoles *[]snowflake.ID `json:"moderatorRoles,omitzero" tstype:"string[],optional"`
	Groups         []GroupRecord   `json:"groups,omitzero" tstype:",optional"`
	RemoveGroups   []string        `json:"removeGroups,omitzero" tstype:",optional"`
	Grants         []GrantRecord   `json:"grants,omitzero" tstype:",optional"`
	ResetGrants    []string        `json:"resetGrants,omitzero" tstype:",optional"`
	Scopes         []ScopeRecord   `json:"scopes,omitzero" tstype:",optional"`
	ResetScopes    []string        `json:"resetScopes,omitzero" tstype:",optional"`
	ResetKeys      []string        `json:"resetKeys,omitzero" tstype:",optional"`
}

// GroupRecord is a custom group as a Patch sets it; its ID is fixed once created.
type GroupRecord struct {
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Roles []snowflake.ID `json:"roles"`
}

// GrantRecord is an override of a capability's default grant, whole; no subjects is the owner
// and Administrators only.
type GrantRecord struct {
	Capability string         `json:"capability"`
	Groups     []string       `json:"groups"`
	Roles      []snowflake.ID `json:"roles"`
	Hand       bool           `json:"hand"`
}

// ScopeRecord is an override of a scope's default, whole; no subjects is nobody.
type ScopeRecord struct {
	Scope  string         `json:"scope"`
	Groups []string       `json:"groups"`
	Roles  []snowflake.ID `json:"roles"`
}

// Check is GET /api/access/check/{user}: what the member holds now, from Discord and the
// document in force, and why.
type Check struct {
	Person people.Person  `json:"person"`
	Owner  bool           `json:"owner"`
	Admin  bool           `json:"admin"` // Administrator
	Roles  []snowflake.ID `json:"roles"`
	Groups []string       `json:"groups"` // the groups they are in
	// Fallback: the document in force is the owner and Administrators only (invalid at start).
	Fallback bool         `json:"fallback"`
	Caps     []CapCheck   `json:"caps"`   // in the catalog's order
	Scopes   []ScopeCheck `json:"scopes"` // in the catalog's order
}

// CapCheck is one capability's answer: held or not, the required permission missing, and how
// it is granted (also when only the permission keeps it from them).
type CapCheck struct {
	ID       string         `json:"id"`
	OK       bool           `json:"ok"`
	Missing  string         `json:"missing"` // Discord's name; "" none
	Owner    bool           `json:"owner"`
	Admin    bool           `json:"admin"`
	Groups   []string       `json:"groups"`
	Roles    []snowflake.ID `json:"roles"`
	Everyone bool           `json:"everyone"`
	Hand     bool           `json:"hand"`
}

// ScopeCheck is one scope's answer.
type ScopeCheck struct {
	ID string `json:"id"`
	In bool   `json:"in"`
}

// History is GET /api/access/history: a page of the access group's revisions, newest first, and
// the people they name.
type History struct {
	Items  []Revision                     `json:"items"`
	Next   string                         `json:"next"` // "" on the last page
	People map[snowflake.ID]people.Person `json:"people"`
}

// Revision is one saved version of the access group.
type Revision struct {
	Revision int64     `json:"revision"`
	At       time.Time `json:"at"`
	By       string    `json:"by"`  // the member's ID; "" for the seed or a CLI write naming nobody
	Via      string    `json:"via"` // "seed", "cli" or "dashboard"
	// Changes are what it changed, one line each, rendered; [] for the seed.
	Changes []string `json:"changes"`
}

// Error codes of these routes, besides webapi's.
const (
	// CodeRefused: a change the running code wouldn't apply (422), per record in fields.
	CodeRefused = "access_refused"
)
