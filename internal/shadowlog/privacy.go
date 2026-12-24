package shadowlog

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the shadow log keeps about members; shadow is whether a feature runs in Shadow.
// The purge runs in every mode.
func Privacy(shadow bool) core.Privacy {
	return core.Privacy{Keeps: []core.Kept{{
		Tables: []string{"shadow_log"}, What: msgPrivacyWouldWhat(), Why: msgPrivacyWouldWhy(),
		Until: msgPrivacyWouldUntil(Retention), Idle: !shadow,
	}}}
}
