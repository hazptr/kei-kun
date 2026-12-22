package host_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/host"
)

// TestShadowRegistersNoCommands: a module in Shadow registers no command or component (nothing
// it owns reaches a gate); one On does.
func TestShadowRegistersNoCommands(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, host.Config{Modules: modules(map[string]core.Mode{"spam": core.ModeShadow, "tags": core.ModeOn})})
	mustRegister(t, h,
		&commander{
			name: "spam", cmds: []core.Command{slashCmd("spam", func(r handler.Router) { r.SlashCommand("/spam", noopSlash) })},
			components: func(r handler.Router) { r.ButtonComponent("/spam/undo", nil) },
		},
		&commander{name: "tags", cmds: []core.Command{slashCmd("tag", func(r handler.Router) { r.SlashCommand("/tag", noopSlash) })}},
	)
	start(t, h)
	created := h.Commands()
	names := make([]string, 0, len(created))
	for _, c := range created {
		names = append(names, c.CommandName())
	}
	if !slices.Equal(names, []string{"tag"}) {
		t.Errorf("commands %v, want tags' only", names)
	}
	for _, g := range h.Gates() {
		if g.Module == "spam" {
			t.Errorf("gate %s %s of the Shadow module", g.Kind, g.Key)
		}
	}
}

// TestShadowVerdictPasses: a Shadow module's chain step runs, but its verdict is Pass whatever it
// returns: a later step sees no claim and the chain goes on after a drop.
func TestShadowVerdictPasses(t *testing.T) {
	t.Parallel()
	for _, v := range []core.Verdict{core.Claim, core.Drop} {
		h, _, _ := newHost(t, host.Config{Inline: true, Modules: modules(map[string]core.Mode{"spam": core.ModeShadow, "levels": core.ModeOn})})
		var ran []string
		spam := &trigger{name: "spam", on: func(context.Context, *core.Message) (core.Verdict, error) {
			ran = append(ran, "spam")
			return v, nil
		}}
		levels := &trigger{name: "levels", on: func(_ context.Context, m *core.Message) (core.Verdict, error) {
			ran = append(ran, "levels:"+m.Claimed)
			return core.Pass, nil
		}}
		mustRegister(t, h, spam, levels)
		if err := h.Chain(spam, levels); err != nil {
			t.Fatal(err)
		}
		start(t, h)
		h.OnEvent(msg(1, 1, 1))
		if !slices.Equal(ran, []string{"spam", "levels:"}) {
			t.Errorf("verdict %v: ran %v", v, ran)
		}
	}
}

// TestModesPermissionsAndHealth: the required set skips Off modules (ActivePermissions) while
// the full set, the invite's, keeps them; each health row carries its module's mode, "" for one
// a core service.
func TestModesPermissionsAndHealth(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, host.Config{Modules: modules(map[string]core.Mode{"bans": core.ModeOff, "posts": core.ModeOn, "core": ""})})
	mustRegister(t, h,
		permissioned{"bans", discord.PermissionBanMembers},
		permissioned{"posts", discord.PermissionSendMessages},
		permissioned{"core", discord.PermissionViewChannel},
	)
	start(t, h)
	if p := h.Permissions(); p != discord.PermissionBanMembers|discord.PermissionSendMessages|discord.PermissionViewChannel {
		t.Errorf("Permissions = %d, want every module's", p)
	}
	if p := h.ActivePermissions(); p != discord.PermissionSendMessages|discord.PermissionViewChannel {
		t.Errorf("ActivePermissions = %d, want all but the Off module's", p)
	}
	for name, want := range map[string]core.Mode{"bans": core.ModeOff, "posts": core.ModeOn, "core": ""} {
		if got := healthOf(t, h, name).Mode; got != want {
			t.Errorf("%s row mode %q, want %q", name, got, want)
		}
	}
}

// modules are Config.Modules' entries for modules in modes, "" for a core service.
func modules(modes map[string]core.Mode) map[string]core.ModuleInfo {
	infos := make(map[string]core.ModuleInfo, len(modes))
	for name, mode := range modes {
		infos[name] = core.ModuleInfo{Label: core.Literal("The " + name), Group: name, Mode: mode}
	}
	return infos
}

// TestModulesUnnamed: with Config.Modules set, Register refuses a module it doesn't name; a row
// carries what it says of the module.
func TestModulesUnnamed(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, host.Config{Modules: modules(map[string]core.Mode{"tags": core.ModeOn})})
	if err := h.Register(named{"tags"}, named{"levels"}); err == nil || !strings.Contains(err.Error(), `"levels"`) {
		t.Errorf("register = %v, want levels refused: it has no label", err)
	}
	h, _, _ = newHost(t, host.Config{Modules: modules(map[string]core.Mode{"tags": core.ModeOn})})
	mustRegister(t, h, named{"tags"})
	if row := healthOf(t, h, "tags"); row.Label.English() != "The tags" || row.Group != "tags" {
		t.Errorf("row = %+v, want the module's label and group", row)
	}
}
