package mod

import "github.com/hazptr/kei-kun/internal/settings"

// keyNativeCases is the setting Settings.NativeCases.
const keyNativeCases = "native_cases"

// Settings are the mod group.
type Settings struct {
	// NativeCases opens a case for each ban, unban, kick and timeout done outside the bot (native.go).
	NativeCases bool
}

// DefaultSettings are the defaults: native cases on.
func DefaultSettings() Settings { return Settings{NativeCases: true} }

// Validate implements core.Settings: every value works.
func (Settings) Validate() error { return nil }

// SettingsSpec describes the mod group.
func SettingsSpec() settings.Spec[Settings] {
	return settings.Spec[Settings]{
		Name:    "mod",
		Module:  "mod",
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Bool(keyNativeCases, func(s *Settings) *bool { return &s.NativeCases }, settings.Opts{Section: "cases"}),
		},
	}
}
