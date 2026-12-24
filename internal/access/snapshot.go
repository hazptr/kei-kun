package access

import (
	"fmt"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// capBits is a set of capabilities by catalog index.
type capBits [maxCaps / 64]uint64

func (b *capBits) set(i int)     { b[i/64] |= 1 << (i % 64) }
func (b capBits) has(i int) bool { return b[i/64]&(1<<(i%64)) != 0 }

// The built-in groups' bits.
const (
	staffBit     = 0
	moderatorBit = 1
)

// roleEntry is what one role holds: the capabilities it is granted (through its groups too), the
// groups it is in, and the scopes, by catalog index, that name the role itself.
type roleEntry struct {
	caps   capBits
	groups uint64
	scopes uint64
}

// Record is an override record the service doesn't apply, and why: stale (its capability or
// scope is declared by nothing running) or ignored (it breaks a declaration rule). Its
// capability or scope runs on its default.
type Record struct {
	Kind   string // "grant" or "scope"
	ID     string // the capability or scope
	Stale  bool
	Reason string // for an ignored record: "names @everyone", "locked", "hand without a permission"
	// Via is the custom group through which a record names @everyone; "" when it names the role
	// itself, or for another reason.
	Via string
}

// Record.Kind.
const (
	kindGrant = "grant"
	kindScope = "scope"
)

// Ignored reasons, as Record.Reason holds them.
const (
	ReasonLocked   = "locked"
	ReasonHand     = "hand without a permission"
	ReasonEveryone = "names @everyone"
)

// String is the record as the health row and the CLI name it.
func (r Record) String() string {
	if r.Stale {
		return fmt.Sprintf("%s %s: stale", r.Kind, r.ID)
	}
	return fmt.Sprintf("%s %s ignored: %s", r.Kind, r.ID, r.Reason)
}

// Members are who is in a scope: groups, and roles of their own.
type Members struct {
	Groups []core.GroupID
	Roles  []snowflake.ID
}

// snapshot is the access document resolved against the catalog (ADR 0018 §9): read-only once
// built, swapped whole.
type snapshot struct {
	// from is the document it was built from, for telling a new one (settings.Live installs
	// each write decoded fresh, so a change shows as new backing arrays).
	from Settings
	// invalid: the document failed its document rules, or none is stored validly; the defaults
	// apply with every group role empty and hand grants ignored.
	invalid bool
	roles   map[snowflake.ID]roleEntry
	// everyone is @everyone's entry (the role whose ID is the guild's), which every member
	// holds: Discord leaves it out of a member's roles. Only capabilities marked EveryoneOK and
	// groups holding @everyone reach it (ADR 0018 slice 2b).
	everyone roleEntry
	// hand are the capabilities a hand grant gives, each to the holders of its Permission.
	hand capBits
	// scopes are each scope's groups, by catalog index; scopeMembers its groups as named (the
	// defined ones) and its roles, scopeChanged whether an override assigned them.
	scopes       []uint64
	scopeMembers []Members
	scopeChanged []bool
	// grants are each capability's grant in force, by catalog index (zero for a locked one, and
	// in the fallback the defaults, whose groups then hold no role), capChanged whether an
	// override applies.
	grants     []core.Grant
	capChanged []bool
	// groups maps the defined group IDs to their bits.
	groups map[core.GroupID]int
	// skipped are the records not applied.
	skipped []Record
}

// fallback is the snapshot of an invalid document: the owner and Administrators only (ADR
// 0018 §7). Scopes resolve through Staff, which is then the owner and Administrators alone.
func fallback(c *Catalog) *snapshot {
	s := &snapshot{
		invalid: true, roles: map[snowflake.ID]roleEntry{}, groups: builtinBits(),
		grants: make([]core.Grant, len(c.caps)), capChanged: make([]bool, len(c.caps)),
	}
	for i := range c.caps {
		if !c.caps[i].Locked {
			s.grants[i] = c.caps[i].Default
		}
	}
	s.scopes, s.scopeMembers, s.scopeChanged = make([]uint64, len(c.scopes)), make([]Members, len(c.scopes)), make([]bool, len(c.scopes))
	for i := range c.scopes {
		s.scopes[i], s.scopeMembers[i].Groups = s.groupSet(c.scopes[i].Default), s.defined(c.scopes[i].Default)
	}
	return s
}

func builtinBits() map[core.GroupID]int {
	return map[core.GroupID]int{core.GroupStaff: staffBit, core.GroupModerators: moderatorBit}
}

// build resolves a valid document doc for guild against c: group roles, the grant in force for
// each capability (its override unless the record is stale or ignored, else its default), and
// each scope's groups and roles. A document failing Validate gives the fallback.
func build(c *Catalog, doc Settings) *snapshot {
	if err := doc.Validate(); err != nil {
		s := fallback(c)
		s.from = doc
		return s
	}
	s := &snapshot{from: doc, roles: map[snowflake.ID]roleEntry{}, groups: builtinBits()}
	members := map[core.GroupID][]snowflake.ID{
		// Moderators are staff (§3): their roles are Staff's too.
		core.GroupStaff:      slices.Concat(doc.StaffRoles, doc.ModeratorRoles),
		core.GroupModerators: doc.ModeratorRoles,
	}
	for _, r := range doc.StaffRoles {
		s.addGroup(r, staffBit)
	}
	for _, r := range doc.ModeratorRoles {
		s.addGroup(r, staffBit)
		s.addGroup(r, moderatorBit)
	}
	for i, g := range doc.Groups {
		bit := builtinGroups + i
		s.groups[core.GroupID(g.ID)] = bit
		members[core.GroupID(g.ID)] = g.Roles
		for _, r := range g.Roles {
			s.addGroup(r, bit)
		}
	}
	s.applyGrants(c, s.overrides(c, doc, members), members)
	s.applyScopes(c, doc, members)
	if doc.guild != 0 {
		s.everyone = s.roles[doc.guild]
	}
	return s
}

// applyGrants grants each unlocked capability by its override in grants, else its default.
func (s *snapshot) applyGrants(c *Catalog, grants map[core.CapID]core.Grant, members map[core.GroupID][]snowflake.ID) {
	s.grants, s.capChanged = make([]core.Grant, len(c.caps)), make([]bool, len(c.caps))
	for i := range c.caps {
		cp := &c.caps[i]
		if cp.Locked {
			continue
		}
		g, ok := grants[cp.ID]
		if !ok {
			g = cp.Default
		}
		s.grants[i], s.capChanged[i] = g, ok
		for _, grp := range g.Groups {
			for _, r := range members[grp] {
				s.grant(r, i)
			}
		}
		for _, r := range g.Roles {
			s.grant(r, i)
		}
		if g.Hand {
			s.hand.set(i)
		}
	}
}

// applyScopes resolves who is in each scope: its override in doc, else its default; a record for
// an undeclared scope is stale, and one naming @everyone, itself or through a group, is ignored:
// exempting or protecting every member is the feature switched off, which its own setting does.
func (s *snapshot) applyScopes(c *Catalog, doc Settings, members map[core.GroupID][]snowflake.ID) {
	scopes := map[core.ScopeID]Members{}
	for _, r := range doc.Scopes {
		g := core.Grant{Groups: groupIDs(r.Groups), Roles: r.Roles}
		switch _, ok := c.scopeIdx[core.ScopeID(r.Scope)]; {
		case !ok:
			s.skipped = append(s.skipped, Record{Kind: kindScope, ID: r.Scope, Stale: true})
		case namesEveryone(g, members, doc.guild):
			s.skipped = append(s.skipped, Record{Kind: kindScope, ID: r.Scope, Reason: ReasonEveryone, Via: everyoneVia(g, members, doc.guild)})
		default:
			scopes[core.ScopeID(r.Scope)] = Members{Groups: g.Groups, Roles: g.Roles}
		}
	}
	s.scopes, s.scopeMembers, s.scopeChanged = make([]uint64, len(c.scopes)), make([]Members, len(c.scopes)), make([]bool, len(c.scopes))
	for i := range c.scopes {
		in, ok := scopes[c.scopes[i].ID]
		if !ok {
			in = Members{Groups: c.scopes[i].Default}
		}
		in.Groups = s.defined(in.Groups)
		s.scopes[i], s.scopeMembers[i], s.scopeChanged[i] = s.groupSet(in.Groups), in, ok
		for _, r := range in.Roles {
			e := s.roles[r]
			e.scopes |= 1 << i
			s.roles[r] = e
		}
	}
}

// overrides judges each grant record by the declaration rules and returns those that apply.
func (s *snapshot) overrides(c *Catalog, doc Settings, members map[core.GroupID][]snowflake.ID) map[core.CapID]core.Grant {
	out := map[core.CapID]core.Grant{}
	for _, r := range doc.Grants {
		cp, ok := c.Capability(core.CapID(r.Capability))
		g := core.Grant{Groups: groupIDs(r.Groups), Roles: r.Roles, Hand: r.Hand}
		var reason, via string
		switch {
		case !ok:
			s.skipped = append(s.skipped, Record{Kind: kindGrant, ID: r.Capability, Stale: true})
			continue
		case cp.Locked:
			reason = ReasonLocked
		case r.Hand && cp.Permission == 0:
			reason = ReasonHand
		case !cp.EveryoneOK && namesEveryone(g, members, doc.guild):
			reason, via = ReasonEveryone, everyoneVia(g, members, doc.guild)
		default:
			out[cp.ID] = g
			continue
		}
		s.skipped = append(s.skipped, Record{Kind: kindGrant, ID: r.Capability, Reason: reason, Via: via})
	}
	return out
}

// namesEveryone reports whether grant g, expanded to roles (its own and its groups'), holds
// @everyone (the role whose ID is the guild's).
func namesEveryone(g core.Grant, members map[core.GroupID][]snowflake.ID, guild snowflake.ID) bool {
	if guild == 0 {
		return false
	}
	if slices.Contains(g.Roles, guild) {
		return true
	}
	for _, grp := range g.Groups {
		if slices.Contains(members[grp], guild) {
			return true
		}
	}
	return false
}

// everyoneVia is the first group of g holding @everyone, when g doesn't name the role itself.
func everyoneVia(g core.Grant, members map[core.GroupID][]snowflake.ID, guild snowflake.ID) string {
	if slices.Contains(g.Roles, guild) {
		return ""
	}
	for _, grp := range g.Groups {
		if slices.Contains(members[grp], guild) {
			return string(grp)
		}
	}
	return ""
}

func groupIDs(ss []string) []core.GroupID {
	out := make([]core.GroupID, len(ss))
	for i, s := range ss {
		out[i] = core.GroupID(s)
	}
	return out
}

func (s *snapshot) addGroup(r snowflake.ID, bit int) {
	e := s.roles[r]
	e.groups |= 1 << bit
	s.roles[r] = e
}

func (s *snapshot) grant(r snowflake.ID, i int) {
	e := s.roles[r]
	e.caps.set(i)
	s.roles[r] = e
}

// defined is the defined groups among groups, in order.
func (s *snapshot) defined(groups []core.GroupID) []core.GroupID {
	out := make([]core.GroupID, 0, len(groups))
	for _, g := range groups {
		if _, ok := s.groups[g]; ok {
			out = append(out, g)
		}
	}
	return out
}

// groupSet is the bits of the defined groups among groups; an undefined one adds nothing.
func (s *snapshot) groupSet(groups []core.GroupID) uint64 {
	var out uint64
	for _, g := range groups {
		if bit, ok := s.groups[g]; ok {
			out |= 1 << bit
		}
	}
	return out
}

// check is Check's steps 2 to 5 for the capability at index i.
func (s *snapshot) check(cp *core.Capability, i int, m *core.Member) (bool, discord.Permissions) {
	if m.OwnerOrAdmin() {
		return true, 0
	}
	if cp.Locked {
		return false, 0
	}
	granted := s.everyone.caps.has(i) || !s.invalid && s.hand.has(i) && m.Permissions.Has(cp.Permission)
	for _, r := range m.RoleIDs {
		if granted {
			break
		}
		granted = s.roles[r].caps.has(i)
	}
	switch {
	case !granted:
		return false, 0
	case cp.Required && !m.Permissions.Has(cp.Permission):
		return false, cp.Permission
	}
	return true, 0
}

// memberGroups is the set of groups m is in: its roles' and @everyone's, and Staff for the owner
// and Administrators.
func (s *snapshot) memberGroups(m *core.Member) uint64 {
	g := s.everyone.groups
	if m.OwnerOrAdmin() {
		g |= 1 << staffBit
	}
	for _, r := range m.RoleIDs {
		g |= s.roles[r].groups
	}
	return g
}

// in is whether m is in the scope at index i: in one of its groups, or holding one of its roles.
func (s *snapshot) in(i int, m *core.Member) bool {
	if s.memberGroups(m)&s.scopes[i] != 0 {
		return true
	}
	return slices.ContainsFunc(m.RoleIDs, func(r snowflake.ID) bool { return s.roles[r].scopes&(1<<i) != 0 })
}
