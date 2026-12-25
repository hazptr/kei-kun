package welcome

import (
	"testing"

	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
)

func TestSettingsSpec(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Fatal(err)
	}
	if d := DefaultSettings(); d != (Settings{}) || d.Validate() != nil {
		t.Errorf("defaults = %+v, want no channel and no tag", d)
	}
}
