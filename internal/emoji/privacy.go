package emoji

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the emoji commands do with members' data under set.
func Privacy(set Settings) core.Privacy {
	if !set.SevenTV {
		return core.Privacy{}
	}
	return core.Privacy{Seen: []core.Msg{msgPrivacySeen()}}
}
