package tags

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what Tags does with members' data: a tag names its owner. Tags are edited and deleted
// on the dashboard while the module is Off too.
func Privacy() core.Privacy {
	return core.Privacy{
		Reads: []core.Msg{msgPrivacyReads()},
		Keeps: []core.Kept{{
			Tables: []string{"tags", "tag_names"}, What: msgPrivacyTagsWhat(), Why: msgPrivacyTagsWhy(),
			Until: msgPrivacyTagsUntil(), Staff: true,
		}},
	}
}
