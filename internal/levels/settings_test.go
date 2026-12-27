package levels

import (
	"errors"
	"fmt"
	"reflect"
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
	if err := DefaultSettings().Validate(); err != nil {
		t.Errorf("defaults: %v", err)
	}
	// levels.no_xp closes the exemptions section (ADR 0018 §13).
	if got := SettingsSpec().Scopes; !reflect.DeepEqual(got, []settings.ScopeRef{{Scope: ScopeNoXP, Section: "exemptions"}}) {
		t.Errorf("scopes = %+v", got)
	}
	if d := DefaultSettings(); d.RewardRoles || d.Cooldown != time.Minute || d.XPMin != 15 || d.XPMax != 25 ||
		d.RewardMode != RewardStack || d.Announce != AnnounceOff || d.AnnounceLevels != AnnounceAll || d.AnnounceChannel != 0 {
		t.Errorf("defaults = %+v, want 60s, 15–25, no reward roles, stacking, no announcements, every level", d)
	}
}

func ids(n int) []snowflake.ID {
	out := make([]snowflake.ID, n)
	for i := range out {
		out[i] = snowflake.ID(i + 1)
	}
	return out
}

func TestValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		edit func(s *Settings)
		want []string // the keys named, in order
	}{
		{name: "defaults", edit: func(*Settings) {}},
		{name: "bounds", edit: func(s *Settings) { s.Cooldown, s.XPMin, s.XPMax = 10*time.Second, 1, 1000 }},
		{name: "longest cooldown", edit: func(s *Settings) { s.Cooldown = time.Hour }},
		{name: "equal awards", edit: func(s *Settings) { s.XPMin, s.XPMax = 20, 20 }},
		{name: "cooldown short", edit: func(s *Settings) { s.Cooldown = 9 * time.Second }, want: []string{keyCooldown}},
		{name: "cooldown long", edit: func(s *Settings) { s.Cooldown = time.Hour + time.Second }, want: []string{keyCooldown}},
		{name: "xp_min 0", edit: func(s *Settings) { s.XPMin = 0 }, want: []string{keyXPMin}},
		{name: "xp_max over", edit: func(s *Settings) { s.XPMax = 1001 }, want: []string{keyXPMax}},
		{name: "max below min", edit: func(s *Settings) { s.XPMin, s.XPMax = 30, 20 }, want: []string{keyXPMax}},
		{name: "channel zero", edit: func(s *Settings) { s.ExemptChannels = []snowflake.ID{0} }, want: []string{keyExemptChannels}},
		{name: "channel twice", edit: func(s *Settings) { s.ExemptChannels = []snowflake.ID{5, 5} }, want: []string{keyExemptChannels}},
		{name: "channels many", edit: func(s *Settings) { s.ExemptChannels = ids(26) }, want: []string{keyExemptChannels}},
		{name: "announce here", edit: func(s *Settings) { s.Announce = AnnounceHere }},
		{name: "announce channel", edit: func(s *Settings) { s.Announce, s.AnnounceChannel = AnnounceChannel, 5 }},
		{name: "announce channel unset", edit: func(s *Settings) { s.Announce = AnnounceChannel }, want: []string{keyAnnounceChan}},
		{name: "announce channel kept while off", edit: func(s *Settings) { s.AnnounceChannel = 5 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := DefaultSettings()
			tt.edit(&s)
			errs := unjoin(s.Validate())
			got := make([]string, 0, len(errs))
			for _, err := range errs {
				var fe core.FieldError
				if !errors.As(err, &fe) {
					t.Fatalf("%v is no FieldError", err)
				}
				got = append(got, fe.Field())
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("keys = %v, want %v", got, tt.want)
			}
		})
	}
}

func unjoin(err error) []error {
	if err == nil {
		return nil
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

// TestDeclarations pins the module's capabilities: grants are stored by ID.
func TestDeclarations(t *testing.T) {
	t.Parallel()
	caps := Capabilities()
	got := make([]string, 0, len(caps))
	for _, c := range caps {
		got = append(got, fmt.Sprintf("%s %v perm=%d req=%t", c.ID, c.Default, c.Permission, c.Required))
	}
	want := []string{
		"levels.xp {[staff] [] false} perm=0 req=false",
		fmt.Sprintf("levels.rewards {[staff] [] false} perm=%d req=true", discord.PermissionManageRoles),
		"levels.cards {[staff] [] false} perm=0 req=false",
		"levels.import {[] [] false} perm=0 req=false",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("capabilities %v, want %v", got, want)
	}
	if got := fmt.Sprint(newHarness(t, enabled(), newClock().Now, maxHeld).m.ComponentCaps()); got != "map[/all-time/{invoker}:public /lb-member:public "+
		"/lb/{dir}/{invoker}/{xp}/{user}/{rank}/{ord}:public /post/{caller}/{embeds}:public /style:public /style/background:public /style/color:public /this-week/{invoker}:public "+
		"/week/{week}/{dir}/{invoker}/{xp}/{user}/{rank}/{ord}:public]" {
		t.Errorf("ComponentCaps %s", got)
	}
	// levels.no_xp: no group by default (staff earn), its editor the module's settings
	// capability (ADR 0018 §11, §13).
	if got := Scopes(); len(got) != 1 || got[0].ID != "levels.no_xp" || len(got[0].Default) != 0 || got[0].Editor != "" {
		t.Errorf("scopes %+v, want levels.no_xp, no default groups, the default editor", got)
	}
}

// TestRewardModeAlwaysShown: Shadow logs roles by reward_mode with reward_roles off too, so the form
// never hides it.
func TestRewardModeAlwaysShown(t *testing.T) {
	t.Parallel()
	for _, f := range SettingsSpec().Fields {
		if i := f.Info(); i.Key == keyRewardMode && i.When.Key != "" {
			t.Errorf("%s shows only with %s", i.Key, i.When.Key)
		}
	}
}
