package access

import (
	"errors"
	"slices"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Setting keys and record fields Validate names.
const (
	keyStaffRoles     = "staff_roles"
	keyModeratorRoles = "moderator_roles"
	keyGroups         = "groups"
	keyGrants         = "grants"
	keyScopes         = "scopes"
)

// The document's limits (ADR 0018 §3, §7).
const (
	// MaxCustomGroups is the most custom groups the document holds: with the two built-in ones,
	// 22 of the snapshot's 64 group bits.
	MaxCustomGroups = 20
	// MaxGroupRoles is the most roles one group (or a grant or scope record) names: the role pickers'
	// limit.
	MaxGroupRoles = 25
	// MaxGroupID and MaxGroupName bound a custom group's ID and name, in characters.
	MaxGroupID   = 32
	MaxGroupName = 50
	maxIDLen     = 64
)

// Settings are the access settings group (ADR 0018 §7): the built-in groups' roles, the custom
// groups, and the overrides of the declared defaults. Only the access service reads it.
type Settings struct {
	StaffRoles     []snowflake.ID
	ModeratorRoles []snowflake.ID
	Groups         []Group
	Grants         []GrantRecord
	Scopes         []ScopeRecord
	// guild is the bound server, whose ID is @everyone's: bootstrap, set by the spec's Default.
	guild snowflake.ID `settings:"-"`
}

// Group is a custom role group: an ID fixed at creation, a name, its roles.
type Group struct {
	ID    string
	Name  string
	Roles []snowflake.ID
}

// GrantRecord overrides one capability's default grant, whole. No subjects is the owner and
// Administrators only.
type GrantRecord struct {
	Capability string
	Groups     []string
	Roles      []snowflake.ID
	Hand       bool
}

// ScopeRecord overrides one scope's default, whole. No subjects is nobody.
type ScopeRecord struct {
	Scope  string
	Groups []string
	Roles  []snowflake.ID
}

// SettingsSpec describes the access group for guild (its ID is @everyone's, which the built-in
// groups may not hold). Its text is locales/en/access.json's. It is excluded from the
// dashboard's generic settings section: only the access routes read or write it.
func SettingsSpec(guild snowflake.ID) settings.Spec[Settings] {
	const groups, overrides = "groups", "overrides"
	maxGrants := maxCaps
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: func() Settings { return Settings{guild: guild} },
		Fields: []settings.Field[Settings]{
			settings.Roles(keyStaffRoles, func(s *Settings) *[]snowflake.ID { return &s.StaffRoles }, settings.Opts{Section: groups}),
			settings.Roles(keyModeratorRoles, func(s *Settings) *[]snowflake.ID { return &s.ModeratorRoles }, settings.Opts{Section: groups}),
			settings.Records(keyGroups, func(s *Settings) *[]Group { return &s.Groups }, []settings.Field[Group]{
				settings.String("id", func(g *Group) *string { return &g.ID }, settings.Opts{NaturalKey: true, MaxLen: MaxGroupID}),
				settings.String("name", func(g *Group) *string { return &g.Name }, settings.Opts{MaxLen: MaxGroupName}),
				settings.Roles("roles", func(g *Group) *[]snowflake.ID { return &g.Roles }, settings.Opts{}),
			}, settings.Opts{Section: groups, MaxItems: MaxCustomGroups}),
			settings.Records(keyGrants, func(s *Settings) *[]GrantRecord { return &s.Grants }, []settings.Field[GrantRecord]{
				settings.String("capability", func(g *GrantRecord) *string { return &g.Capability }, settings.Opts{NaturalKey: true, MaxLen: maxIDLen}),
				settings.NameList("groups", func(g *GrantRecord) *[]string { return &g.Groups }, settings.Opts{}),
				settings.Roles("roles", func(g *GrantRecord) *[]snowflake.ID { return &g.Roles }, settings.Opts{}),
				settings.Bool("hand", func(g *GrantRecord) *bool { return &g.Hand }, settings.Opts{}),
			}, settings.Opts{Section: overrides, MaxItems: maxGrants}),
			settings.Records(keyScopes, func(s *Settings) *[]ScopeRecord { return &s.Scopes }, []settings.Field[ScopeRecord]{
				settings.String("scope", func(r *ScopeRecord) *string { return &r.Scope }, settings.Opts{NaturalKey: true, MaxLen: maxIDLen}),
				settings.NameList("groups", func(r *ScopeRecord) *[]string { return &r.Groups }, settings.Opts{}),
				settings.Roles("roles", func(r *ScopeRecord) *[]snowflake.ID { return &r.Roles }, settings.Opts{}),
			}, settings.Opts{Section: overrides, MaxItems: maxCaps}),
		},
	}
}

// Validate applies the document rules (ADR 0018 §7): role lists without 0, repeats or more than
// MaxGroupRoles, no @everyone in the built-in groups; custom group IDs [a-z0-9-] 1 to 32, none
// a built-in group's, IDs and names unique (names case-insensitively); grant and scope records
// written as IDs, one per capability and per scope, naming defined groups once each. Whether a
// record's capability or scope exists is a declaration rule, the service's.
func (s Settings) Validate() error {
	var errs []error
	for _, k := range []struct {
		key   string
		roles []snowflake.ID
	}{{keyStaffRoles, s.StaffRoles}, {keyModeratorRoles, s.ModeratorRoles}} {
		errs = append(errs, checkRoles(k.key, k.roles)...)
		if s.guild != 0 && slices.Contains(k.roles, s.guild) {
			errs = append(errs, core.ErrHoldsEveryone(k.key))
		}
	}
	defined := map[string]bool{string(core.GroupStaff): true, string(core.GroupModerators): true}
	ids, names := map[string]int{}, map[string]int{}
	for i, g := range s.Groups {
		n := i + 1
		switch {
		case !validGroupID(g.ID):
			errs = append(errs, core.ErrNotGroupID(core.ItemField(keyGroups, n, "id"), g.ID))
		case defined[g.ID] && ids[g.ID] == 0:
			errs = append(errs, core.ErrBuiltinGroup(core.ItemField(keyGroups, n, "id"), g.ID))
		case ids[g.ID] != 0:
			errs = append(errs, core.ErrSameKey(core.ItemField(keyGroups, n, "id"), ids[g.ID]))
		default:
			ids[g.ID] = n
			defined[g.ID] = true
		}
		folded := strings.ToLower(g.Name)
		if m, seen := names[folded]; seen {
			errs = append(errs, core.ErrSameKey(core.ItemField(keyGroups, n, "name"), m))
		} else {
			names[folded] = n
		}
		errs = append(errs, checkRoles(core.ItemField(keyGroups, n, "roles"), g.Roles)...)
	}
	caps := map[string]int{}
	for i, g := range s.Grants {
		n := i + 1
		errs = append(errs, checkRecordID(keyGrants, "capability", n, g.Capability, caps)...)
		errs = append(errs, checkGroupRefs(core.ItemField(keyGrants, n, "groups"), g.Groups, defined)...)
		errs = append(errs, checkRoles(core.ItemField(keyGrants, n, "roles"), g.Roles)...)
	}
	scopes := map[string]int{}
	for i, r := range s.Scopes {
		n := i + 1
		errs = append(errs, checkRecordID(keyScopes, "scope", n, r.Scope, scopes)...)
		errs = append(errs, checkGroupRefs(core.ItemField(keyScopes, n, "groups"), r.Groups, defined)...)
		errs = append(errs, checkRoles(core.ItemField(keyScopes, n, "roles"), r.Roles)...)
	}
	return errors.Join(errs...)
}

// checkRoles is core.CheckRoles and the MaxGroupRoles bound.
func checkRoles(key string, ids []snowflake.ID) []error {
	errs := core.CheckRoles(key, ids)
	if len(ids) > MaxGroupRoles {
		errs = append(errs, core.ErrAtMostItems(key, MaxGroupRoles))
	}
	return errs
}

// checkRecordID checks a grant's capability or a scope record's scope: written as an ID, and the
// first record for it (seen maps the IDs to their record numbers).
func checkRecordID(key, field string, n int, id string, seen map[string]int) []error {
	name := core.ItemField(key, n, field)
	if !validAccessID(id) {
		return []error{core.ErrNotAccessID(name, id)}
	}
	if m, ok := seen[id]; ok {
		return []error{core.ErrSameKey(name, m)}
	}
	seen[id] = n
	return nil
}

// checkGroupRefs checks a record's groups: each defined, once.
func checkGroupRefs(key string, groups []string, defined map[string]bool) []error {
	var errs []error
	seen := map[string]bool{}
	for _, g := range groups {
		switch {
		case !defined[g]:
			errs = append(errs, core.ErrUndefinedGroup(key, g))
		case seen[g]:
			errs = append(errs, core.ErrNameTwice(key, g))
		}
		seen[g] = true
	}
	return errs
}

// validGroupID reports whether id is a custom group's ID: [a-z0-9-], 1 to 32.
func validGroupID(id string) bool {
	return id != "" && len(id) <= MaxGroupID && !strings.ContainsFunc(id, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-'
	})
}

// validAccessID reports whether id is written as a capability or scope ID: [a-z0-9_.], a dot
// after a non-empty declarer and before a non-empty name.
func validAccessID(id string) bool {
	i := strings.IndexByte(id, '.')
	return i > 0 && i < len(id)-1 && len(id) <= maxIDLen && !strings.ContainsFunc(id, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' && c != '.'
	})
}
