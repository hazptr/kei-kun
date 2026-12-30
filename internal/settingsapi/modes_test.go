package settingsapi_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/people/peopletest"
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

// modulesGroup is the modules group over every feature module, at version 1 with tags On.
func modulesGroup(t *testing.T) *fakeGroup {
	t.Helper()
	g := &fakeGroup{Group: describe(t, settings.ModulesSpec([]settings.Feature{
		{Name: "mod"},
		{Name: "modlog"},
		{Name: "antispam", Shadow: true},
		{Name: "tags"},
		{Name: "autoresp"},
		{Name: "sticky"},
		{Name: "botmsg"},
		{Name: "updates"},
		{Name: "welcome"},
		{Name: "extannounce"},
		{Name: "extlookup"},
		{Name: "github"},
		{Name: "levels"},
		{Name: "emoji"},
		{Name: "reports"},
		{Name: "quotes"},
		{Name: "starboard"},
	}))}
	g.snap = settings.Doc{Exists: true, Version: 1, Values: raw("tags", `"on"`)}
	return g
}

// TestModesCapability: the modules group is changed with dashboard.features alone (ADR 0032 §6);
// neither a stored settings.modules nor settings.protected changes a mode, and the section declares
// no settings.modules.
func TestModesCapability(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		caps []core.CapID
		want int
	}{
		{"dashboard.features", []core.CapID{"dashboard.features", settingsapi.CapView}, http.StatusOK},
		{"the old pair", []core.CapID{"settings.modules", settingsapi.CapProtected, settingsapi.CapView}, http.StatusForbidden},
		{"dashboard.setup", []core.CapID{"dashboard.setup", settingsapi.CapView}, http.StatusForbidden},
	} {
		mods := modulesGroup(t)
		mods.set = func(p settings.Patch) (settings.Doc, error) {
			return settings.Doc{Exists: true, Version: 2, Values: p.Values}, nil
		}
		a := newAPI(t, english(t), mods)
		rec, _ := call(t, a, viewer(504, nil, 0, tt.caps...), http.MethodPatch, settingsapi.PathGroup, settings.ModulesGroup,
			`{"baseVersion":1,"values":{"levels":"on"}}`)
		if rec.Code != tt.want || (len(mods.calls) == 1) != (tt.want == http.StatusOK) {
			t.Errorf("%s: %d %s, %d saves, want %d", tt.name, rec.Code, rec.Body, len(mods.calls), tt.want)
		}
	}
	for _, c := range settingsapi.Capabilities([]settingsapi.Titled{modulesGroup(t), sampleGroup(t)}) {
		if c.ID == "settings.modules" {
			t.Error("settings.modules is still declared")
		}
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
			mods := modulesGroup(t)
			if tt.stored != "" {
				mods.snap.Values["antispam"] = []byte(tt.stored)
			}
			antispam := moduleAs{fakeGroup: sampleGroup(t), module: "antispam"}
			a, err := settingsapi.New(settingsapi.Deps{
				Groups: []settingsapi.Editor{mods, antispam}, Cache: testCache(t), GuildID: guild,
				Locales: i18ntest.Fixed{Printer: english(t)}, Scopes: scopeNames{}, Revisions: &revisions{}, People: &peopletest.Names{}, Running: tt.running,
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
