package dashboard

import (
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// CapUse is the dashboard's sign-in capability (ADR 0018 §11): webapi.CapUse, so a section open
// to every staff member names it without importing the dashboard. The others are in api.go,
// where the app reads them.
const CapUse = webapi.CapUse

// Capabilities are the dashboard's declarations: static, so main builds the catalog from them
// before the dashboard exists.
func Capabilities() []core.Capability {
	staff := core.Grant{Groups: []core.GroupID{core.GroupStaff}}
	return []core.Capability{
		{ID: CapUse, Label: msgCapUse(), Help: msgCapUseHelp(), Default: staff, Sensitive: true},
		{ID: CapHealth, Label: msgCapHealth(), Help: msgCapHealthHelp(), Default: staff},
		{ID: CapAudit, Label: msgCapAudit(), Help: msgCapAuditHelp(), Default: staff},
		{ID: CapFeatures, Label: msgCapFeatures(), Help: msgCapFeaturesHelp(), Dangerous: true},
		{ID: CapMemberData, Label: msgCapMemberData(), Help: msgCapMemberDataHelp(), Dangerous: true},
		{ID: CapSetup, Label: msgCapSetup(), Help: msgCapSetupHelp()},
	}
}

// Capabilities implements core.Capable.
func (*Dashboard) Capabilities() []core.Capability { return Capabilities() }
