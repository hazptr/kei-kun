// Package accesstest builds a real access service for a feature's tests: the catalog from the
// modules under test, and a fixed access document.
package accesstest

import (
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
)

// Access is access.Service, named here so tests outside internal/access import accesstest only
// (the access-consumers rule).
type Access = access.Service

// Settings is access.Settings, for the same reason.
type Settings = access.Settings

// GrantRecord is access.GrantRecord, for the same reason.
type GrantRecord = access.GrantRecord

// Group is access.Group, for the same reason.
type Group = access.Group

// ScopeRecord is access.ScopeRecord, for the same reason.
type ScopeRecord = access.ScopeRecord

// InScope is an access document with staff as Staff's roles and a custom group "extra" of roles
// assigned to scope besides Staff: a role a feature skips without being staff.
func InScope(staff []snowflake.ID, scope core.ScopeID, roles ...snowflake.ID) access.Settings {
	return access.Settings{
		StaffRoles: staff,
		Groups:     []access.Group{{ID: "extra", Name: "Extra", Roles: roles}},
		Scopes:     []access.ScopeRecord{{Scope: string(scope), Groups: []string{string(core.GroupStaff), "extra"}}},
	}
}

// Roles is an access document with staff as Staff's roles and mods as Moderators'.
func Roles(staff, mods []snowflake.ID) access.Settings {
	return access.Settings{StaffRoles: staff, ModeratorRoles: mods}
}

// InServer is doc in the server guild, whose ID is @everyone's: without it no role is @everyone.
func InServer(guild snowflake.ID, doc access.Settings) access.Settings {
	out := access.SettingsSpec(guild).Default()
	out.StaffRoles, out.ModeratorRoles, out.Groups, out.Grants, out.Scopes = doc.StaffRoles, doc.ModeratorRoles, doc.Groups, doc.Grants, doc.Scopes
	return out
}

// New returns the service over doc with the declarations of mods (and the dashboard's
// dashboard.use, which sections name, unless a module named dashboard declares its own), plus
// settings.<group> for each settings group that edits a scope of theirs. It fails tb on a catalog error.
func New(tb testing.TB, doc access.Settings, mods ...core.Module) *access.Service {
	tb.Helper()
	s, err := Service(doc, mods...)
	if err != nil {
		tb.Fatal(err)
	}
	return s
}

// Service is New for a fixture without a testing.TB, returning the catalog error.
func Service(doc access.Settings, mods ...core.Module) (*access.Service, error) {
	cat, err := catalog(mods)
	if err != nil {
		return nil, err
	}
	return access.New(cat, core.Fixed(doc), nil, slog.New(slog.DiscardHandler)), nil
}

// catalog is the catalog of mods' declarations, dashboard.use and their scopes' editors among the settings.
func catalog(mods []core.Module) (*access.Catalog, error) {
	var ds []access.Declarer
	if !slices.ContainsFunc(mods, func(m core.Module) bool { return m.Name() == "dashboard" }) {
		ds = append(ds, access.Declarer{Name: "dashboard", Caps: []core.Capability{{
			ID: "dashboard.use", Label: msg("Use the dashboard"), Help: msg("Sign in."),
			Default: core.Grant{Groups: []core.GroupID{core.GroupStaff}},
		}}})
	}
	var groups []string
	for _, m := range mods {
		d := Of(m)
		ds = append(ds, d)
		for i := range d.Scopes {
			sc := &d.Scopes[i]
			if sc.Editor == "" {
				groups = append(groups, d.Name)
			} else if group, ok := strings.CutPrefix(string(sc.Editor), "settings."); ok {
				groups = append(groups, group)
			}
		}
	}
	slices.Sort(groups)
	editors := access.Declarer{Name: "settings"}
	for _, group := range slices.Compact(groups) {
		editors.Caps = append(editors.Caps, core.Capability{
			ID: core.CapID("settings." + group), Label: msg("Edit " + group), Help: msg("Edit " + group + "."),
			Default: core.Grant{Groups: []core.GroupID{core.GroupStaff}},
		})
	}
	if len(editors.Caps) > 0 {
		ds = append(ds, editors)
	}
	return access.NewCatalog(ds...) //nolint:wrapcheck // the catalog's own error, for a test
}

// msg is a test catalog message: the catalog requires IDs on labels.
func msg(text string) core.Msg { return core.Msg{ID: "accesstest.label", Pattern: text} }

// Declaring is a module named name that declares caps and scopes and does nothing else: the
// declarations of a module under test built after its access service.
func Declaring(name string, caps []core.Capability, scopes []core.Scope) core.Module {
	return declaring{name: name, caps: caps, scopes: scopes}
}

type declaring struct {
	name   string
	caps   []core.Capability
	scopes []core.Scope
}

func (d declaring) Name() string                    { return d.name }
func (d declaring) Capabilities() []core.Capability { return d.caps }
func (d declaring) Scopes() []core.Scope            { return d.scopes }

// Doc is an access document a test can replace while the service runs.
type Doc struct {
	mu  sync.Mutex
	doc access.Settings
}

// NewDoc returns doc as a replaceable document.
func NewDoc(doc access.Settings) *Doc { return &Doc{doc: doc} }

// Current implements core.Source.
func (d *Doc) Current() access.Settings {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.doc
}

// Set installs doc, as a settings write does: its lists are copied, so the service sees a new
// document.
func (d *Doc) Set(doc access.Settings) {
	doc.StaffRoles, doc.ModeratorRoles = slices.Clone(doc.StaffRoles), slices.Clone(doc.ModeratorRoles)
	doc.Groups, doc.Grants, doc.Scopes = slices.Clone(doc.Groups), slices.Clone(doc.Grants), slices.Clone(doc.Scopes)
	d.mu.Lock()
	d.doc = doc
	d.mu.Unlock()
}

// Live is New over a replaceable document.
func Live(tb testing.TB, doc *Doc, mods ...core.Module) *access.Service {
	tb.Helper()
	cat, err := catalog(mods)
	if err != nil {
		tb.Fatal(err)
	}
	return access.New(cat, doc, nil, slog.New(slog.DiscardHandler))
}

// Invalid is New with no valid access document stored: the owner and Administrators only.
func Invalid(tb testing.TB, mods ...core.Module) *access.Service {
	tb.Helper()
	cat, err := catalog(mods)
	if err != nil {
		tb.Fatal(err)
	}
	return access.New(cat, nil, []core.FieldError{core.TextError("invalid for the test")}, slog.New(slog.DiscardHandler))
}

// Of is m's declarations: its Capabilities and Scopes when it is core.Capable or core.Scoped.
func Of(m core.Module) access.Declarer {
	d := access.Declarer{Name: m.Name()}
	if c, ok := m.(core.Capable); ok {
		d.Caps = c.Capabilities()
	}
	if s, ok := m.(core.Scoped); ok {
		d.Scopes = s.Scopes()
	}
	return d
}
