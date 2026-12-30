package settings

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// allFeatures are the bot's feature modules, antispam the one with a Shadow.
func allFeatures() []Feature {
	return []Feature{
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
	}
}

// TestModulesSpec: the spec over every feature module passes CheckSpec (each Modules field
// reached once, every text in the catalog); one missing a feature reports the field left
// unreached; each field is an enum, Off by default, offering shadow only where the
// feature has one.
func TestModulesSpec(t *testing.T) {
	t.Parallel()
	if err := CheckSpec(ModulesSpec(allFeatures()), i18ntest.English(t)); err != nil {
		t.Fatal(err)
	}
	if err := CheckSpec(ModulesSpec(allFeatures()[1:]), i18ntest.English(t)); err == nil {
		t.Error("spec without mod passes CheckSpec")
	}
	if d := DefaultModules(); d.Antispam != core.ModeOff || d.Mod != core.ModeOff || d.Extlookup != core.ModeOff {
		t.Errorf("defaults %+v, want every module off", d)
	}
	fields, err := Fields(ModulesSpec(allFeatures()), i18ntest.English(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fields {
		want := 2
		if f.Key == "antispam" {
			want = 3
		}
		if f.Kind != KindEnum || f.Protected || len(f.Choices) != want {
			t.Errorf("field %s: kind %s, protected %v, %d choices", f.Key, f.Kind, f.Protected, len(f.Choices))
		}
	}
}

// TestModesOf: each key decodes alone; a missing key is Off, a value that isn't one of the
// field's choices is Off with a problem on its key, and a key no field has is a problem and
// ignored; nothing fails.
func TestModesOf(t *testing.T) {
	t.Parallel()
	fields, err := Fields(ModulesSpec(allFeatures()), i18ntest.English(t))
	if err != nil {
		t.Fatal(err)
	}
	modes, problems := ModesOf(fields, map[string]json.RawMessage{
		"antispam": json.RawMessage(`"shadow"`),
		"modlog":   json.RawMessage(`"on"`),
		"tags":     json.RawMessage(`"shadow"`), // tags offers no shadow
		"levels":   json.RawMessage(`3`),
		"zeta":     json.RawMessage(`"on"`),
		"alpha":    json.RawMessage(`"off"`),
	})
	want := map[string]core.Mode{
		"mod": core.ModeOff, "modlog": core.ModeOn, "antispam": core.ModeShadow, "tags": core.ModeOff,
		"autoresp": core.ModeOff, "sticky": core.ModeOff, "welcome": core.ModeOff, "extannounce": core.ModeOff, "extlookup": core.ModeOff, "github": core.ModeOff, "levels": core.ModeOff,
		"emoji": core.ModeOff, "reports": core.ModeOff, "quotes": core.ModeOff, "botmsg": core.ModeOff, "updates": core.ModeOff, "starboard": core.ModeOff,
	}
	if !maps.Equal(modes, want) {
		t.Errorf("modes = %v, want %v", modes, want)
	}
	got := make([]string, 0, len(problems))
	for _, p := range problems {
		got = append(got, p.Error())
	}
	wantProblems := []string{
		"tags: must be one of off, on",
		"levels: must be a string",
		"alpha: is not a setting",
		"zeta: is not a setting",
	}
	if len(got) != len(wantProblems) {
		t.Fatalf("problems = %q, want %q", got, wantProblems)
	}
	for i := range got {
		if got[i] != wantProblems[i] {
			t.Errorf("problem %d = %q, want %q", i, got[i], wantProblems[i])
		}
	}

	modes, problems = ModesOf(fields, nil)
	if len(problems) != 0 || modes["antispam"] != core.ModeOff || len(modes) != len(allFeatures()) {
		t.Errorf("empty document: %v, %v", modes, problems)
	}
}
