package antispam

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
)

func validSettings() Settings {
	return Settings{
		HoneypotAction:     ActionBan,
		HoneypotDeleteSpan: time.Hour,
		Dup:                DupConfig{Channels: 3, Copies: 5, Window: 30 * time.Second},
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
		{"two copies", func(s *Settings) { s.Dup.Copies = 2 }, "duplicate_copies"},
		{"three copies", func(s *Settings) { s.Dup.Copies = 3 }, ""},
		{"zero window", func(s *Settings) { s.Dup.Window = 0 }, "duplicate_window"},
		{"negative window", func(s *Settings) { s.Dup.Window = -time.Second }, "duplicate_window"},
		{"shortest window", func(s *Settings) { s.Dup.Window = time.Nanosecond }, ""},
		{"zero text length", func(s *Settings) { s.DupMinTextLen = 0 }, "duplicate_min_text_length"},
		{"negative text length", func(s *Settings) { s.DupMinTextLen = -1 }, "duplicate_min_text_length"},
		{"text length 1", func(s *Settings) { s.DupMinTextLen = 1 }, ""},
		{"timeout under 1s", func(s *Settings) { s.DupTimeout = 999 * time.Millisecond }, "duplicate_timeout"},
		{"shortest timeout", func(s *Settings) { s.DupTimeout = time.Second }, ""},
		{"longest timeout", func(s *Settings) { s.DupTimeout = 28*24*time.Hour - time.Minute }, ""},
		{"picture link", func(s *Settings) { s.HoneypotNoticeImage = "https://example.com/a.png?x=1" }, ""},
		{"picture over http", func(s *Settings) { s.HoneypotNoticeImage = "http://example.com/a.png" }, "honeypot_notice_image"},
		{"picture attachment", func(s *Settings) { s.HoneypotNoticeImage = "attachment://a.png" }, "honeypot_notice_image"},
		{"picture on a host without a dot", func(s *Settings) { s.HoneypotNoticeImage = "https://nohost/a.png" }, "honeypot_notice_image"},
		{"picture on a host ending in a dot", func(s *Settings) { s.HoneypotNoticeImage = "https://nohost./a.png" }, "honeypot_notice_image"},
		{"picture without a host", func(s *Settings) { s.HoneypotNoticeImage = "https:///a.png" }, "honeypot_notice_image"},
		{"color", func(s *Settings) { s.HoneypotNoticeColor = "#FFaa00" }, ""},
		{"color name", func(s *Settings) { s.HoneypotNoticeColor = "orange" }, "honeypot_notice_color"},
		{"short color", func(s *Settings) { s.HoneypotNoticeColor = "#fa0" }, "honeypot_notice_color"},
		{"starting count", func(s *Settings) { s.HoneypotNoticeStart = maxCountStart }, ""},
		{"negative starting count", func(s *Settings) { s.HoneypotNoticeStart = -1 }, "honeypot_notice_count_start"},
		{"starting count too high", func(s *Settings) { s.HoneypotNoticeStart = maxCountStart + 1 }, "honeypot_notice_count_start"},
		{"timeout of 28 days", func(s *Settings) { s.DupTimeout = 28 * 24 * time.Hour }, "duplicate_timeout"},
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
			"Delete messages: must be above 0 when Honeypot action is Softban.",
		},
		{
			func(s *Settings) { s.HoneypotDeleteSpan = 8 * duration.Day },
			"honeypot_delete_messages: must be between 0 and 1w", "Delete messages: must be between 0 and 1w.",
		},
		{
			func(s *Settings) { s.DupTimeout = 28 * duration.Day },
			"duplicate_timeout: must be between 1s and 27d23h59m", "Timeout: must be between 1s and 27d23h59m.",
		},
		{
			func(s *Settings) { s.Dup.Channels = 1 },
			"duplicate_channels: must be at least 2", "Channel count: must be at least 2.",
		},
		{
			func(s *Settings) { s.Dup.Copies = 2 },
			"duplicate_copies: must be at least 3", "Copies: must be at least 3.",
		},
		{
			func(s *Settings) { s.Dup.Window = 0 },
			"duplicate_window: must be above 0", "Time window: must be above 0.",
		},
		{
			func(s *Settings) { s.DupMinTextLen = 0 },
			"duplicate_min_text_length: must be at least 1", "Minimum text length: must be at least 1.",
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
		{"honeypot_channel", settings.KindChannel, true, "Honeypot", nil},
		{"honeypot_action", settings.KindEnum, false, "Honeypot", []string{"ban=Ban", "softban=Softban"}},
		{"honeypot_delete_messages", settings.KindDuration, false, "Honeypot", nil},
		{"honeypot_dm", settings.KindBool, false, "Honeypot", nil},
		{"honeypot_notice", settings.KindBool, false, "Honeypot", nil},
		{"honeypot_notice_heading", settings.KindString, true, "Honeypot", nil},
		{"honeypot_notice_text", settings.KindString, true, "Honeypot", nil},
		{"honeypot_notice_image", settings.KindString, true, "Honeypot", nil},
		{"honeypot_notice_color", settings.KindString, true, "Honeypot", nil},
		{"honeypot_notice_counter", settings.KindBool, false, "Honeypot", nil},
		{"honeypot_notice_count_start", settings.KindInt, false, "Honeypot", nil},
		{"duplicate_channels", settings.KindInt, false, "Duplicate messages", nil},
		{"duplicate_copies", settings.KindInt, false, "Duplicate messages", nil},
		{"duplicate_window", settings.KindDuration, false, "Duplicate messages", nil},
		{"duplicate_min_text_length", settings.KindInt, false, "Duplicate messages", nil},
		{"duplicate_timeout", settings.KindDuration, false, "Duplicate messages", nil},
		{"alert_role", settings.KindRole, true, "Alerts", nil},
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
		if w := want[i]; !reflect.DeepEqual(got, w) {
			t.Errorf("field %d = %+v, want %+v", i, got, w)
		}
	}
	// The notice's text: a text area, up to a message's 2000 characters, its placeholder the
	// default texts (TestNoticePlaceholder).
	if f := fields[6]; !f.Multiline || f.MaxLen != 2000 || f.Placeholder.ID != "antispam.settings.honeypot_notice_text.placeholder" {
		t.Errorf("honeypot_notice_text = multiline %v, max %d, placeholder %q", f.Multiline, f.MaxLen, f.Placeholder.ID)
	}
	if s := SettingsSpec(); s.Name != "antispam" || s.Module != "antispam" {
		t.Errorf("group %q of module %q", s.Name, s.Module)
	}
	// Staff hold settings.antispam: of the rest they may change only the DM, the notice and the alert role.
	var open []string
	for _, f := range fields {
		if !f.Protected && !strings.HasPrefix(f.Key, "honeypot_notice") {
			open = append(open, f.Key)
		}
	}
	if !slices.Equal(open, []string{"honeypot_dm", "alert_role"}) {
		t.Errorf("unprotected settings %q", open)
	}
	// antispam.exempt shows where exempt_roles was: last, a section of its own.
	if got, want := SettingsSpec().Scopes, []settings.ScopeRef{{Scope: ScopeExempt, Section: "exemptions"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("scopes = %+v, want %+v", got, want)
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
