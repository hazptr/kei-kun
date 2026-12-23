package settingsapi_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
)

// moduleAs is a group reporting module as its module.
type moduleAs struct {
	*fakeGroup
	module string
}

func (g moduleAs) Module() string { return g.module }

// onlyOn is a running bot with names On and every other feature module Off.
func onlyOn(names ...string) func(string) core.Mode {
	return func(name string) core.Mode {
		if slices.Contains(names, name) {
			return core.ModeOn
		}
		return core.ModeOff
	}
}

// TestModeRestart: a group's restart flag is set when a restart would change a mode concerning
// it (ADR 0020 §5): for the modules group, any feature module stored in a mode other than the one
// it runs in; for a module's own group, that module's. A module the running bot doesn't name
// (no Running func, or "") never sets it.
func TestModeRestart(t *testing.T) {
	t.Parallel()
	_, admin := viewers()
	admin.Caps = append(admin.Caps, settingsapi.CapGroup(settings.ModulesGroup), settingsapi.CapGroup("antispam"), settingsapi.CapGroup("tags"))
	for _, tt := range []struct {
		name     string
		stored   string // the modules group's antispam value
		running  func(string) core.Mode
		modules  bool // the modules group's flag
		antispam bool // antispam's group's
	}{
		{"same", `"on"`, onlyOn("antispam", "tags"), false, false},
		{"changed", `"shadow"`, onlyOn("antispam", "tags"), true, true},
		{"not stored (off)", "", onlyOn("antispam", "tags"), true, true},
		{"another module changed", `"on"`, onlyOn("antispam"), true, false},
		{"no running bot", `"shadow"`, nil, false, false},
		{"not running here", `"shadow"`, func(string) core.Mode { return "" }, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mods := &fakeGroup{Group: describe(t, settings.ModulesSpec([]settings.Feature{
				{Name: "mod"},
				{Name: "modlog"},
				{Name: "antispam", Shadow: true},
				{Name: "tags"},
				{Name: "autoresp"},
				{Name: "sticky"},
				{Name: "extannounce"},
				{Name: "extlookup"},
				{Name: "github"},
				{Name: "levels"},
				{Name: "emoji"},
			}))}
			mods.snap = settings.Doc{Exists: true, Version: 1, Values: raw("tags", `"on"`)}
			if tt.stored != "" {
				mods.snap.Values["antispam"] = []byte(tt.stored)
			}
			antispam := moduleAs{fakeGroup: sampleGroup(t), module: "antispam"}
			a, err := settingsapi.New(settingsapi.Deps{
				Groups: []settingsapi.Editor{mods, antispam}, Cache: testCache(t), GuildID: guild,
				Locales: i18ntest.Fixed{Printer: english(t)}, Scopes: scopeNames{}, Revisions: &revisions{}, People: named{}, Running: tt.running,
				Description: noDescription,
			})
			if err != nil {
				t.Fatal(err)
			}
			rec, _ := call(t, a, admin, http.MethodGet, settingsapi.PathGroups, "", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			want := map[string]bool{settings.ModulesGroup: tt.modules, "sample": tt.antispam}
			for _, g := range decode[settingsapi.Index](t, rec).Groups {
				if g.Restart != want[g.Name] {
					t.Errorf("%s restart %v, want %v", g.Name, g.Restart, want[g.Name])
				}
			}
		})
	}
}
