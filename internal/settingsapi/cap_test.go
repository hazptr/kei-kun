package settingsapi_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// acting is sample's group with the count behind settings.protected and the capabilities sample.act and
// sample.warn.
func acting(t *testing.T) *fakeGroup {
	t.Helper()
	spec := sampleSpec()
	i := slices.IndexFunc(spec.Fields, func(f settings.Field[sample]) bool { return f.Info().Key == "count" })
	spec.Fields[i] = settings.Int("count", func(s *sample) *int { return &s.Count }, settings.Opts{
		Section: "limits", Protected: true, Caps: []core.CapID{"sample.act", "sample.warn"},
	})
	g := sampleGroup(t)
	g.Group = describe(t, spec)
	return g
}

// TestCapSetting: a setting with capabilities of its own (settings.Opts.Caps) is changed, reset and
// restored only with all of them, besides the group's and settings.protected; the refusal names the
// first one missing, and the form is read-only without all.
func TestCapSetting(t *testing.T) {
	t.Parallel()
	const act, warn = core.CapID("sample.act"), core.CapID("sample.warn")
	group := settingsapi.CapGroup("sample")
	for _, tt := range []struct {
		name     string
		caps     []core.CapID
		missing  core.CapID // "" for none
		sentence string
	}{
		{"all", []core.CapID{group, settingsapi.CapProtected, act, warn}, "", ""},
		{"without its first", []core.CapID{group, settingsapi.CapProtected, warn}, act, "Act on members"},
		{"without its second", []core.CapID{group, settingsapi.CapProtected, act}, warn, "Warn members"},
		{"without both", []core.CapID{group, settingsapi.CapProtected}, act, "Act on members"},
		{"without settings.protected", []core.CapID{group, act, warn}, settingsapi.CapProtected, "Edit protected settings"},
		{"without the group's", []core.CapID{settingsapi.CapProtected, act, warn}, group, "Sample"},
	} {
		v := viewer(501, nil, 0, append(tt.caps, settingsapi.CapView)...)
		for what, body := range map[string]string{
			"set":     `{"baseVersion":4,"values":{"count":4}}`,
			"reset":   `{"baseVersion":4,"reset":["count"]}`,
			"restore": `{"baseVersion":4,"values":{"shadow":true,"count":7},"reset":["wait","mode"]}`, // a version's values, as the page sends them
		} {
			g := acting(t)
			set := 0
			g.set = func(settings.Patch) (settings.Doc, error) { set++; return g.snap, nil }
			rec, _ := call(t, newAPI(t, english(t), g), v, http.MethodPatch, settingsapi.PathGroup, "sample", body)
			if tt.missing == "" {
				if rec.Code != http.StatusOK || set != 1 {
					t.Errorf("%s, %s: %d %s", tt.name, what, rec.Code, rec.Body)
				}
				continue
			}
			b := decode[struct {
				Error struct {
					Code, Message string
					Data          webapi.MissingCapability
				}
			}](t, rec)
			if rec.Code != http.StatusForbidden || b.Error.Code != webapi.CodeMissingCapability || b.Error.Data.Capability != string(tt.missing) ||
				!strings.Contains(b.Error.Message, tt.sentence) || set != 0 {
				t.Errorf("%s, %s: %d %s, %d sets; want %s missing (%q)", tt.name, what, rec.Code, rec.Body, set, tt.missing, tt.sentence)
			}
		}
		// Another setting of the group needs none of them.
		if g := acting(t); slices.Contains(tt.caps, settingsapi.CapGroup("sample")) {
			g.set = func(settings.Patch) (settings.Doc, error) { return g.snap, nil }
			if rec, _ := call(t, newAPI(t, english(t), g), v, http.MethodPatch, settingsapi.PathGroup, "sample", `{"baseVersion":4,"values":{"shadow":true}}`); rec.Code != http.StatusOK {
				t.Errorf("%s: another setting: %d %s", tt.name, rec.Code, rec.Body)
			}
		}
		rec, _ := call(t, newAPI(t, english(t), acting(t)), v, http.MethodGet, settingsapi.PathGroups, "", "")
		f, err := fieldOf(decode[settingsapi.Index](t, rec), "count")
		if err != nil {
			t.Fatal(err)
		}
		if f.ReadOnly != (tt.missing != "") || !f.Protected {
			t.Errorf("%s: read-only %v, protected %v", tt.name, f.ReadOnly, f.Protected)
		}
	}
}

// fieldOf is the first group's field key.
func fieldOf(x settingsapi.Index, key string) (settingsapi.Field, error) {
	for _, s := range x.Groups[0].Sections {
		for i := range s.Fields {
			if f := &s.Fields[i]; f.Key == key {
				return *f, nil
			}
		}
	}
	return settingsapi.Field{}, errors.New("no field " + key)
}
