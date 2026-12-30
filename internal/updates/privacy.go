package updates

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the module does with members' data: an update names who wrote, changed and ended it.
func Privacy() core.Privacy {
	return core.Privacy{Keeps: []core.Kept{{
		Tables: []string{"status_updates"}, What: msgPrivacyUpdatesWhat(), Why: msgPrivacyUpdatesWhy(), Staff: true,
	}}}
}
