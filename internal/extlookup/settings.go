package extlookup

import (
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/settings"
)

// Settings are the module's settings.
type Settings struct {
	// Answers is where /ext answers.
	Answers posthere.Answers
}

// DefaultSettings are the defaults: private answers.
func DefaultSettings() Settings { return Settings{Answers: posthere.Private} }

// SettingsSpec describes the module's settings group.
func SettingsSpec() settings.Spec[Settings] {
	return settings.Spec[Settings]{
		Name:    Name,
		Module:  Name,
		Default: DefaultSettings,
		Fields: []settings.Field[Settings]{
			settings.Enum("answers", func(s *Settings) *posthere.Answers { return &s.Answers }, posthere.Choices(), settings.Opts{Section: "commands", Search: true}),
		},
	}
}

// Validate implements core.Settings: decoding checks the one choice.
func (Settings) Validate() error { return nil }
