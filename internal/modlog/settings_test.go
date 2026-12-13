package modlog

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
)

func TestSettingsMessage(t *testing.T) {
	t.Parallel()
	var fe core.FieldError
	if !errors.As(Settings{}.Validate(), &fe) {
		t.Fatal("Validate: want a FieldError")
	}
	fields := make([]settings.FieldInfo, 0, len(SettingsSpec().Fields))
	for _, f := range SettingsSpec().Fields {
		fields = append(fields, f.Info())
	}
	if got, want := fe.Error(), "message_cache_ttl: must be above 0"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if got, want := settings.FormMessage(fields, fe, nil), "Message cache must be above 0."; got != want {
		t.Errorf("FormMessage = %q, want %q", got, want)
	}
}

func TestSettingsValidate(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	tests := []struct {
		name   string
		modify func(s *Settings)
		want   string // the field in error; "" valid
	}{
		{"defaults", func(*Settings) {}, ""},
		{"cache TTL tiny", func(s *Settings) { s.CacheTTL = time.Nanosecond }, ""},
		{"cache TTL zero", func(s *Settings) { s.CacheTTL = 0 }, "message_cache_ttl"},
		{"cache TTL negative", func(s *Settings) { s.CacheTTL = -time.Hour }, "message_cache_ttl"},
		{"log TTL a day", func(s *Settings) { s.LogTTL = day }, ""},
		{"log TTL 90 days", func(s *Settings) { s.LogTTL = 90 * day }, ""},
		{"log TTL under a day", func(s *Settings) { s.LogTTL = day - time.Second }, "message_log_ttl"},
		{"log TTL over 90 days", func(s *Settings) { s.LogTTL = 90*day + time.Second }, "message_log_ttl"},
		{"log TTL unset", func(s *Settings) { s.LogTTL = 0 }, "message_log_ttl"},
		{"member history 30 days", func(s *Settings) { s.MemberEventsTTL = 30 * day }, ""},
		{"member history 10 years", func(s *Settings) { s.MemberEventsTTL = 3650 * day }, ""},
		{"member history under 30 days", func(s *Settings) { s.MemberEventsTTL = 30*day - time.Second }, "member_events_ttl"},
		{"member history over 10 years", func(s *Settings) { s.MemberEventsTTL = 3650*day + time.Second }, "member_events_ttl"},
		{"member history unset", func(s *Settings) { s.MemberEventsTTL = 0 }, "member_events_ttl"},
		{"copies off", func(s *Settings) { s.AttachmentCopies = false }, ""},
		{"max size 1 MB", func(s *Settings) { s.AttachmentMaxSize = 1 }, ""},
		{"max size 25 MB", func(s *Settings) { s.AttachmentMaxSize = 25 }, ""},
		{"max size 0", func(s *Settings) { s.AttachmentMaxSize = 0 }, "attachment_max_size"},
		{"max size 26 MB", func(s *Settings) { s.AttachmentMaxSize = 26 }, "attachment_max_size"},
		{"budget 1 GB", func(s *Settings) { s.AttachmentBudget = 1 }, ""},
		{"budget 500 GB", func(s *Settings) { s.AttachmentBudget = 500 }, ""},
		{"budget 0", func(s *Settings) { s.AttachmentBudget = 0 }, "attachment_budget"},
		{"budget 501 GB", func(s *Settings) { s.AttachmentBudget = 501 }, "attachment_budget"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := DefaultSettings()
			tt.modify(&s)
			err := s.Validate()
			var fe core.FieldError
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("Validate = %v, want valid", err)
			case tt.want != "" && (!errors.As(err, &fe) || fe.Field() != tt.want):
				t.Errorf("Validate = %v, want a FieldError for %s", err, tt.want)
			}
		})
	}
}

func TestSettingsLogTTLMessage(t *testing.T) {
	t.Parallel()
	s := DefaultSettings()
	s.LogTTL = 0
	var fe core.FieldError
	if !errors.As(s.Validate(), &fe) {
		t.Fatal("Validate: want a FieldError")
	}
	fields := make([]settings.FieldInfo, 0, len(SettingsSpec().Fields))
	for _, f := range SettingsSpec().Fields {
		fields = append(fields, f.Info())
	}
	if got := settings.FormMessage(fields, fe, nil); !strings.HasPrefix(got, "Message log must be") {
		t.Errorf("FormMessage = %q, want it to name the Message log and its bounds", got)
	}
}

// TestSettingsSpec checks the spec and pins the stored keys and kinds: changing one needs a
// migration.
func TestSettingsSpec(t *testing.T) {
	t.Parallel()
	s := SettingsSpec()
	if err := settings.CheckSpec(s); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(s.Fields))
	for _, f := range s.Fields {
		i := f.Info()
		got = append(got, i.Key+" "+string(i.Kind)+" "+i.Section)
		// Staff can't turn logging off, shorten how long deleted content or member history is kept, or
		// change what attachment copies keep.
		if want := i.Key != "message_cache_ttl"; i.AdminOnly != want {
			t.Errorf("%s: adminOnly %v, want %v", i.Key, i.AdminOnly, want)
		}
		if i.Shadow {
			t.Errorf("%s: modlog only observes, it has no shadow mode", i.Key)
		}
	}
	want := []string{
		"ignored_channels channels Message logging", "message_cache_ttl duration Message logging",
		"message_log_ttl duration Message logging", "member_events_ttl duration Member history",
		"attachment_copies bool Attachment copies", "attachment_max_size int Attachment copies",
		"attachment_budget int Attachment copies",
	}
	if !slices.Equal(got, want) {
		t.Errorf("fields = %v, want %v", got, want)
	}
	if s.Name != "modlog" || s.Module != "modlog" {
		t.Errorf("group %q of module %q", s.Name, s.Module)
	}
}

func TestSettingsMemberEventsTTL(t *testing.T) {
	t.Parallel()
	if d := DefaultSettings(); d.MemberEventsTTL != 3*365*24*time.Hour {
		t.Errorf("default member events TTL %v, want three years", d.MemberEventsTTL)
	}
	s := DefaultSettings()
	s.MemberEventsTTL = 0
	var fe core.FieldError
	if !errors.As(s.Validate(), &fe) {
		t.Fatal("Validate: want a FieldError")
	}
	fields := make([]settings.FieldInfo, 0, len(SettingsSpec().Fields))
	for _, f := range SettingsSpec().Fields {
		fields = append(fields, f.Info())
	}
	if got, want := settings.FormMessage(fields, fe, nil), "Member history must be between 30d and 3650d."; got != want {
		t.Errorf("FormMessage = %q, want %q", got, want)
	}
}

func TestSettingsAttachments(t *testing.T) {
	t.Parallel()
	d := DefaultSettings()
	if !d.AttachmentCopies || d.AttachmentMaxBytes() != 8<<20 || d.AttachmentBudgetBytes() != 20<<30 {
		t.Errorf("defaults: copies %v, max %d B, budget %d B", d.AttachmentCopies, d.AttachmentMaxBytes(), d.AttachmentBudgetBytes())
	}
	s := DefaultSettings()
	s.AttachmentMaxSize = 30
	var fe core.FieldError
	if !errors.As(s.Validate(), &fe) {
		t.Fatal("Validate: want a FieldError")
	}
	fields := make([]settings.FieldInfo, 0, len(SettingsSpec().Fields))
	for _, f := range SettingsSpec().Fields {
		fields = append(fields, f.Info())
	}
	if got, want := settings.FormMessage(fields, fe, nil), "Largest file must be between 1 and 25."; got != want {
		t.Errorf("FormMessage = %q, want %q", got, want)
	}
}
