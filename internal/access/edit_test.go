package access

import (
	"reflect"
	"slices"
	"testing"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// editDoc is baseDoc with a helpers group, a grant and a scope record, built for the test guild.
func editDoc() Settings {
	d := baseDoc()
	d.guild = guild
	d.Groups = []Group{{ID: "helpers", Name: "Helpers", Roles: roles(helpRole)}, {ID: "trial", Name: "Trial", Roles: roles(plainRole)}}
	d.Grants = []GrantRecord{{Capability: string(capView), Groups: []string{"helpers", string(core.GroupStaff)}, Roles: roles(plainRole)}}
	d.Scopes = []ScopeRecord{{Scope: string(scopeExem), Groups: []string{"helpers"}}}
	return d
}

// TestDiff: each kind of difference record by record, sorted by ID; a reorder of records,
// roles or groups is none.
func TestDiff(t *testing.T) {
	t.Parallel()
	on := true
	tests := []struct {
		name string
		edit func(d *Settings)
		want []Change
	}{
		{"none", func(*Settings) {}, nil},
		{"reorder only", func(d *Settings) {
			slices.Reverse(d.StaffRoles)
			slices.Reverse(d.Groups)
			slices.Reverse(d.Grants[0].Groups)
		}, nil},
		{"staff and moderators", func(d *Settings) {
			d.StaffRoles = roles(staffRole, plainRole)
			d.ModeratorRoles = nil
		}, []Change{
			{Kind: KindStaff, AddRoles: roles(plainRole), DropRoles: roles(goneRole)},
			{Kind: KindModerators, DropRoles: roles(modRole)},
		}},
		{"group renamed, added, removed", func(d *Settings) {
			d.Groups[0].Name = "Helpers 2"
			d.Groups[1] = Group{ID: "new", Name: "New", Roles: roles(modRole)}
		}, []Change{
			{Kind: KindGroup, ID: "helpers", Name: "Helpers 2"},
			{Kind: KindGroup, ID: "new", Added: true, Name: "New", AddRoles: roles(modRole)},
			{Kind: KindGroup, ID: "trial", Removed: true},
		}},
		{"grant changed and added", func(d *Settings) {
			d.Grants[0].Groups = []string{string(core.GroupStaff), "trial"}
			d.Grants[0].Hand = true
			d.Grants = append(d.Grants, GrantRecord{Capability: string(capWarn), Roles: roles(modRole), Hand: true})
		}, []Change{
			{Kind: KindGrant, ID: string(capView), AddGroups: []string{"trial"}, DropGroups: []string{"helpers"}, Hand: &on},
			{Kind: KindGrant, ID: string(capWarn), Added: true, AddRoles: roles(modRole), Hand: &on},
		}},
		{"grant and scope reset", func(d *Settings) {
			d.Grants, d.Scopes = nil, nil
		}, []Change{
			{Kind: KindGrant, ID: string(capView), Removed: true},
			{Kind: KindScope, ID: string(scopeExem), Removed: true},
		}},
		{"scope groups", func(d *Settings) {
			d.Scopes[0].Groups = []string{"trial"}
			d.Scopes = append(d.Scopes, ScopeRecord{Scope: string(scopeNone)})
		}, []Change{
			{Kind: KindScope, ID: string(scopeExem), AddGroups: []string{"trial"}, DropGroups: []string{"helpers"}},
			{Kind: KindScope, ID: string(scopeNone), Added: true},
		}},
		{"scope roles", func(d *Settings) {
			d.Scopes[0].Roles = roles(plainRole)
			d.Scopes = append(d.Scopes, ScopeRecord{Scope: string(scopeNone), Groups: []string{"trial"}, Roles: roles(modRole, helpRole)})
		}, []Change{
			{Kind: KindScope, ID: string(scopeExem), AddRoles: roles(plainRole)},
			{Kind: KindScope, ID: string(scopeNone), Added: true, AddRoles: roles(modRole, helpRole), AddGroups: []string{"trial"}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			next := editDoc()
			next.StaffRoles = slices.Clone(next.StaffRoles)
			next.Groups = slices.Clone(next.Groups)
			next.Grants = slices.Clone(next.Grants)
			next.Grants[0].Groups = slices.Clone(next.Grants[0].Groups)
			next.Scopes = slices.Clone(next.Scopes)
			tt.edit(&next)
			if got := Diff(editDoc(), next); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Diff =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

// TestNeed: a scope record needs its scope's editor; everything else, an undeclared scope's
// record included, access.manage.
func TestNeed(t *testing.T) {
	t.Parallel()
	c := testCatalog(t)
	for _, tt := range []struct {
		ch   Change
		want core.CapID
	}{
		{Change{Kind: KindScope, ID: string(scopeExem)}, capSetTest},
		{Change{Kind: KindScope, ID: string(scopeExem), Removed: true}, capSetTest},
		{Change{Kind: KindScope, ID: "gone.scope", Removed: true}, CapManage},
		{Change{Kind: KindGrant, ID: string(capView)}, CapManage},
		{Change{Kind: KindGroup, ID: "helpers"}, CapManage},
		{Change{Kind: KindStaff}, CapManage},
	} {
		if got := c.Need(tt.ch); got != tt.want {
			t.Errorf("Need(%+v) = %s, want %s", tt.ch, got, tt.want)
		}
	}
}

// TestRefused: a record the result wouldn't apply is refused when the save adds or changes it,
// or when it applied in base; one already skipped in base and untouched is carried over.
func TestRefused(t *testing.T) {
	t.Parallel()
	c := testCatalog(t)
	stale := GrantRecord{Capability: "gone.cap", Roles: roles(plainRole)}
	tests := []struct {
		name       string
		base, next func(d *Settings)
		want       []string
	}{
		{"fine", nil, func(d *Settings) { d.Grants[0].Roles = roles(modRole) }, nil},
		{"locked added", nil, func(d *Settings) {
			d.Grants = append(d.Grants, GrantRecord{Capability: string(CapManage), Roles: roles(plainRole)})
		}, []string{"grant " + string(CapManage)}},
		{"@everyone directly", nil, func(d *Settings) { d.Grants[0].Roles = roles(guild) }, []string{"grant " + string(capView)}},
		{
			"@everyone joins a granted group", nil, func(d *Settings) { d.Groups[0].Roles = roles(guild) },
			[]string{"grant " + string(capView), "scope " + string(scopeExem)},
		},
		{
			"@everyone directly in a scope", nil, func(d *Settings) {
				d.Scopes = []ScopeRecord{{Scope: string(scopeExem), Roles: roles(plainRole, guild)}}
			},
			[]string{"scope " + string(scopeExem)},
		},
		{"stale added", nil, func(d *Settings) { d.Grants = append(d.Grants, stale) }, []string{"grant gone.cap"}},
		{
			"stale carried", func(d *Settings) { d.Grants = append(d.Grants, stale) },
			func(d *Settings) { d.Grants = append(d.Grants, stale); d.StaffRoles = roles(staffRole) }, nil,
		},
		{
			"stale changed", func(d *Settings) { d.Grants = append(d.Grants, stale) },
			func(d *Settings) {
				d.Grants = append(d.Grants, GrantRecord{Capability: "gone.cap", Roles: roles(modRole)})
			},
			[]string{"grant gone.cap"},
		},
		{"stale removed", func(d *Settings) { d.Grants = append(d.Grants, stale) }, func(*Settings) {}, nil},
		{"hand without a permission", nil, func(d *Settings) { d.Grants[0].Hand = true }, []string{"grant " + string(capView)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			base, next := editDoc(), editDoc()
			if tt.base != nil {
				tt.base(&base)
			}
			tt.next(&next)
			refused := c.Refused(base, next, Diff(base, next))
			got := make([]string, 0, len(refused))
			for _, r := range refused {
				got = append(got, r.Kind+" "+r.ID)
			}
			if len(got) == 0 {
				got = nil
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Refused = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestResolve: the grant and scope groups in force, whether each is an override, and the
// skipped records; an invalid document resolves to the fallback.
func TestResolve(t *testing.T) {
	t.Parallel()
	c := testCatalog(t)
	doc := editDoc()
	doc.Grants = append(doc.Grants, GrantRecord{Capability: "gone.cap"})
	doc.Scopes[0].Roles = roles(plainRole)
	r := c.Resolve(doc)
	if r.Invalid {
		t.Fatal("valid document resolved invalid")
	}
	if g := r.Grants[capView]; !r.CapChanged[capView] || !slices.Equal(g.Roles, roles(plainRole)) {
		t.Errorf("test.view = %+v changed %v", g, r.CapChanged[capView])
	}
	if g := r.Grants[capWarn]; r.CapChanged[capWarn] || !slices.Equal(g.Groups, []core.GroupID{core.GroupModerators}) {
		t.Errorf("test.warn = %+v changed %v", g, r.CapChanged[capWarn])
	}
	if !r.ScopeChanged[scopeExem] || !reflect.DeepEqual(r.Scopes[scopeExem], Members{Groups: []core.GroupID{"helpers"}, Roles: roles(plainRole)}) {
		t.Errorf("test.exempt = %v changed %v", r.Scopes[scopeExem], r.ScopeChanged[scopeExem])
	}
	if len(r.Skipped) != 1 || r.Skipped[0].ID != "gone.cap" || !r.Skipped[0].Stale {
		t.Errorf("skipped = %+v", r.Skipped)
	}

	bad := editDoc()
	bad.Groups = append(bad.Groups, Group{ID: "helpers", Name: "Twice"})
	if r := c.Resolve(bad); !r.Invalid || r.CapChanged[capView] {
		t.Errorf("invalid document: %+v", r)
	}
}

// TestWhy: Explain says how a held capability is held, and nothing for one that isn't.
func TestWhy(t *testing.T) {
	t.Parallel()
	doc := editDoc()
	doc.Grants = append(doc.Grants, GrantRecord{Capability: string(capStatus), Roles: roles(guild)})
	s := newService(t, doc)
	answer := func(m core.Member, c core.CapID) CapAnswer {
		t.Helper()
		for _, a := range s.Explain(m).Caps {
			if a.ID == c {
				return a
			}
		}
		t.Fatalf("%s not explained", c)
		return CapAnswer{}
	}
	tests := []struct {
		name string
		m    core.Member
		c    core.CapID
		want Why
	}{
		{"owner", core.Member{UserID: owner, GuildOwnerID: owner}, capView, Why{Owner: true}},
		{"admin", member(nil, discord.PermissionAdministrator), capView, Why{Admin: true}},
		{"group and role", member(roles(helpRole, plainRole), 0), capView, Why{Groups: []core.GroupID{"helpers"}, Roles: roles(plainRole)}},
		{"hand", member(nil, discord.PermissionManageMessages), capTags, Why{Hand: true}},
		{"everyone", member(nil, 0), capStatus, Why{Everyone: true}},
		{"not held", member(roles(plainRole), 0), capWarn, Why{}},
	}
	for _, tt := range tests {
		if got := answer(tt.m, tt.c).Why; !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: Why = %+v, want %+v", tt.name, got, tt.want)
		}
	}
}
