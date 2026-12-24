package modlog

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what Logging does with members' data under set; copies is whether files are copied.
// The hourly purge deletes all of it but the hashes, and runs only with the module.
func Privacy(set Settings, copies bool) core.Privacy {
	return core.Privacy{
		Reads: []core.Msg{msgPrivacyReads()},
		Keeps: []core.Kept{
			{
				Tables: []string{"message_cache"}, What: msgPrivacyCachedWhat(), Why: msgPrivacyCachedWhy(),
				Until: msgPrivacyCachedUntil(set.CacheTTL), ByFeature: true,
			},
			{
				Tables: []string{"message_log"}, What: msgPrivacyLoggedWhat(), Why: msgPrivacyLoggedWhy(),
				Until: msgPrivacyLoggedUntil(set.LogTTL), ByFeature: true,
			},
			{
				Tables: []string{"attachment_copies"}, What: msgPrivacyFilesWhat(), Why: msgPrivacyFilesWhy(),
				Until: msgPrivacyFilesUntil(), ByFeature: true, Idle: !copies || !set.AttachmentCopies,
			},
			{
				Tables: []string{"member_events"}, What: msgPrivacyMembersWhat(), Why: msgPrivacyMembersWhy(),
				Until: msgPrivacyMembersUntil(set.MemberEventsTTL), ByFeature: true,
			},
			{
				Tables: []string{"attachment_removed"}, What: msgPrivacyRemovedWhat(), Why: msgPrivacyRemovedWhy(),
				Idle: true, Staff: true, // listed once a file was removed
			},
		},
	}
}
