package levels

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what Levels does with members' data. No row is ever deleted, a member's who left
// neither, but for the queue of role changes, whose rows go once done.
func Privacy() core.Privacy {
	return core.Privacy{
		Reads: []core.Msg{msgPrivacyReads()},
		Seen:  []core.Msg{msgPrivacySeen()},
		Keeps: []core.Kept{
			{Tables: []string{"xp", "level_role_syncs"}, What: msgPrivacyXpWhat(), Why: msgPrivacyXpWhy()},
			{Tables: []string{"xp_changes"}, What: msgPrivacyChangesWhat(), Why: msgPrivacyChangesWhy()},
		},
	}
}
