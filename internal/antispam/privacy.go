package antispam

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what anti-spam does with members' data under set. The copies it compares
// and the list of what a ban may have left up are in memory only; a hit's row is never deleted. Cases are package cases'.
func Privacy(set Settings) core.Privacy {
	return core.Privacy{
		Reads: []core.Msg{msgPrivacyReads()},
		Keeps: []core.Kept{{
			Tables: []string{"honeypot_hits"}, What: msgPrivacyHitsWhat(), Why: msgPrivacyHitsWhy(),
			Until: msgPrivacyHitsUntil(), Idle: set.HoneypotChannel == 0,
		}},
	}
}
