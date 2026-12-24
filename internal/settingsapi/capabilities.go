package settingsapi

import (
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The settings capabilities (ADR 0018 §8), generated from the registry: settings.view reads every
// group the section serves, settings.<group> edits that group's unprotected keys, and
// settings.protected the protected ones.
const (
	CapView      core.CapID = "settings.view"
	CapProtected core.CapID = "settings.protected"
)

// accessGroup is the access service's settings group: never served here, so holding a settings
// capability can never edit grants. Its own routes on the Access page read and write it.
const accessGroup = "access"

// CapGroup is the capability that edits group's unprotected keys.
func CapGroup(group string) core.CapID { return core.CapID("settings." + group) }

// Titled is what Capabilities needs of a settings group.
type Titled interface {
	Name() string
	Title() core.Msg
}

// Capabilities are the section's declarations for groups, the access group left out: static,
// so main builds the catalog from the registry before the section exists.
func Capabilities[G Titled](groups []G) []core.Capability {
	staff := core.Grant{Groups: []core.GroupID{core.GroupStaff}}
	out := []core.Capability{{ID: CapView, Label: msgCapView(), Help: msgCapViewHelp(), Default: staff}}
	for _, g := range groups {
		if g.Name() == accessGroup {
			continue
		}
		out = append(out, core.Capability{
			ID: CapGroup(g.Name()), Label: msgCapGroup(g.Title()), Help: msgCapGroupHelp(g.Title()), Default: staff,
		})
	}
	return append(out, core.Capability{
		ID: CapProtected, Label: msgCapProtected(), Help: msgCapProtectedHelp(), Dangerous: true,
	})
}

// missing is the 403 for a viewer without c, its label as the section declares it, or for a
// setting's own capability as its module does.
func (a *API) missing(c core.CapID) *webapi.Error {
	if c == CapProtected {
		return webapi.ErrMissingCapability(c, msgCapProtected())
	}
	for _, g := range a.groups {
		if CapGroup(g.Name()) == c {
			return webapi.ErrMissingCapability(c, msgCapGroup(g.Title()))
		}
	}
	label, ok := a.scopes.Label(c)
	if !ok { // never, for a registered module: main's tests check every setting's capability
		label = core.Literal(string(c))
	}
	return webapi.ErrMissingCapability(c, label)
}
