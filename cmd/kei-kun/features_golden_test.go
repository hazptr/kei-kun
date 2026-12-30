package main

import (
	"bytes"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/goldentest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// invalidate makes name's own settings group invalid; false for a feature that has none.
func invalidate(s *botSettings, name string) bool {
	bad := []core.FieldError{core.ErrText(name+".x", "bad")}
	switch name {
	case "mod":
		s.mod.src, s.mod.problems = nil, bad
	case "modlog":
		s.modlog.src, s.modlog.problems = nil, bad
	case "antispam":
		s.antispam.src, s.antispam.problems = nil, bad
	case "tags":
		s.tags.src, s.tags.problems = nil, bad
	case "welcome":
		s.welcome.src, s.welcome.problems = nil, bad
	case "levels":
		s.levels.src, s.levels.problems = nil, bad
	case "github":
		s.github.src, s.github.problems = nil, bad
	case "extannounce":
		s.extannounce.src, s.extannounce.problems = nil, bad
	case "extlookup":
		s.extlookup.src, s.extlookup.problems = nil, bad
	case "emoji":
		s.emoji.src, s.emoji.problems = nil, bad
	case "reports":
		s.reports.src, s.reports.problems = nil, bad
	case "quotes":
		s.quotes.src, s.quotes.problems = nil, bad
	case "starboard":
		s.starboard.src, s.starboard.problems = nil, bad
	case "updates":
		s.updates.src, s.updates.problems = nil, bad
	default:
		return false
	}
	return true
}

// TestFeaturesGolden: what the host and the dashboard get of each feature, alone, in each mode it offers
// and with invalid settings, then the order of all of them, against testdata/features.golden
// (GOLDEN_UPDATE=1 rewrites it). Nothing is started.
func TestFeaturesGolden(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	registered := registeredSettings(t, pool, core.ModeOff)
	cfg := dashboardConfig(t)
	cfg.GitHubToken = "tok" // without one github has fewer jobs
	catalog := i18ntest.Catalog(t)
	build := func(modes map[string]core.Mode, edit func(*botSettings)) *builtHost {
		t.Helper()
		set, r := registered, &discordtest.Rest{}
		set.modes = modes
		edit(&set)
		built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, pool, catalog, discordtest.Client(r),
			readyGateway{}, boundGuard(t, discordtest.GuildID), nil, slog.New(slog.DiscardHandler), testOps())
		if err != nil {
			t.Fatal(err)
		}
		if calls := r.Calls(); len(calls) != 0 {
			t.Errorf("Discord calls %+v", calls)
		}
		return &built
	}
	valid := func(*botSettings) {}

	var b bytes.Buffer
	for _, f := range features() {
		alone := func(mode core.Mode, edit func(*botSettings)) string {
			modes := allModes(core.ModeOff)
			modes[f.Name] = mode
			return featureParts(t, build(modes, edit), f.Name)
		}
		invalid := func(s *botSettings) { invalidate(s, f.Name) }
		hasGroup := invalidate(&botSettings{}, f.Name)
		fmt.Fprintf(&b, "%s off: %s\n", f.Name, alone(core.ModeOff, valid))
		if hasGroup {
			fmt.Fprintf(&b, "%s off, invalid: %s\n", f.Name, alone(core.ModeOff, invalid))
		}
		if f.Shadow {
			fmt.Fprintf(&b, "%s shadow: %s\n", f.Name, alone(core.ModeShadow, valid))
		}
		fmt.Fprintf(&b, "%s on: %s\n", f.Name, alone(core.ModeOn, valid))
		if hasGroup {
			fmt.Fprintf(&b, "%s on, invalid: %s\n", f.Name, alone(core.ModeOn, invalid))
		}
	}
	noShared := func(s *botSettings) {
		s.shared.src, s.shared.problems = nil, []core.FieldError{core.ErrText("shared.x", "bad")}
	}
	noAccess := func(s *botSettings) {
		s.access.src, s.access.problems = nil, []core.FieldError{core.ErrText("access.staff_roles", "bad")}
	}
	for _, all := range []struct {
		name string
		mode core.Mode
		edit func(*botSettings)
	}{
		{"off", core.ModeOff, valid},
		{"shadow", core.ModeShadow, valid},
		{"on", core.ModeOn, valid},
		{"off, shared invalid", core.ModeOff, noShared},
		{"on, shared invalid", core.ModeOn, noShared},
		{"on, access invalid", core.ModeOn, noAccess},
	} {
		built := build(allModes(all.mode), all.edit)
		hosted := built.host.Modules()
		mods := make([]string, len(hosted))
		for i, m := range hosted {
			mods[i] = m.Name() + standInMark(m)
		}
		fmt.Fprintf(&b, "all %s:\n  modules %s\n  chain %s\n  takers %s\n  sections %s\n", all.name, strings.Join(mods, " "),
			typeNames(built.chain), typeNames(built.takers), strings.Join(sectionNames(built), " "))
	}
	goldentest.Check(t, "features.golden", b.String()+"\n")
}

// typeNames are the types of vs.
func typeNames[T any](vs []T) string {
	names := make([]string, len(vs))
	for i, v := range vs {
		names[i] = fmt.Sprintf("%T", v)
	}
	return strings.Join(names, " ")
}

func isStandIn(m core.Module) bool {
	return strings.HasSuffix(fmt.Sprintf("%T", m), "settings.standIn")
}

func standInMark(m core.Module) string {
	if isStandIn(m) {
		return "(stand-in)"
	}
	return ""
}

// featureParts names what built has of the feature name: its module, step, section, events, jobs and gates.
func featureParts(t *testing.T, built *builtHost, name string) string {
	t.Helper()
	mods := built.host.Modules()
	i := slices.IndexFunc(mods, func(m core.Module) bool { return m.Name() == name })
	if i < 0 {
		t.Fatalf("%s isn't hosted", name)
	}
	m := mods[i]
	parts := []string{"module"}
	if isStandIn(m) {
		parts[0] = "stand-in"
	}
	if s, ok := m.(core.Trigger); ok {
		parts = append(parts, "step")
		if !slices.Contains(built.chain, s) {
			t.Errorf("%s is a step, and the chain doesn't have it", name)
		}
	}
	hasSection := slices.Contains(sectionNames(built), name)
	if hasSection {
		parts = append(parts, "section")
	}
	if _, ok := m.(webapi.Provider); ok && !hasSection {
		t.Errorf("%s provides a section, and the dashboard has none", name)
	}
	if l, ok := m.(core.Listener); ok {
		var subs core.Subscriptions
		l.Listen(&subs)
		events := map[string]bool{}
		for _, s := range subs.List() {
			events[s.Event.Elem().Name()] = true
		}
		parts = append(parts, "events "+strings.Join(slices.Sorted(maps.Keys(events)), " "))
	}
	if w, ok := m.(core.Worker); ok {
		all := w.Jobs()
		jobs := make([]string, len(all))
		for i, j := range all {
			jobs[i] = j.Name
		}
		parts = append(parts, "jobs "+strings.Join(jobs, " "))
	}
	var gates []string
	for _, g := range built.host.Gates() {
		if g.Module == name {
			gates = append(gates, fmt.Sprintf("%s %s", g.Kind, g.Key))
		}
	}
	if len(gates) > 0 {
		parts = append(parts, "gates "+strings.Join(gates, ", "))
	}
	return strings.Join(parts, "; ")
}

// sectionNames are the names of the dashboard's sections, in navigation order.
func sectionNames(built *builtHost) []string {
	var out []string
	for _, m := range built.host.Modules() {
		d, ok := m.(*dashboard.Dashboard)
		if !ok {
			continue
		}
		for _, r := range d.Routes() {
			rest, ok := strings.CutPrefix(r.Path, webapi.SectionPrefix)
			name, _, _ := strings.Cut(rest, "/")
			if ok && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}
