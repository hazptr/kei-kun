package access

import (
	"cmp"
	"slices"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// The Access page's side of the document (ADR 0018 §8): what a save changes, record by record,
// what each change needs, and what the running code would refuse in the result. Pure: the page
// (accessapi) loads and writes the group, this decides.

// Kinds of Change, and of Record ("grant", "scope").
const (
	KindStaff      = "staff_roles"
	KindModerators = "moderator_roles"
	KindGroup      = "group"
	KindGrant      = "grant"
	KindScope      = "scope"
)

// Change is one difference between two documents: the built-in groups' roles, or one record by
// its ID (a group's id, a grant's capability, a scope record's scope). Order is no difference.
type Change struct {
	Kind string // KindStaff, KindModerators, KindGroup, KindGrant or KindScope
	ID   string // the group, capability or scope; "" for KindStaff and KindModerators
	// Added: the record is new; Removed: it is gone (a grant or scope record: reset to default).
	Added, Removed bool
	// Name is a group's new name, when it changed or the group is new; "" otherwise.
	Name string
	// AddRoles and DropRoles, AddGroups and DropGroups are what the record (or the built-in
	// group) gained and lost, sorted; for an added record all it holds, for a removed one nothing.
	AddRoles, DropRoles   []snowflake.ID
	AddGroups, DropGroups []string
	// Hand is a grant's new hand when it changed, or the grant is new and hand is on.
	Hand *bool
}

// Diff is every difference from base to next, in the document's order: Staff's roles,
// Moderators', the groups, the grants, the scope records; within each kind by ID. A pure
// reorder is no difference.
func Diff(base, next Settings) []Change {
	var out []Change
	if c, ok := roleChange(KindStaff, "", base.StaffRoles, next.StaffRoles); ok {
		out = append(out, c)
	}
	if c, ok := roleChange(KindModerators, "", base.ModeratorRoles, next.ModeratorRoles); ok {
		out = append(out, c)
	}
	out = append(out, diffRecords(KindGroup, base.Groups, next.Groups, func(g Group) string { return g.ID }, groupChange)...)
	out = append(out, diffRecords(KindGrant, base.Grants, next.Grants, func(g GrantRecord) string { return g.Capability }, grantChange)...)
	out = append(out, diffRecords(KindScope, base.Scopes, next.Scopes, func(r ScopeRecord) string { return r.Scope }, scopeChange)...)
	return out
}

// diffRecords pairs base's and next's records of one kind by key and asks change for each pair
// (a missing side is nil), sorted by ID.
func diffRecords[R any](kind string, base, next []R, key func(R) string, change func(kind, id string, b, n *R) (Change, bool)) []Change {
	ids := map[string][2]*R{}
	for i := range base {
		p := ids[key(base[i])]
		p[0] = &base[i]
		ids[key(base[i])] = p
	}
	for i := range next {
		p := ids[key(next[i])]
		p[1] = &next[i]
		ids[key(next[i])] = p
	}
	var out []Change
	for id, p := range ids {
		if c, ok := change(kind, id, p[0], p[1]); ok {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b Change) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func groupChange(kind, id string, b, n *Group) (Change, bool) {
	switch {
	case b == nil:
		c, _ := roleChange(kind, id, nil, n.Roles)
		c.Added, c.Name = true, n.Name
		return c, true
	case n == nil:
		return Change{Kind: kind, ID: id, Removed: true}, true
	}
	c, changed := roleChange(kind, id, b.Roles, n.Roles)
	if b.Name != n.Name {
		c.Name, changed = n.Name, true
	}
	return c, changed
}

func grantChange(kind, id string, b, n *GrantRecord) (Change, bool) {
	switch {
	case b == nil:
		c, _ := roleChange(kind, id, nil, n.Roles)
		c.Added, c.AddGroups = true, sortedSet(n.Groups)
		if n.Hand {
			c.Hand = &n.Hand
		}
		return c, true
	case n == nil:
		return Change{Kind: kind, ID: id, Removed: true}, true
	}
	c, changed := roleChange(kind, id, b.Roles, n.Roles)
	c.AddGroups, c.DropGroups = setDiff(b.Groups, n.Groups)
	if b.Hand != n.Hand {
		c.Hand = &n.Hand
	}
	return c, changed || len(c.AddGroups)+len(c.DropGroups) > 0 || c.Hand != nil
}

func scopeChange(kind, id string, b, n *ScopeRecord) (Change, bool) {
	switch {
	case b == nil:
		c, _ := roleChange(kind, id, nil, n.Roles)
		c.Added, c.AddGroups = true, sortedSet(n.Groups)
		return c, true
	case n == nil:
		return Change{Kind: kind, ID: id, Removed: true}, true
	}
	c, changed := roleChange(kind, id, b.Roles, n.Roles)
	c.AddGroups, c.DropGroups = setDiff(b.Groups, n.Groups)
	return c, changed || len(c.AddGroups)+len(c.DropGroups) > 0
}

// roleChange is the change of a role list from b to n, and whether there is one.
func roleChange(kind, id string, b, n []snowflake.ID) (Change, bool) {
	c := Change{Kind: kind, ID: id}
	c.AddRoles, c.DropRoles = setDiff(b, n)
	return c, len(c.AddRoles)+len(c.DropRoles) > 0
}

// setDiff is what n has that b hasn't, and what b has that n hasn't, each sorted and once.
func setDiff[E cmp.Ordered](b, n []E) (added, dropped []E) {
	for _, e := range sortedSet(n) {
		if !slices.Contains(b, e) {
			added = append(added, e)
		}
	}
	for _, e := range sortedSet(b) {
		if !slices.Contains(n, e) {
			dropped = append(dropped, e)
		}
	}
	return added, dropped
}

func sortedSet[E cmp.Ordered](s []E) []E {
	out := slices.Clone(s)
	slices.Sort(out)
	return slices.Compact(out)
}

// Need is the capability a change needs (ADR 0018 §8): a scope record's editor, every other
// change (the groups' roles, a group, a grant, a scope record nothing declares) access.manage.
func (c *Catalog) Need(ch Change) core.CapID {
	if ch.Kind == KindScope {
		if i, ok := c.scopeIdx[core.ScopeID(ch.ID)]; ok {
			return c.scopes[i].Editor
		}
	}
	return CapManage
}

// Touched reports whether ch adds or changes the record r (a removal touches nothing left).
func (ch Change) Touched(r Record) bool {
	return !ch.Removed && ch.Kind == r.Kind && ch.ID == r.ID
}

// Refused are the records of next a save from base may not leave (ADR 0018 §7): every record
// the running code wouldn't apply in next (Resolve's Skipped) that the changes add or change,
// or that applied in base. A record already not applied in base and untouched is carried over
// as it is. Both documents must pass Validate.
func (c *Catalog) Refused(base, next Settings, changes []Change) []Record {
	type key struct{ kind, id string }
	failed := map[key]bool{}
	for _, r := range build(c, base).skipped {
		failed[key{r.Kind, r.ID}] = true
	}
	inBase := map[key]bool{}
	for _, g := range base.Grants {
		inBase[key{KindGrant, g.Capability}] = true
	}
	for _, r := range base.Scopes {
		inBase[key{KindScope, r.Scope}] = true
	}
	var out []Record
	for _, r := range build(c, next).skipped {
		k := key{r.Kind, r.ID}
		touched := slices.ContainsFunc(changes, func(ch Change) bool { return ch.Touched(r) })
		if touched || inBase[k] && !failed[k] {
			out = append(out, r)
		}
	}
	return out
}

// Resolved is a document resolved against the catalog, as the Access page shows it: each
// capability's grant in force and whether an override applies, each scope's members and whether
// an override applies, and the records not applied. Invalid: the document fails Validate, and
// every value is the fallback's (the defaults, their groups holding no role).
type Resolved struct {
	Invalid      bool
	Grants       map[core.CapID]core.Grant
	CapChanged   map[core.CapID]bool
	Scopes       map[core.ScopeID]Members
	ScopeChanged map[core.ScopeID]bool
	Skipped      []Record
}

// Resolve resolves doc as the service would, were it in force.
func (c *Catalog) Resolve(doc Settings) Resolved {
	s := build(c, doc)
	out := Resolved{
		Invalid: s.invalid, Grants: map[core.CapID]core.Grant{}, CapChanged: map[core.CapID]bool{},
		Scopes: map[core.ScopeID]Members{}, ScopeChanged: map[core.ScopeID]bool{}, Skipped: s.skipped,
	}
	for i := range c.caps {
		out.Grants[c.caps[i].ID], out.CapChanged[c.caps[i].ID] = s.grants[i], s.capChanged[i]
	}
	for i := range c.scopes {
		out.Scopes[c.scopes[i].ID], out.ScopeChanged[c.scopes[i].ID] = s.scopeMembers[i], s.scopeChanged[i]
	}
	return out
}

// Holder answers what a member holds with doc in force, as the service would: the Access page
// authorises a change against the document it applies to, not the one in force when the
// request's session was checked.
func (c *Catalog) Holder(doc Settings) func(m core.Member, id core.CapID) bool {
	s := build(c, doc)
	return func(m core.Member, id core.CapID) bool {
		i, ok := c.capIdx[id]
		if !ok {
			return false
		}
		held, _ := s.check(&c.caps[i], i, &m)
		return held
	}
}

// Scope is the declared scope id with its editor resolved.
func (c *Catalog) Scope(id core.ScopeID) (core.Scope, bool) {
	i, ok := c.scopeIdx[id]
	if !ok {
		return core.Scope{}, false
	}
	return c.scopes[i], true
}

// BuiltinName is a built-in group's name (Staff, Moderators); false for any other group.
func BuiltinName(g core.GroupID) (core.Msg, bool) {
	switch g {
	case core.GroupStaff:
		return msgGroupStaff(), true
	case core.GroupModerators:
		return msgGroupModerators(), true
	}
	return core.Msg{}, false
}

// Guild is the bound server's ID, @everyone's, as the document was built for it.
func (s Settings) Guild() snowflake.ID { return s.guild }

// Why says how a member holds a capability: as the owner or an Administrator, or through the
// grant in force (its groups the member is in, its roles they hold, @everyone, the hand
// permission). Empty for a capability they don't hold.
type Why struct {
	Owner, Admin bool
	Groups       []core.GroupID
	Roles        []snowflake.ID
	Everyone     bool
	Hand         bool
}

// why is how m is granted the capability at index i of snap; zero when granted is false.
func (s *snapshot) why(cp *core.Capability, i int, m *core.Member, granted bool) Why {
	if !granted {
		return Why{}
	}
	switch {
	case m.UserID != 0 && m.UserID == m.GuildOwnerID:
		return Why{Owner: true}
	case m.OwnerOrAdmin():
		return Why{Admin: true}
	}
	var w Why
	g := s.grants[i]
	in := s.memberGroups(m)
	for _, grp := range g.Groups {
		if bit, ok := s.groups[grp]; ok && in&(1<<bit) != 0 {
			w.Groups = append(w.Groups, grp)
		}
	}
	for _, r := range g.Roles {
		if slices.Contains(m.RoleIDs, r) {
			w.Roles = append(w.Roles, r)
		}
	}
	w.Everyone = s.from.guild != 0 && slices.Contains(g.Roles, s.from.guild)
	w.Hand = !s.invalid && g.Hand && m.Permissions.Has(cp.Permission)
	return w
}
