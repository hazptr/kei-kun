package welcome

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the module does with members' data: it stores nothing.
func Privacy() core.Privacy { return core.Privacy{Reads: []core.Msg{msgPrivacyReads()}} }
