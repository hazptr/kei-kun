package autoresp

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what auto responses do with members' data: a rule names who made it. Rules are edited
// and deleted on the dashboard while the module is Off too.
func Privacy() core.Privacy {
	return core.Privacy{
		Reads: []core.Msg{msgPrivacyReads()},
		Keeps: []core.Kept{{
			Tables: []string{"autoresponses"}, What: msgPrivacyRulesWhat(), Why: msgPrivacyRulesWhy(),
			Until: msgPrivacyRulesUntil(), Staff: true,
		}},
	}
}
