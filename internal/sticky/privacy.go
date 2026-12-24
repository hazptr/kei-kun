package sticky

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what stickies do with members' data: a sticky names who made and last changed it.
// Stickies are edited and deleted on the dashboard while the module is Off too.
func Privacy() core.Privacy {
	return core.Privacy{
		Reads: []core.Msg{msgPrivacyReads()},
		Keeps: []core.Kept{{
			Tables: []string{"stickies"}, What: msgPrivacyStickiesWhat(), Why: msgPrivacyStickiesWhy(),
			Until: msgPrivacyStickiesUntil(), Staff: true,
		}},
	}
}
