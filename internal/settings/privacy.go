package settings

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the settings keep about who changes them: every change, never deleted.
func Privacy() core.Privacy {
	return core.Privacy{Keeps: []core.Kept{{
		Tables: []string{"guild_settings", "guild_settings_audit"}, What: msgPrivacySettingsWhat(), Why: msgPrivacySettingsWhy(), Staff: true,
	}}}
}
