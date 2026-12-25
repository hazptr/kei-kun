package reports

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the module does with members' data: it shows staff what is reported and stores
// nothing.
func Privacy() core.Privacy {
	return core.Privacy{Seen: []core.Msg{msgPrivacySeen()}}
}
