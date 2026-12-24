package cases

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what cases keep about members: every case, never deleted.
func Privacy() core.Privacy {
	return core.Privacy{Keeps: []core.Kept{
		{Tables: []string{"cases"}, What: msgPrivacyCasesWhat(), Why: msgPrivacyCasesWhy(), Until: msgPrivacyCasesUntil()},
	}}
}
