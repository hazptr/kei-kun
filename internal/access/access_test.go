package access

import (
	"bytes"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
)

const (
	guild     = snowflake.ID(1000) // @everyone's ID
	owner     = snowflake.ID(1)
	user      = snowflake.ID(2)
	staffRole = snowflake.ID(10)
	modRole   = snowflake.ID(11)
	helpRole  = snowflake.ID(12)
	plainRole = snowflake.ID(13)
	goneRole  = snowflake.ID(14) // deleted in Discord: still listed, matches nobody holding it
)

// The test catalog: one of each flag.
const (
	capView    core.CapID   = "test.view"     // Staff
	capWarn    core.CapID   = "test.warn"     // Moderators
	capBan     core.CapID   = "test.ban"      // Moderators + hand, Ban Members required, dangerous
	capTags    core.CapID   = "test.tags"     // Staff + hand, Manage Messages grants
	capRead    core.CapID   = "test.read"     // Staff, sensitive
	capAdmin   core.CapID   = "test.admin"    // nobody but the owner and Administrators
	capStatus  core.CapID   = "test.status"   // Staff, everyone OK
	scopeExem  core.ScopeID = "test.exempt"   // Staff
	scopeNone  core.ScopeID = "test.no_xp"    // none
	capSetTest core.CapID   = "settings.test" // the scopes' editor
)

func msg(id string) core.Msg { return core.Msg{ID: core.MsgID(id), Pattern: id} }

func testCatalog(tb testing.TB) *Catalog {
	tb.Helper()
	staff, mods := []core.GroupID{core.GroupStaff}, []core.GroupID{core.GroupModerators}
	c, err := NewCatalog(
		Declarer{Name: "test", Caps: []core.Capability{
			{ID: capView, Label: msg("v"), Help: msg("v"), Default: core.Grant{Groups: staff}},
			{ID: capWarn, Label: msg("w"), Help: msg("w"), Default: core.Grant{Groups: mods}},
			{
				ID: capBan, Label: msg("b"), Help: msg("b"), Default: core.Grant{Groups: mods, Hand: true},
				Permission: discord.PermissionBanMembers, Required: true, Dangerous: true,
			},
			{
				ID: capTags, Label: msg("t"), Help: msg("t"), Default: core.Grant{Groups: staff, Hand: true},
				Permission: discord.PermissionManageMessages,
			},
			{ID: capRead, Label: msg("r"), Help: msg("r"), Default: core.Grant{Groups: staff}, Sensitive: true},
			{ID: capAdmin, Label: msg("a"), Help: msg("a")},
			{ID: capStatus, Label: msg("st"), Help: msg("st"), Default: core.Grant{Groups: staff}, EveryoneOK: true},
		}, Scopes: []core.Scope{
			{ID: scopeExem, Label: msg("e"), Help: msg("e"), Search: msg("e"), Default: staff},
			{ID: scopeNone, Label: msg("n"), Help: msg("n"), Search: msg("n")},
		}},
		Declarer{Name: "settings", Caps: []core.Capability{{ID: capSetTest, Label: msg("s"), Help: msg("s"), Default: core.Grant{Groups: staff}}}},
		Declarer{Name: Name, Caps: Capabilities()},
	)
	if err != nil {
		tb.Fatal(err)
	}
	return c
}

func newService(tb testing.TB, doc Settings) *Service {
	tb.Helper()
	doc.guild = guild
	return New(testCatalog(tb), core.Fixed(doc), nil, slog.New(slog.DiscardHandler))
}

func member(roles []snowflake.ID, perms discord.Permissions) core.Member {
	return core.Member{UserID: user, GuildOwnerID: owner, RoleIDs: roles, Permissions: perms}
}

func roles(ids ...snowflake.ID) []snowflake.ID { return ids }

// baseDoc() is the tests' document: staffRole and goneRole are Staff, modRole Moderators.
func baseDoc() Settings {
	return Settings{StaffRoles: roles(staffRole, goneRole), ModeratorRoles: roles(modRole)}
}

// TestCheck walks Check's five steps.
func TestCheck(t *testing.T) {
	t.Parallel()
	withGrant := func(g ...GrantRecord) Settings {
		d := baseDoc()
		d.Groups = []Group{{ID: "helpers", Name: "Helpers", Roles: roles(helpRole)}}
		d.Grants = g
		return d
	}
	ownerOnly := core.Member{UserID: owner, GuildOwnerID: owner, RoleIDs: roles(plainRole)}
	admin := member(roles(plainRole), discord.PermissionAdministrator)
	tests := []struct {
		name    string
		doc     Settings
		m       core.Member
		c       core.CapID
		ok      bool
		missing discord.Permissions
	}{
		{"undeclared", baseDoc(), admin, "test.nothing", false, 0},
		{"owner without an Administrator role", baseDoc(), ownerOnly, capBan, true, 0},
		{"owner, locked", baseDoc(), ownerOnly, CapManage, true, 0},
		{"administrator, locked", baseDoc(), admin, CapManage, true, 0},
		{"administrator, nobody's", baseDoc(), admin, capAdmin, true, 0},
		{"staff, locked", baseDoc(), member(roles(staffRole), 0), CapManage, false, 0},
		{"staff role", baseDoc(), member(roles(plainRole, staffRole), 0), capView, true, 0},
		{"moderators are staff", baseDoc(), member(roles(modRole), 0), capView, true, 0},
		{"staff isn't a moderator", baseDoc(), member(roles(staffRole), 0), capWarn, false, 0},
		{"moderator", baseDoc(), member(roles(modRole), 0), capWarn, true, 0},
		{"plain member", baseDoc(), member(roles(plainRole), discord.PermissionManageGuild), capView, false, 0},
		{"no roles", baseDoc(), member(nil, 0), capView, false, 0},
		{"hand grant", baseDoc(), member(roles(plainRole), discord.PermissionManageMessages), capTags, true, 0},
		{"hand, required held", baseDoc(), member(nil, discord.PermissionBanMembers), capBan, true, 0},
		{"required missing", baseDoc(), member(roles(modRole), 0), capBan, false, discord.PermissionBanMembers},
		{"required held", baseDoc(), member(roles(modRole), discord.PermissionBanMembers), capBan, true, 0},
		{"not granted, permission alone isn't hand", baseDoc(), member(nil, discord.PermissionBanMembers|discord.PermissionManageGuild), capView, false, 0},
		{"deleted role matches nobody", baseDoc(), member(roles(plainRole), 0), capView, false, 0},
		{
			"override replaces the default", withGrant(GrantRecord{Capability: string(capView), Groups: []string{"helpers"}}),
			member(roles(staffRole), 0), capView, false, 0,
		},
		{
			"override to a group", withGrant(GrantRecord{Capability: string(capView), Groups: []string{"helpers"}}),
			member(roles(helpRole), 0), capView, true, 0,
		},
		{
			"override to a role", withGrant(GrantRecord{Capability: string(capWarn), Roles: roles(plainRole)}),
			member(roles(plainRole), 0), capWarn, true, 0,
		},
		{
			"override without subjects: admins only", withGrant(GrantRecord{Capability: string(capView)}),
			member(roles(staffRole), 0), capView, false, 0,
		},
		{
			"hand off", withGrant(GrantRecord{Capability: string(capTags), Groups: []string{"staff"}}),
			member(nil, discord.PermissionManageMessages), capTags, false, 0,
		},
		{
			"ignored record: locked, default stands", withGrant(GrantRecord{Capability: string(CapManage), Roles: roles(plainRole)}),
			member(roles(plainRole), 0), CapManage, false, 0,
		},
		{
			"ignored record: everyone on a dangerous cap", withGrant(GrantRecord{Capability: string(capBan), Roles: roles(guild)}),
			member(roles(guild, modRole), discord.PermissionBanMembers), capBan, true, 0,
		},
		{"ignored record: everyone via a group, default stands", func() Settings {
			d := withGrant(GrantRecord{Capability: string(capRead), Groups: []string{"helpers"}})
			d.Groups[0].Roles = roles(helpRole, guild)
			return d
		}(), member(roles(guild), 0), capRead, false, 0},
		{
			"everyone OK: @everyone holds it for a member with no roles", withGrant(GrantRecord{Capability: string(capStatus), Roles: roles(guild)}),
			member(nil, 0), capStatus, true, 0,
		},
		{"everyone OK through a group", func() Settings {
			d := withGrant(GrantRecord{Capability: string(capStatus), Groups: []string{"helpers"}})
			d.Groups[0].Roles = roles(guild)
			return d
		}(), member(roles(plainRole), 0), capStatus, true, 0},
		{
			"ignored record: everyone on a plain cap", withGrant(GrantRecord{Capability: string(capWarn), Roles: roles(guild)}),
			member(nil, 0), capWarn, false, 0,
		},
		{"ignored record: everyone on a plain cap via a group", func() Settings {
			d := withGrant(GrantRecord{Capability: string(capWarn), Groups: []string{"helpers"}})
			d.Groups[0].Roles = roles(helpRole, guild)
			return d
		}(), member(roles(helpRole), 0), capWarn, false, 0},
		{
			"stale record leaves the rest", withGrant(GrantRecord{Capability: "gone.cap"}, GrantRecord{Capability: string(capWarn), Groups: []string{"helpers"}}),
			member(roles(helpRole), 0), capWarn, true, 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newService(t, tt.doc)
			ok, missing := s.Check(tt.m, tt.c)
			if ok != tt.ok || missing != tt.missing {
				t.Errorf("Check = %v, %v; want %v, %v", ok, missing, tt.ok, tt.missing)
			}
			if s.Can(tt.m, tt.c) != tt.ok {
				t.Error("Can disagrees with Check")
			}
		})
	}
}

// TestIn: scopes resolve through groups and their own roles; the owner and Administrators are in Staff
// and nowhere else without a role.
func TestIn(t *testing.T) {
	t.Parallel()
	doc := baseDoc()
	doc.Groups = []Group{{ID: "muted", Name: "Muted", Roles: roles(helpRole)}}
	doc.Scopes = []ScopeRecord{{Scope: string(scopeNone), Groups: []string{"muted"}}, {Scope: "gone.scope"}}
	s := newService(t, doc)
	admin := member(nil, discord.PermissionAdministrator)
	ownerOnly := core.Member{UserID: owner, GuildOwnerID: owner}
	tests := []struct {
		name  string
		m     core.Member
		scope core.ScopeID
		want  bool
	}{
		{"staff role, Staff scope", member(roles(staffRole), 0), scopeExem, true},
		{"moderator, Staff scope", member(roles(modRole), 0), scopeExem, true},
		{"administrator, Staff scope", admin, scopeExem, true},
		{"owner, Staff scope", ownerOnly, scopeExem, true},
		{"plain, Staff scope", member(roles(plainRole), discord.PermissionBanMembers), scopeExem, false},
		{"custom group", member(roles(helpRole), 0), scopeNone, true},
		{"administrator not in a custom group", admin, scopeNone, false},
		{"staff not in a custom group", member(roles(staffRole), 0), scopeNone, false},
		{"undeclared scope", admin, "test.nothing", false},
	}
	for _, tt := range tests {
		if got := s.In(tt.m, tt.scope); got != tt.want {
			t.Errorf("%s: In = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestScopeRoles: a role of a scope's own puts its members in, in that scope alone, beside its groups; it
// replaces the default like a group does, gives no capability and no group, and nobody is in a scope
// without a subject.
func TestScopeRoles(t *testing.T) {
	t.Parallel()
	doc := baseDoc()
	doc.Groups = []Group{{ID: "muted", Name: "Muted", Roles: roles(helpRole)}}
	doc.Scopes = []ScopeRecord{{Scope: string(scopeExem), Groups: []string{"muted"}, Roles: roles(plainRole)}}
	s := newService(t, doc)
	plain := member(roles(77, plainRole), 0)
	if !s.In(plain, scopeExem) || !s.In(member(roles(helpRole), 0), scopeExem) {
		t.Error("the role or the group beside it isn't in")
	}
	if s.In(plain, scopeNone) || s.In(member(roles(staffRole), 0), scopeExem) || s.In(member(nil, discord.PermissionAdministrator), scopeExem) {
		t.Error("in another scope, or by the replaced default")
	}
	if caps := s.Caps(plain); len(caps) != 0 {
		t.Errorf("the role gives %v", caps)
	}
	if e := s.Explain(plain); len(e.Groups) != 0 || !slices.Contains(e.Scopes, ScopeAnswer{ID: scopeExem, In: true}) || !slices.Contains(e.Scopes, ScopeAnswer{ID: scopeNone}) {
		t.Errorf("explained as %+v %+v", e.Groups, e.Scopes)
	}
	if got, want := s.Roles(scopeExem), roles(helpRole, plainRole); !slices.Equal(got, want) {
		t.Errorf("roles %v, want %v", got, want)
	}

	doc.Scopes = []ScopeRecord{{Scope: string(scopeExem)}}
	if s := newService(t, doc); s.In(member(roles(staffRole), 0), scopeExem) || len(s.Roles(scopeExem)) != 0 {
		t.Error("someone is in a scope emptied")
	}
}

// TestScopeRolesEveryone: a scope record naming @everyone's role itself is ignored whole: its scope runs
// on its default, and @everyone never exempts or lets in every member.
func TestScopeRolesEveryone(t *testing.T) {
	t.Parallel()
	doc := baseDoc()
	doc.Scopes = []ScopeRecord{{Scope: string(scopeExem), Roles: roles(plainRole, guild)}, {Scope: string(scopeNone), Roles: roles(guild)}}
	s := newService(t, doc)
	if s.In(member(roles(plainRole), 0), scopeExem) || s.In(member(nil, 0), scopeNone) || !s.In(member(roles(staffRole), 0), scopeExem) {
		t.Error("the record applied")
	}
	if got := s.Skipped(); len(got) != 2 || got[0].String() != "scope test.exempt ignored: names @everyone" || got[0].Via != "" {
		t.Errorf("skipped %+v", got)
	}
}

// TestLastScope: the last scope the catalog holds has its own bit, and one more is refused.
func TestLastScope(t *testing.T) {
	t.Parallel()
	d := Declarer{Name: "x", Caps: []core.Capability{{ID: "x.edit", Label: msg("l"), Help: msg("h")}}}
	for i := range maxScopes {
		d.Scopes = append(d.Scopes, core.Scope{ID: core.ScopeID(fmt.Sprintf("x.s%d", i)), Label: msg("l"), Help: msg("h"), Search: msg("s"), Editor: "x.edit"})
	}
	cat, err := NewCatalog(d)
	if err != nil {
		t.Fatal(err)
	}
	last := d.Scopes[maxScopes-1].ID
	s := New(cat, core.Fixed(Settings{Scopes: []ScopeRecord{{Scope: string(last), Roles: roles(plainRole)}}}), nil, slog.New(slog.DiscardHandler))
	if m := member(roles(plainRole), 0); !s.In(m, last) || s.In(m, d.Scopes[0].ID) || s.In(member(roles(helpRole), 0), last) {
		t.Error("the last scope's role isn't in it alone")
	}
	d.Scopes = append(d.Scopes, core.Scope{ID: "x.more", Label: msg("l"), Help: msg("h"), Search: msg("s"), Editor: "x.edit"})
	if _, err := NewCatalog(d); err == nil {
		t.Error("a scope too many is taken")
	}
}

// TestRoles: a scope's roles are those of all its groups, each once and in order; none when a scope
// is without a group, isn't declared, or while the document is invalid.
func TestRoles(t *testing.T) {
	t.Parallel()
	doc := baseDoc()
	doc.Groups = []Group{{ID: "more", Name: "More", Roles: roles(helpRole, staffRole, 1)}, {ID: "all", Name: "All", Roles: roles(guild)}}
	doc.Scopes = []ScopeRecord{{Scope: string(scopeExem), Groups: []string{"more", "staff"}}, {Scope: string(scopeNone), Groups: []string{"all"}}}
	s := newService(t, doc)
	want := roles(1, staffRole, modRole, helpRole, goneRole) // moderators are staff
	if got := s.Roles(scopeExem); !slices.Equal(got, want) {
		t.Errorf("roles %v, want %v", got, want)
	}
	for _, scope := range []core.ScopeID{scopeNone, "test.nothing"} {
		if got := s.Roles(scope); len(got) != 0 {
			t.Errorf("%s: %v, want none", scope, got)
		}
	}
	if got := New(testCatalog(t), nil, []core.FieldError{core.ErrText("staff_roles", "broken")}, slog.New(slog.DiscardHandler)).Roles(scopeExem); len(got) != 0 {
		t.Errorf("invalid document: %v", got)
	}
}

// TestGrantedTo: a capability's roles are the grant's own and its groups', @everyone and by hand apart; nobody
// for a locked one, an undeclared one, and any while the document is invalid.
func TestGrantedTo(t *testing.T) {
	t.Parallel()
	doc := baseDoc()
	doc.Groups = []Group{{ID: "all", Name: "All", Roles: roles(guild, helpRole)}}
	doc.Grants = []GrantRecord{{Capability: string(capStatus), Groups: []string{"all"}}, {Capability: string(capRead), Groups: []string{"moderators"}, Roles: roles(helpRole)}}
	s := newService(t, doc)
	invalid := New(testCatalog(t), nil, []core.FieldError{core.ErrText("staff_roles", "broken")}, slog.New(slog.DiscardHandler))
	for _, tt := range []struct {
		s              *Service
		c              core.CapID
		roles          []snowflake.ID
		everyone, hand bool
	}{
		{s, capView, roles(staffRole, modRole, goneRole), false, false},
		{s, capBan, roles(modRole), false, true},
		{s, capRead, roles(modRole, helpRole), false, false},
		{s, capStatus, roles(helpRole), true, false},
		{s, capAdmin, nil, false, false},
		{s, CapManage, nil, false, false},
		{s, "test.nothing", nil, false, false},
		{invalid, capView, nil, false, false},
		{invalid, capBan, nil, false, false},
	} {
		if got, everyone, hand := tt.s.GrantedTo(tt.c); !slices.Equal(got, tt.roles) || everyone != tt.everyone || hand != tt.hand {
			t.Errorf("%s: %v, everyone %v, hand %v; want %v, %v, %v", tt.c, got, everyone, hand, tt.roles, tt.everyone, tt.hand)
		}
	}
}

// TestInvalidDocument: a document failing Validate, or none stored validly, leaves the owner and
// Administrators only, hand grants ignored too; scopes resolve through that Staff; health Down.
func TestInvalidDocument(t *testing.T) {
	t.Parallel()
	bad := baseDoc()
	bad.StaffRoles = roles(staffRole, guild) // @everyone in staff_roles: a document rule
	bad.Grants = []GrantRecord{{Capability: string(capView), Roles: roles(plainRole)}}
	invalid := newService(t, bad)
	none := New(testCatalog(t), nil, []core.FieldError{core.ErrText("staff_roles", "broken")}, slog.New(slog.DiscardHandler))
	for name, s := range map[string]*Service{"invalid": invalid, "none stored": none} {
		check := func(what string, m core.Member, c core.CapID, want bool) {
			t.Helper()
			if got := s.Can(m, c); got != want {
				t.Errorf("%s: %s: Can(%s) = %v, want %v", name, what, c, got, want)
			}
		}
		check("staff role", member(roles(staffRole), 0), capView, false)
		check("moderator role", member(roles(modRole), discord.PermissionBanMembers), capBan, false)
		check("hand grant ignored", member(nil, discord.PermissionBanMembers), capBan, false)
		check("hand grant ignored", member(nil, discord.PermissionManageMessages), capTags, false)
		check("hand-granted role ignored", member(roles(plainRole), 0), capView, false)
		check("administrator", member(nil, discord.PermissionAdministrator), capBan, true)
		check("owner", core.Member{UserID: owner, GuildOwnerID: owner}, CapManage, true)
		if s.In(member(roles(staffRole), 0), scopeExem) || !s.In(member(nil, discord.PermissionAdministrator), scopeExem) {
			t.Errorf("%s: scopes don't resolve through the fallback Staff", name)
		}
		if h := s.Health(t.Context()); h.Worst() != core.StateDown || !strings.Contains(healthtest.Problems(&h), "only the owner and Administrators have access") {
			t.Errorf("%s: health %+v", name, h)
		}
	}
}

// TestValidate: the document rules.
func TestValidate(t *testing.T) {
	t.Parallel()
	group := func(id, name string, rs ...snowflake.ID) Group { return Group{ID: id, Name: name, Roles: rs} }
	many := make([]snowflake.ID, MaxGroupRoles+1)
	for i := range many {
		many[i] = snowflake.ID(100 + i)
	}
	tests := []struct {
		name string
		doc  Settings
		want string // "" valid; else a substring of the error
	}{
		{"empty", Settings{}, ""},
		{"full", Settings{
			StaffRoles: roles(1), ModeratorRoles: roles(2), Groups: []Group{group("helpers", "Helpers", 3)},
			Grants: []GrantRecord{{Capability: "mod.ban", Groups: []string{"staff", "helpers"}, Roles: roles(4), Hand: true}},
			Scopes: []ScopeRecord{{Scope: "antispam.exempt", Groups: []string{"moderators"}, Roles: roles(4)}},
		}, ""},
		{"everyone in staff_roles", Settings{StaffRoles: roles(guild)}, "staff_roles: holds @everyone"},
		{"everyone in moderator_roles", Settings{ModeratorRoles: roles(5, guild)}, "moderator_roles: holds @everyone"},
		{"everyone in a custom group is no document rule", Settings{Groups: []Group{group("all", "All", guild)}}, ""},
		{"zero role", Settings{StaffRoles: roles(0)}, "staff_roles: contains 0"},
		{"repeated role", Settings{ModeratorRoles: roles(5, 5)}, "moderator_roles: lists 5 twice"},
		{"too many roles", Settings{StaffRoles: many}, "staff_roles: must have at most 25"},
		{"group roles too many", Settings{Groups: []Group{group("a", "A", many...)}}, "groups.1.roles: must have at most 25"},
		{"bad group ID", Settings{Groups: []Group{group("Has Space", "A")}}, `groups.1.id: must be 1 to 32 of a-z, 0-9 and -, not "Has Space"`},
		{"built-in group ID", Settings{Groups: []Group{group("staff", "A")}}, `groups.1.id: is "staff", a built-in group`},
		{"repeated group ID", Settings{Groups: []Group{group("a", "A"), group("a", "B")}}, "groups.2.id: is the same as in item 1"},
		{"names unique case-insensitively", Settings{Groups: []Group{group("a", "Helpers"), group("b", "HELPERS")}}, "groups.2.name: is the same as in item 1"},
		{"undefined group", Settings{Grants: []GrantRecord{{Capability: "mod.ban", Groups: []string{"helpers"}}}}, `grants.1.groups: "helpers" is no group`},
		{"group named twice", Settings{Scopes: []ScopeRecord{{Scope: "a.b", Groups: []string{"staff", "staff"}}}}, `scopes.1.groups: lists "staff" twice`},
		{"two grants for one capability", Settings{Grants: []GrantRecord{{Capability: "mod.ban"}, {Capability: "mod.ban"}}}, "grants.2.capability: is the same as in item 1"},
		{"two records for one scope", Settings{Scopes: []ScopeRecord{{Scope: "a.b"}, {Scope: "a.b"}}}, "scopes.2.scope: is the same as in item 1"},
		{"capability not an ID", Settings{Grants: []GrantRecord{{Capability: "Mod Ban"}}}, `grants.1.capability: must be an ID`},
		{"scope not an ID", Settings{Scopes: []ScopeRecord{{Scope: "nodot"}}}, `scopes.1.scope: must be an ID`},
		{"scope role zero", Settings{Scopes: []ScopeRecord{{Scope: "a.b", Roles: roles(0)}}}, "scopes.1.roles: contains 0"},
		{"scope role twice", Settings{Scopes: []ScopeRecord{{Scope: "a.b", Roles: roles(4, 4)}}}, "scopes.1.roles: lists 4 twice"},
		{"scope roles too many", Settings{Scopes: []ScopeRecord{{Scope: "a.b", Roles: many}}}, "scopes.1.roles: must have at most 25"},
		{"everyone in a scope is no document rule", Settings{Scopes: []ScopeRecord{{Scope: "a.b", Roles: roles(guild)}}}, ""},
		{"grant role zero", Settings{Grants: []GrantRecord{{Capability: "a.b", Roles: roles(0)}}}, "grants.1.roles: contains 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.doc.guild = guild
			err := tt.doc.Validate()
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("Validate = %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("Validate = %v, want %q", err, tt.want)
			}
		})
	}
}

// TestDeclarationRules: records breaking a declaration rule are ignored one by one (stale for
// an unknown capability or scope), reported, never dropped, and the rest applies; health is
// Degraded naming them.
func TestDeclarationRules(t *testing.T) {
	t.Parallel()
	doc := baseDoc()
	doc.Groups = []Group{{ID: "helpers", Name: "Helpers", Roles: roles(helpRole, guild)}}
	doc.Grants = []GrantRecord{
		{Capability: "gone.cap"},
		{Capability: string(CapManage), Groups: []string{"staff"}},
		{Capability: string(capView), Hand: true},
		{Capability: string(capBan), Groups: []string{"helpers"}},
		{Capability: string(capRead), Roles: roles(guild)},
		{Capability: string(capWarn), Groups: []string{"helpers"}},
		{Capability: string(capStatus), Groups: []string{"helpers"}}, // everyone OK
		{Capability: string(capTags), Groups: []string{"mods"}},
	}
	doc.Groups = append(doc.Groups, Group{ID: "mods", Name: "Mods", Roles: roles(modRole)})
	doc.Scopes = []ScopeRecord{
		{Scope: "gone.scope"},
		{Scope: string(scopeNone), Groups: []string{"helpers"}},
		{Scope: string(scopeExem), Groups: []string{"mods"}},
	}
	s := newService(t, doc)
	skipped := s.Skipped()
	got := make([]string, len(skipped))
	for i, r := range skipped {
		got[i] = r.String()
	}
	want := []string{
		"grant gone.cap: stale", "grant access.manage ignored: locked",
		"grant test.view ignored: hand without a permission", "grant test.ban ignored: names @everyone",
		"grant test.read ignored: names @everyone", "grant test.warn ignored: names @everyone",
		"scope gone.scope: stale", "scope test.no_xp ignored: names @everyone",
	}
	if !slices.Equal(got, want) {
		t.Errorf("skipped = %q\nwant %q", got, want)
	}
	if !s.Can(member(nil, 0), capStatus) || !s.Can(member(roles(modRole), 0), capTags) || s.Can(member(roles(staffRole), 0), capTags) {
		t.Error("the valid records didn't apply")
	}
	if s.Can(member(roles(helpRole), 0), capWarn) || s.In(member(nil, 0), scopeNone) || !s.In(member(roles(modRole), 0), scopeExem) {
		t.Error("a record naming @everyone applied")
	}
	if !s.Can(member(roles(staffRole), 0), capView) {
		t.Error("an ignored record's capability isn't on its default")
	}
	h := s.Health(t.Context())
	if h.Worst() != core.StateDegraded {
		t.Errorf("health = %s", healthtest.Text(&h))
	}
	invalid := New(testCatalog(t), nil, []core.FieldError{core.ErrText("staff_roles", "broken")}, slog.New(slog.DiscardHandler))
	healthtest.Golden(t, []healthtest.Case{
		{Name: "valid", Health: newService(t, baseDoc()).Health(t.Context())},
		{Name: "records ignored and stale", Health: h},
		{Name: "not valid", Health: invalid.Health(t.Context())},
	})
}

// TestReload: a new document (as settings.Live installs one) is used at the next check; the same
// one isn't rebuilt.
func TestReload(t *testing.T) {
	t.Parallel()
	d := Settings{StaffRoles: roles(staffRole), guild: guild}
	src := settingstest.NewLive(d)
	s := New(testCatalog(t), src, nil, slog.New(slog.DiscardHandler))
	m := member(roles(helpRole), 0)
	if s.Can(m, capView) {
		t.Fatal("helper is staff before the change")
	}
	first := s.snap.Load()
	_ = s.Can(m, capView)
	if s.snap.Load() != first {
		t.Error("rebuilt without a change")
	}
	next := Settings{StaffRoles: roles(staffRole, helpRole), guild: guild}
	src.Set(next)
	if !s.Can(m, capView) {
		t.Error("the new document isn't in force")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if !s.Can(m, capView) {
				t.Error("concurrent check lost the document")
			}
		})
	}
	wg.Wait()
}

// TestUndeclaredLoggedOnce: an undeclared capability is logged once at error.
func TestUndeclaredLoggedOnce(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	d := baseDoc()
	d.guild = guild
	s := New(testCatalog(t), core.Fixed(d), nil, slog.New(slog.NewTextHandler(&buf, nil)))
	for range 3 {
		s.Can(member(nil, 0), "test.nothing")
		s.In(member(nil, 0), "test.nothing")
	}
	if n := strings.Count(buf.String(), "undeclared access ID"); n != 2 {
		t.Errorf("%d records: %s", n, buf.String())
	}
}

// TestCatalogRefuses: the start-up failures of the declarations.
func TestCatalogRefuses(t *testing.T) {
	t.Parallel()
	c := func(id core.CapID) core.Capability { return core.Capability{ID: id, Label: msg("l"), Help: msg("h")} }
	set := Declarer{Name: "settings", Caps: []core.Capability{c("settings.x")}}
	tooMany := Declarer{Name: "x"}
	for i := range maxCaps + 1 {
		tooMany.Caps = append(tooMany.Caps, c(core.CapID("x.c"+string(rune('a'+i%26))+strings.Repeat("z", i/26))))
	}
	tests := []struct {
		name string
		ds   []Declarer
		want string
	}{
		{"public as an ID", []Declarer{{Name: "x", Caps: []core.Capability{c(core.Public)}}}, "core.Public"},
		{"wrong prefix", []Declarer{{Name: "x", Caps: []core.Capability{c("y.a")}}}, `capability "y.a" of x`},
		{"bad characters", []Declarer{{Name: "x", Caps: []core.Capability{c("x.A")}}}, `capability "x.A"`},
		{"duplicate", []Declarer{{Name: "x", Caps: []core.Capability{c("x.a"), c("x.a")}}}, "declared twice"},
		{"duplicate declarer", []Declarer{{Name: "x"}, {Name: "x"}}, "repeated"},
		{"required without permission", []Declarer{{Name: "x", Caps: []core.Capability{{ID: "x.a", Label: msg("l"), Help: msg("h"), Required: true}}}}, "without a Permission"},
		{"hand without permission", []Declarer{{Name: "x", Caps: []core.Capability{{ID: "x.a", Label: msg("l"), Help: msg("h"), Default: core.Grant{Hand: true}}}}}, "without a Permission"},
		{"locked with a default", []Declarer{{Name: "x", Caps: []core.Capability{{ID: "x.a", Label: msg("l"), Help: msg("h"), Locked: true, Default: core.Grant{Groups: []core.GroupID{core.GroupStaff}}}}}}, "locked"},
		{"default names a custom group", []Declarer{{Name: "x", Caps: []core.Capability{{ID: "x.a", Label: msg("l"), Help: msg("h"), Default: core.Grant{Groups: []core.GroupID{"helpers"}}}}}}, "built-in group"},
		{"no label", []Declarer{{Name: "x", Caps: []core.Capability{{ID: "x.a"}}}}, "catalog messages"},
		{"everyone OK and dangerous", []Declarer{{Name: "x", Caps: []core.Capability{{ID: "x.a", Label: msg("l"), Help: msg("h"), EveryoneOK: true, Dangerous: true}}}}, "everyone OK with"},
		{"everyone OK and sensitive", []Declarer{{Name: "x", Caps: []core.Capability{{ID: "x.a", Label: msg("l"), Help: msg("h"), EveryoneOK: true, Sensitive: true}}}}, "everyone OK with"},
		{"too many capabilities", []Declarer{tooMany}, "exceed the 128-bit"},
		{"public scope editor", []Declarer{set, {Name: "x", Scopes: []core.Scope{{ID: "x.s", Label: msg("l"), Help: msg("h"), Search: msg("s"), Editor: core.Public}}}}, "editor core.Public"},
		{"undeclared scope editor", []Declarer{set, {Name: "x", Scopes: []core.Scope{{ID: "x.s", Label: msg("l"), Help: msg("h"), Search: msg("s"), Editor: "x.nothing"}}}}, "editor x.nothing is no declared"},
		{"default editor undeclared", []Declarer{{Name: "x", Scopes: []core.Scope{{ID: "x.s", Label: msg("l"), Help: msg("h"), Search: msg("s")}}}}, "editor settings.x is no declared"},
		{"scope without other words", []Declarer{set, {Name: "x", Scopes: []core.Scope{{ID: "x.s", Label: msg("l"), Help: msg("h"), Editor: "settings.x"}}}}, "scope x.s: label, help and search"},
		{"scope prefix", []Declarer{set, {Name: "x", Scopes: []core.Scope{{ID: "y.s", Label: msg("l"), Help: msg("h"), Search: msg("s"), Editor: "settings.x"}}}}, `scope "y.s" of x`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewCatalog(tt.ds...); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("NewCatalog = %v, want %q", err, tt.want)
			}
		})
	}
	if _, err := NewCatalog(set, Declarer{Name: "x", Scopes: []core.Scope{{ID: "x.s", Label: msg("l"), Help: msg("h"), Search: msg("s"), Editor: "settings.x"}}}); err != nil {
		t.Errorf("valid: %v", err)
	}
}

// BenchmarkCheck is the hot path (ADR 0018 §9): 250 roles of which 40 granted, members with 8
// roles, a grant to @everyone; under 200 ns and no allocation.
func BenchmarkCheck(b *testing.B) {
	doc := Settings{guild: guild}
	for i := range 20 {
		doc.StaffRoles = append(doc.StaffRoles, snowflake.ID(5000+i))
	}
	for i := range 20 {
		doc.ModeratorRoles = append(doc.ModeratorRoles, snowflake.ID(6000+i))
	}
	// @everyone holds an everyone-OK capability (ADR 0018 §4), so every check reads its entry too.
	doc.Grants = []GrantRecord{{Capability: string(capStatus), Roles: roles(guild)}}
	s := New(testCatalog(b), core.Fixed(doc), nil, slog.New(slog.DiscardHandler))
	rs := make([]snowflake.ID, 0, 8)
	for i := range 7 {
		rs = append(rs, snowflake.ID(9000+i)) // ungranted roles of the 250
	}
	rs = append(rs, 6019)
	m := member(rs, discord.PermissionSendMessages)
	b.Run("Can", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !s.Can(m, capWarn) {
				b.Fatal("refused")
			}
		}
	})
	b.Run("Can everyone", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !s.Can(m, capStatus) {
				b.Fatal("refused")
			}
		}
	})
	b.Run("In", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !s.In(m, scopeExem) {
				b.Fatal("not in")
			}
		}
	})
}

// TestCheckAllocs pins the benchmark's no-allocation claim in the normal test run.
//
//nolint:paralleltest // AllocsPerRun refuses a parallel test
func TestCheckAllocs(t *testing.T) {
	doc := baseDoc()
	doc.Scopes = []ScopeRecord{{Scope: string(scopeNone), Roles: roles(plainRole)}}
	s := newService(t, doc)
	m := member(roles(modRole, plainRole), 0)
	if n := testing.AllocsPerRun(100, func() { s.Can(m, capWarn); s.In(m, scopeExem); s.In(m, scopeNone) }); n != 0 {
		t.Errorf("%v allocations per check", n)
	}
}
