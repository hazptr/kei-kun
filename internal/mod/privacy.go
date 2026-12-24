package mod

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what Moderation does with members' data, besides the cases (package cases). A purge's
// row keeps the filters it ran with; nothing here is deleted by itself.
func Privacy() core.Privacy {
	return core.Privacy{
		Reads: []core.Msg{msgPrivacyReads()},
		Keeps: []core.Kept{
			{
				Tables: []string{"scheduled_actions"}, What: msgPrivacyScheduledWhat(), Why: msgPrivacyScheduledWhy(),
				Until: msgPrivacyScheduledUntil(),
			},
			{Tables: []string{"mod_channel_actions"}, What: msgPrivacyChannelsWhat(), Why: msgPrivacyChannelsWhy()},
			{Tables: []string{"mod_channel_actions"}, What: msgPrivacyChannelStaffWhat(), Why: msgPrivacyChannelStaffWhy(), Staff: true},
		},
	}
}
