package github

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the github module does with members' data under set, filing apart (package
// filing's). The jobs that delete it run only with a token.
func Privacy(set Settings, token bool) core.Privacy {
	out := core.Privacy{Keeps: []core.Kept{
		{
			Tables: []string{"github_asks", "github_mentions"}, What: msgPrivacyAskedWhat(), Why: msgPrivacyAskedWhy(),
			Until: msgPrivacyAskedUntil(fixKeep), ByFeature: true, Idle: !token || set.Fixed == FixedOff,
		},
		{
			Tables: []string{"github_hint_dismissals"}, What: msgPrivacyDismissedWhat(), Why: msgPrivacyDismissedWhy(),
			Until: msgPrivacyDismissedUntil(hintTTL), ByFeature: true, Idle: !token || set.Hints == HintsOff,
		},
		{
			Tables: []string{"github_items"}, What: msgPrivacyIssuesWhat(), Why: msgPrivacyIssuesWhy(),
			Until: msgPrivacyIssuesUntil(), ByFeature: true, Idle: !token || len(set.Repositories) == 0,
			Public: true,
		},
	}}
	if !token {
		for i := range out.Keeps {
			out.Keeps[i].Until = core.Msg{}
		}
	}
	if set.References || token && set.Fixed != FixedOff {
		out.Reads = append(out.Reads, msgPrivacyReadsLinks())
	}
	if token && set.Hints != HintsOff {
		out.Reads = append(out.Reads, msgPrivacyReadsHints())
	}
	return out
}
