package access

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
)

// The snapshot's widths (ADR 0018 §1, §9): a capability bitset of 128 and a group bitset of 64.
// Raising one is a change to the bitset width, made deliberately. A role's scopes are a bitset of 64.
const (
	maxCaps   = 128
	maxGroups = 64
	maxScopes = 64
	// builtinGroups are Staff and Moderators, bits 0 and 1.
	builtinGroups = 2
)

// Declarer is one declarer's capabilities and scopes: a module (its Name), or one of main's
// non-module declarers (the dashboard, the settings API, the access service itself).
type Declarer struct {
	Name   string
	Caps   []core.Capability
	Scopes []core.Scope
}

// Of is m's declarations: its Capabilities and Scopes when it is core.Capable or core.Scoped.
func Of(m core.Module) Declarer {
	d := Declarer{Name: m.Name()}
	if c, ok := m.(core.Capable); ok {
		d.Caps = c.Capabilities()
	}
	if s, ok := m.(core.Scoped); ok {
		d.Scopes = s.Scopes()
	}
	return d
}

// Catalog is every declared capability and scope, checked, in declaration order: a capability's
// index is its bit.
type Catalog struct {
	caps      []core.Capability
	capOwner  []string
	capIdx    map[core.CapID]int
	scopes    []core.Scope // Editor resolved
	scopeIdx  map[core.ScopeID]int
	declarers []Declarer
}

// NewCatalog checks the declarations and indexes them. It fails for a capability or scope whose
// ID isn't its declarer's name, a dot and [a-z0-9_.], one declared twice, core.Public as an ID,
// a Required or Hand capability without a Permission, a locked capability with a default grant,
// an EveryoneOK one that is also dangerous, sensitive or locked,
// a default naming a group other than Staff and Moderators or naming roles, a scope whose editor
// is core.Public or names a capability nobody declared ("" is "settings.<declarer>", which must
// be declared too), more than 128 capabilities, more than 64 scopes, and more groups than the group bitset holds.
func NewCatalog(ds ...Declarer) (*Catalog, error) {
	c := &Catalog{capIdx: map[core.CapID]int{}, scopeIdx: map[core.ScopeID]int{}, declarers: slices.Clone(ds)}
	var errs []error
	if builtinGroups+MaxCustomGroups > maxGroups {
		errs = append(errs, fmt.Errorf("access: %d groups exceed the %d-bit group set", builtinGroups+MaxCustomGroups, maxGroups))
	}
	names := map[string]bool{}
	for _, d := range ds {
		if d.Name == "" || names[d.Name] {
			errs = append(errs, fmt.Errorf("access: declarer %q empty or repeated", d.Name))
			continue
		}
		names[d.Name] = true
		errs = append(errs, c.addCaps(d)...)
	}
	if len(c.caps) > maxCaps {
		errs = append(errs, fmt.Errorf("access: %d capabilities exceed the %d-bit capability set", len(c.caps), maxCaps))
	}
	for _, d := range ds {
		for i := range d.Scopes {
			if err := c.addScope(d.Name, d.Scopes[i]); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if len(c.scopes) > maxScopes {
		errs = append(errs, fmt.Errorf("access: %d scopes exceed the %d-bit scope set", len(c.scopes), maxScopes))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, nil
}

// addCaps checks and indexes d's capabilities.
func (c *Catalog) addCaps(d Declarer) []error {
	var errs []error
	for i := range d.Caps {
		cp := &d.Caps[i]
		if err := checkCap(d.Name, cp); err != nil {
			errs = append(errs, err)
			continue
		}
		if _, dup := c.capIdx[cp.ID]; dup {
			errs = append(errs, fmt.Errorf("access: capability %s declared twice", cp.ID))
			continue
		}
		c.capIdx[cp.ID] = len(c.caps)
		c.caps = append(c.caps, *cp)
		c.capOwner = append(c.capOwner, d.Name)
	}
	return errs
}

// checkCap checks one capability of declarer owner.
func checkCap(owner string, cp *core.Capability) error {
	switch {
	case cp.ID == core.Public:
		return fmt.Errorf("access: %s declares core.Public, which is no capability", owner)
	case !validAccessID(string(cp.ID)) || !strings.HasPrefix(string(cp.ID), owner+"."):
		return fmt.Errorf("access: capability %q of %s: want %s.<name>, [a-z0-9_.]", cp.ID, owner, owner)
	case (cp.Required || cp.Default.Hand) && cp.Permission == 0:
		return fmt.Errorf("access: capability %s: Required or Hand without a Permission", cp.ID)
	case cp.Locked && (len(cp.Default.Groups) > 0 || cp.Default.Hand):
		return fmt.Errorf("access: capability %s: locked, so no default grant", cp.ID)
	case len(cp.Default.Roles) > 0:
		return fmt.Errorf("access: capability %s: a default names groups, never roles", cp.ID)
	case cp.Label.ID == "" || cp.Help.ID == "":
		return fmt.Errorf("access: capability %s: label and help are catalog messages", cp.ID)
	}
	if err := checkFlags(cp); err != nil {
		return err
	}
	return checkBuiltin(string(cp.ID), cp.Default.Groups)
}

// checkFlags refuses EveryoneOK beside a flag that keeps @everyone out.
func checkFlags(cp *core.Capability) error {
	if cp.EveryoneOK && (cp.Dangerous || cp.Sensitive || cp.Locked) {
		return fmt.Errorf("access: capability %s: everyone OK with dangerous, sensitive or locked", cp.ID)
	}
	return nil
}

// checkBuiltin refuses a default naming a group other than the built-in ones.
func checkBuiltin(id string, groups []core.GroupID) error {
	for _, g := range groups {
		if g != core.GroupStaff && g != core.GroupModerators {
			return fmt.Errorf("access: %s: a default names a built-in group, not %q", id, g)
		}
	}
	return nil
}

// addScope checks one scope of declarer owner and adds it with its editor resolved.
func (c *Catalog) addScope(owner string, sc core.Scope) error {
	if !validAccessID(string(sc.ID)) || !strings.HasPrefix(string(sc.ID), owner+".") {
		return fmt.Errorf("access: scope %q of %s: want %s.<name>, [a-z0-9_.]", sc.ID, owner, owner)
	}
	if _, dup := c.scopeIdx[sc.ID]; dup {
		return fmt.Errorf("access: scope %s declared twice", sc.ID)
	}
	if sc.Label.ID == "" || sc.Help.ID == "" || sc.Search.ID == "" {
		return fmt.Errorf("access: scope %s: label, help and search are catalog messages", sc.ID)
	}
	if err := checkBuiltin(string(sc.ID), sc.Default); err != nil {
		return err
	}
	switch sc.Editor {
	case core.Public:
		return fmt.Errorf("access: scope %s: editor core.Public", sc.ID)
	case "":
		sc.Editor = core.CapID("settings." + owner)
	}
	if _, ok := c.capIdx[sc.Editor]; !ok {
		return fmt.Errorf("access: scope %s: editor %s is no declared capability", sc.ID, sc.Editor)
	}
	c.scopeIdx[sc.ID] = len(c.scopes)
	c.scopes = append(c.scopes, sc)
	return nil
}

// Capabilities returns every declared capability, in declaration order.
func (c *Catalog) Capabilities() []core.Capability { return slices.Clone(c.caps) }

// Scopes returns every declared scope with its editor resolved, in declaration order.
func (c *Catalog) Scopes() []core.Scope { return slices.Clone(c.scopes) }

// Declarers returns the declarers, in order.
func (c *Catalog) Declarers() []Declarer { return slices.Clone(c.declarers) }

// Capability returns the declared capability id.
func (c *Catalog) Capability(id core.CapID) (core.Capability, bool) {
	i, ok := c.capIdx[id]
	if !ok {
		return core.Capability{}, false
	}
	return c.caps[i], true
}

// Declared reports whether id is a declared capability.
func (c *Catalog) Declared(id core.CapID) bool {
	_, ok := c.capIdx[id]
	return ok
}
