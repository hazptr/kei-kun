package imagetext

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the image reader does with members' data: the program behind its Unix socket reads
// the text, which is handed on in memory.
func Privacy() core.Privacy { return core.Privacy{Reads: []core.Msg{msgPrivacyReads()}} }
