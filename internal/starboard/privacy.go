package starboard

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the module does with members' data: it keeps which messages it posted, not what they
// said or who starred them.
func Privacy() core.Privacy {
	return core.Privacy{
		Reads: []core.Msg{msgPrivacyReads()},
		Keeps: []core.Kept{{
			Tables: []string{"starboard_posts"}, What: msgPrivacyPostsWhat(), Why: msgPrivacyPostsWhy(),
			Until: msgPrivacyPostsUntil(maxAgeDays), ByFeature: true,
		}},
		Seen: []core.Msg{msgPrivacyShows()},
	}
}
