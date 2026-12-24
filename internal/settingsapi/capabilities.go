package settingsapi

import (
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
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

// capFeatures edits the modules group: the dashboard's capability (dashboard.CapFeatures), which
// this section doesn't import, so the modes and the restart are one permission (ADR 0032 §6).
const capFeatures core.CapID = "dashboard.features"

// CapGroup is the capability that edits group's unprotected keys.
func CapGroup(group string) core.CapID {
	if group == settings.ModulesGroup {
		return capFeatures
	}
	return core.CapID("settings." + group)
}

// Titled is what Capabilities needs of a settings group.
type Titled interface {
	Name() string
	Title() core.Msg
}

// Capabilities are the section's declarations for groups, the access group and the modules group
// (the dashboard declares its capability) left out: static,
// so main builds the catalog from the registry before the section exists.
func Capabilities[G Titled](groups []G) []core.Capability {
	staff := core.Grant{Groups: []core.GroupID{core.GroupStaff}}
	out := []core.Capability{{ID: CapView, Label: msgCapView(), Help: msgCapViewHelp(), Default: staff}}
	for _, g := range groups {
		if g.Name() == accessGroup || g.Name() == settings.ModulesGroup {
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

// missing is the 403 for a viewer without c.
func (a *API) missing(c core.CapID) *webapi.Error {
	label, ok := a.scopes.Label(c)
	if !ok { // never, for a registered module: main's tests check every setting's capability
		label = core.Literal(string(c))
	}
	return webapi.ErrMissingCapability(c, label)
}
