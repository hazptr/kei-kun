package filing

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what filing issues does with members' data under set. A filing's row is never deleted;
// its text, drafts and blocks go with the module's job.
func Privacy(set Settings) core.Privacy {
	off := set.Mode == ModeOff
	out := core.Privacy{Keeps: []core.Kept{
		{
			Tables: []string{"github_drafts"}, What: msgPrivacyDraftWhat(), Why: msgPrivacyDraftWhy(),
			Until: msgPrivacyDraftUntil(draftFor), ByFeature: true, Idle: off,
		},
		{
			Tables: []string{"github_filings"}, What: msgPrivacyTextWhat(), Why: msgPrivacyTextWhy(),
			Until: msgPrivacyTextUntil(bodyFor), ByFeature: true, Idle: off,
		},
		{Tables: []string{"github_filings"}, What: msgPrivacyFiledWhat(), Why: msgPrivacyFiledWhy(), Idle: off},
		{Tables: []string{"github_filings"}, What: msgPrivacyFiledStaffWhat(), Why: msgPrivacyFiledStaffWhy(), Idle: off, Staff: true},
		{
			Tables: []string{"github_filing_blocks"}, What: msgPrivacyBlockedWhat(), Why: msgPrivacyBlockedWhy(),
			Until: msgPrivacyBlockedUntil(), ByFeature: true, Idle: off,
		},
		{
			Tables: []string{"github_filing_account", "secrets"}, What: msgPrivacyAccountWhat(), Why: msgPrivacyAccountWhy(),
			Until: msgPrivacyAccountUntil(), Idle: true, Staff: true, // listed once an account is connected
		},
	}}
	if !off {
		out.Seen = []core.Msg{msgPrivacySeen()}
	}
	return out
}
