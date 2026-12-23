package tags

import (
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
)

func TestSettingsSpec(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Fatal(err)
	}
	if d := DefaultSettings(); !d.Shadow || d.Prefix != "!" || d.Cooldown != 5*time.Second || !d.ReplyPing {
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
		{"several prefixes", func(s *Settings) { s.Prefix = "! ?" }, ""},
		{"five prefixes of five", func(s *Settings) { s.Prefix = "aaaa! bbbb! cccc! dddd! éééé!" }, ""},
		{"six prefixes", func(s *Settings) { s.Prefix = "! ? . , ; :" }, keyPrefix},
		{"prefix of six", func(s *Settings) { s.Prefix = "! kei..!" }, keyPrefix},
		{"no cooldown", func(s *Settings) { s.Cooldown = 0 }, ""},
		{"cooldown of 10m", func(s *Settings) { s.Cooldown = maxCooldown }, ""},
		{"cooldown over 10m", func(s *Settings) { s.Cooldown = maxCooldown + time.Second }, keyCooldown},
		{"negative cooldown", func(s *Settings) { s.Cooldown = -time.Second }, keyCooldown},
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

// TestPrefixSaved: a save cleans the prefixes and stores them as one string; a refused one names the
// setting and the limit, and changes nothing.
func TestPrefixSaved(t *testing.T) {
	t.Parallel()
	r := settings.NewRegistry(testdb.Pool(t), discordtest.GuildID, i18ntest.English(t), slog.New(slog.DiscardHandler))
	live, _, err := settings.Register(t.Context(), r, SettingsSpec(), nil)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := r.Group("tags")
	actor := settings.Actor{UserID: staffID, Via: settings.ViaDashboard}
	for _, tt := range []struct{ name, in, want, msg string }{
		{"one", "?", "?", ""},
		{"several", "! ?", "! ?", ""},
		{"extra spaces", "  !   ?  ", "! ?", ""},
		{"other white space", "!\n?\t.", "! ? .", ""},
		{"duplicates", "? ! ? !", "? !", ""},
		{"duplicates over the limit", "! ? ! ? ! ?", "! ?", ""},
		{"too many", "! ? . , ; :", "! ?", "Prefixes must have at most 5 items."},
		{"too long", "! kei..!", "! ?", "Prefixes contains an entry over 5 characters."},
		{"blank", "   ", "", ""},
		{"empty", "", "", ""},
	} {
		raw, err := json.Marshal(tt.in)
		if err != nil {
			t.Fatal(err)
		}
		_, err = g.Set(t.Context(), actor, settings.Patch{BaseVersion: g.Snapshot().Version, Values: map[string]json.RawMessage{keyPrefix: raw}})
		var refused settings.ValidationError
		switch {
		case tt.msg == "" && err != nil:
			t.Errorf("%s: %v", tt.name, err)
		case tt.msg != "" && (!errors.As(err, &refused) || len(refused.Fields) != 1 || refused.Fields[0].Field() != keyPrefix ||
			settings.FormMessage(i18ntest.Catalog(t).Printer(), g.Fields(), refused.Fields[0], nil) != tt.msg):
			t.Errorf("%s: %v, want %q", tt.name, err, tt.msg)
		}
		var stored string
		if err := json.Unmarshal(g.Snapshot().Values[keyPrefix], &stored); err != nil {
			t.Fatal(err)
		}
		if stored != tt.want || live.Current().Prefix != tt.want {
			t.Errorf("%s: stored %q, live %q; want %q", tt.name, stored, live.Current().Prefix, tt.want)
		}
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
		discord.PermissionReadMessageHistory | discord.PermissionManageMessages |
		discord.PermissionEmbedLinks | discord.PermissionAttachFiles // Post here (ADR 0033)
	if Permissions != want || (&Module{}).Permissions() != want {
		t.Errorf("Permissions = %v, want %v", Permissions, want)
	}
}
