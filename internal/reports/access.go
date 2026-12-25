package reports

import "github.com/hazptr/kei-kun/internal/core"

// CapHandle is marking a report done.
const CapHandle core.CapID = "reports.handle"

// Capabilities are the module's: reports.handle, Staff. Reporting is open to everyone.
func Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapHandle, Label: msgCapHandle(), Help: msgCapHandleHelp(),
		Default: core.Grant{Groups: []core.GroupID{core.GroupStaff}},
	}}
}

// Capabilities implements core.Capable.
func (*Module) Capabilities() []core.Capability { return Capabilities() }
