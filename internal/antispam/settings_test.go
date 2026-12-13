package antispam

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
)

func validSettings() Settings {
	return Settings{
		HoneypotAction:     ActionBan,
		HoneypotDeleteSpan: time.Hour,
		Dup:                DupConfig{Channels: 3, Window: 30 * time.Second},
		DupMinTextLen:      10,
		DupTimeout:         time.Hour,
	}
}

// TestSettingsValidate checks each limit on both sides: a broken row gives exactly one
// FieldError, naming the key of the setting to change.
func TestSettingsValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		modify func(s *Settings)
		key    string // "" means valid
	}{
		{"defaults", func(*Settings) {}, ""},
		{"ban without history", func(s *Settings) { s.HoneypotDeleteSpan = 0 }, ""},
		{"softban with history", func(s *Settings) { s.HoneypotAction = ActionSoftban }, ""},
		{"softban without history", func(s *Settings) {
			s.HoneypotAction, s.HoneypotDeleteSpan = ActionSoftban, 0
		}, "honeypot_delete_messages"},
		{"history over 7 days", func(s *Settings) { s.HoneypotDeleteSpan = duration.Week + time.Second }, "honeypot_delete_messages"},
		{"history negative", func(s *Settings) { s.HoneypotDeleteSpan = -time.Second }, "honeypot_delete_messages"},
		{"one channel", func(s *Settings) { s.Dup.Channels = 1 }, "duplicate_channels"},
		{"zero window", func(s *Settings) { s.Dup.Window = 0 }, "duplicate_window"},
		{"negative window", func(s *Settings) { s.Dup.Window = -time.Second }, "duplicate_window"},
		{"shortest window", func(s *Settings) { s.Dup.Window = time.Nanosecond }, ""},
		{"zero text length", func(s *Settings) { s.DupMinTextLen = 0 }, "duplicate_min_text_length"},
		{"negative text length", func(s *Settings) { s.DupMinTextLen = -1 }, "duplicate_min_text_length"},
		{"text length 1", func(s *Settings) { s.DupMinTextLen = 1 }, ""},
		{"timeout under 1s", func(s *Settings) { s.DupTimeout = 999 * time.Millisecond }, "duplicate_timeout"},
		{"shortest timeout", func(s *Settings) { s.DupTimeout = time.Second }, ""},
		{"longest timeout", func(s *Settings) { s.DupTimeout = 28*24*time.Hour - time.Minute }, ""},
		{"timeout of 28 days", func(s *Settings) { s.DupTimeout = 28 * 24 * time.Hour }, "duplicate_timeout"},
		{"exempt roles", func(s *Settings) { s.ExemptRoles = []snowflake.ID{1, 2} }, ""},
		{"zero exempt role", func(s *Settings) { s.ExemptRoles = []snowflake.ID{0} }, "exempt_roles"},
		{"repeated exempt role", func(s *Settings) { s.ExemptRoles = []snowflake.ID{1, 1} }, "exempt_roles"},
	}
	keys := specKeys()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := validSettings()
			tt.modify(&s)
			err := s.Validate()
			if tt.key == "" {
				if err != nil {
					t.Errorf("Validate = %v, want nil", err)
				}
				return
			}
			var joined interface{ Unwrap() []error }
			var fe core.FieldError
			if err == nil || !errors.As(err, &joined) || len(joined.Unwrap()) != 1 || !errors.As(err, &fe) || fe.Field() != tt.key {
				t.Errorf("Validate = %v, want one FieldError for %s", err, tt.key)
			}
			if !slices.Contains(keys, tt.key) {
				t.Errorf("%s is not a key of the spec", tt.key)
			}
		})
	}
}

// TestSettingsMessages renders Validate's messages as each editor shows them: keys and values
// in the CLI, labels and choice labels on the dashboard.
func TestSettingsMessages(t *testing.T) {
	t.Parallel()
	fields := specFields(t)
	tests := []struct {
		modify         func(s *Settings)
		cli, dashboard string
	}{
		{
			func(s *Settings) { s.HoneypotAction, s.HoneypotDeleteSpan = ActionSoftban, 0 },
			"honeypot_delete_messages: must be above 0 when honeypot_action is softban",
			"Delete history must be above 0 when Action is Softban.",
		},
		{
			func(s *Settings) { s.HoneypotDeleteSpan = 8 * duration.Day },
			"honeypot_delete_messages: must be between 0 and 1w", "Delete history must be between 0 and 1w.",
		},
		{
			func(s *Settings) { s.DupTimeout = 28 * duration.Day },
			"duplicate_timeout: must be between 1s and 27d23h59m", "Timeout must be between 1s and 27d23h59m.",
		},
		{
			func(s *Settings) { s.Dup.Channels = 1 },
			"duplicate_channels: must be at least 2", "Channels must be at least 2.",
		},
		{
			func(s *Settings) { s.Dup.Window = 0 },
			"duplicate_window: must be above 0", "Window must be above 0.",
		},
		{
			func(s *Settings) { s.DupMinTextLen = 0 },
			"duplicate_min_text_length: must be at least 1", "Minimum text length must be at least 1.",
		},
		{
			func(s *Settings) { s.ExemptRoles = []snowflake.ID{5, 5} },
			"exempt_roles: lists 5 twice", "Exempt roles lists 5 twice.",
		},
	}
	for _, tt := range tests {
		s := validSettings()
		tt.modify(&s)
		var fe core.FieldError
		if !errors.As(s.Validate(), &fe) {
			t.Fatalf("Validate = %v, want a FieldError", s.Validate())
		}
		if got := fe.Error(); got != tt.cli {
			t.Errorf("Error() = %q, want %q", got, tt.cli)
		}
		if got := settings.FormMessage(i18ntest.Catalog(t).Printer(), fields, fe, nil); got != tt.dashboard {
			t.Errorf("FormMessage = %q, want %q", got, tt.dashboard)
		}
	}
}

func specKeys() []string {
	keys := make([]string, 0, len(SettingsSpec().Fields))
	for _, f := range SettingsSpec().Fields {
		keys = append(keys, f.Info().Key)
	}
	return keys
}

// TestSettingsSpec checks the spec (every field listed once, the default validates and
// round-trips, shadow on) and pins the stored keys and kinds: changing one needs a migration.
func TestSettingsSpec(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Fatal(err)
	}
	type field struct {
		key      string
		kind     settings.Kind
		optional bool
		section  string   // in English
		choices  []string // value=label, the label in English
	}
	want := []field{
		{"shadow", settings.KindBool, false, "Mode", nil},
		{"honeypot_channel", settings.KindChannel, true, "Honeypot", nil},
		{"honeypot_action", settings.KindEnum, false, "Honeypot", []string{"ban=Ban", "softban=Softban"}},
		{"honeypot_delete_messages", settings.KindDuration, false, "Honeypot", nil},
		{"duplicate_channels", settings.KindInt, false, "Duplicate messages", nil},
		{"duplicate_window", settings.KindDuration, false, "Duplicate messages", nil},
		{"duplicate_min_text_length", settings.KindInt, false, "Duplicate messages", nil},
		{"duplicate_timeout", settings.KindDuration, false, "Duplicate messages", nil},
		{"alert_role", settings.KindRole, true, "Alerts", nil},
		{"exempt_roles", settings.KindRoles, true, "Exemptions", nil},
	}
	fields := specFields(t)
	if len(fields) != len(want) {
		t.Fatalf("%d fields, want %d", len(fields), len(want))
	}
	for i, f := range fields {
		var choices []string
		for _, c := range f.Choices {
			choices = append(choices, c.Value+"="+c.Label.English())
		}
		got := field{f.Key, f.Kind, f.Optional, f.Section.English(), choices}
		if w := want[i]; !reflect.DeepEqual(got, w) || f.Shadow != (w.key == "shadow") {
			t.Errorf("field %d = %+v, want %+v", i, got, w)
		}
	}
	if s := SettingsSpec(); s.Name != "antispam" || s.Module != "antispam" {
		t.Errorf("group %q of module %q", s.Name, s.Module)
	}
}

// specFields are SettingsSpec's fields with their text from the shipped English.
func specFields(t *testing.T) []settings.FieldInfo {
	t.Helper()
	fields, err := settings.Fields(SettingsSpec(), i18ntest.English(t))
	if err != nil {
		t.Fatal(err)
	}
	return fields
}
