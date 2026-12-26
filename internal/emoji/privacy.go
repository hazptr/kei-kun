package emoji

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the module does with members' data under set. Only the running module's own job
// deletes old suggestions; without a vote channel there are no new ones.
func Privacy(set Settings) core.Privacy {
	p := core.Privacy{Reads: []core.Msg{msgPrivacyReads()}, Keeps: []core.Kept{{
		Tables: []string{"emoji_suggestions"}, What: msgPrivacySuggestionsWhat(), Why: msgPrivacySuggestionsWhy(),
		Until: msgPrivacySuggestionsUntil(int(keepSuggestions.Hours() / 24)), ByFeature: true, Idle: set.VoteChannel == 0,
	}}}
	if set.SevenTV {
		p.Seen = []core.Msg{msgPrivacySeen()}
	}
	return p
}
