package tags

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
)

func TestSettingsSpec(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Fatal(err)
	}
	if d := DefaultSettings(); !d.Shadow || d.Prefix != "!" || d.Cooldown != 5*time.Second || d.ManagerRoles != nil {
		t.Errorf("defaults = %+v", d)
	}
	if err := DefaultSettings().Validate(); err != nil {
		t.Errorf("defaults invalid: %v", err)
	}
}

// TestSettingsValidate: each broken row gives exactly one FieldError, naming the setting.
func TestSettingsValidate(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		modify func(s *Settings)
		key    string // "" means valid
	}{
		{"defaults", func(*Settings) {}, ""},
		{"prefix off", func(s *Settings) { s.Prefix = "" }, ""},
		{"prefix of five", func(s *Settings) { s.Prefix = "kei.!" }, ""},
		{"prefix with a space", func(s *Settings) { s.Prefix = "k !" }, keyPrefix},
		{"prefix with a newline", func(s *Settings) { s.Prefix = "!\n" }, keyPrefix},
		{"no cooldown", func(s *Settings) { s.Cooldown = 0 }, ""},
		{"cooldown of 10m", func(s *Settings) { s.Cooldown = maxCooldown }, ""},
		{"cooldown over 10m", func(s *Settings) { s.Cooldown = maxCooldown + time.Second }, keyCooldown},
		{"negative cooldown", func(s *Settings) { s.Cooldown = -time.Second }, keyCooldown},
		{"manager role", func(s *Settings) { s.ManagerRoles = []snowflake.ID{mgrRole} }, ""},
		{"manager role twice", func(s *Settings) { s.ManagerRoles = []snowflake.ID{mgrRole, mgrRole} }, keyManagerRoles},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := DefaultSettings()
			tt.modify(&s)
			errs := unwrap(s.Validate())
			keys := make([]string, 0, len(errs))
			for _, e := range errs {
				fe, ok := errors.AsType[core.FieldError](e)
				if !ok {
					t.Fatalf("%v is not a FieldError", e)
				}
				keys = append(keys, fe.Field())
			}
			want := []string{tt.key}
			if tt.key == "" {
				want = []string{}
			}
			if !slices.Equal(keys, want) {
				t.Errorf("fields = %v, want %v", keys, want)
			}
		})
	}
}

func unwrap(err error) []error {
	if err == nil {
		return nil
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

// TestPermissions pins what the module declares: the invite and the permission check read it.
func TestPermissions(t *testing.T) {
	t.Parallel()
	want := discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionSendMessagesInThreads |
		discord.PermissionReadMessageHistory
	if Permissions != want || (&Module{}).Permissions() != want {
		t.Errorf("Permissions = %v, want %v", Permissions, want)
	}
}
