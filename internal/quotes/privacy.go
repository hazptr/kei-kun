package quotes

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the module does with members' data: it reads a message to draw it, and keeps whose it
// was, not what it said.
func Privacy() core.Privacy {
	return core.Privacy{
		Reads: []core.Msg{msgPrivacyReads()},
		Keeps: []core.Kept{
			{
				Tables: []string{"quotes"}, What: msgPrivacyQuotesWhat(), Why: msgPrivacyQuotesWhy(),
				Until: msgPrivacyQuotesUntil(keepFor), ByFeature: true,
			},
			{Tables: []string{"quote_optouts"}, What: msgPrivacyRefusedWhat(), Why: msgPrivacyRefusedWhy(), Until: msgPrivacyRefusedUntil()},
		},
		Seen: []core.Msg{msgPrivacySeen()},
	}
}
