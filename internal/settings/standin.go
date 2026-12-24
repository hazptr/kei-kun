package settings

import (
	"context"
	"slices"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// Static are a feature module's static declarations, which StandIn keeps.
type Static struct {
	Permissions  discord.Permissions
	Capabilities []core.Capability
	Scopes       []core.Scope
}

// StandIn stands in for a feature module that isn't registered (ADR 0020 §1): Off, or Down because
// its settings are invalid (HealthProblems) or its Resume failed. It keeps the module's name, its
// permissions (so the invite link and the required set don't change with the mode) and its access
// declarations (so its grants stay configurable and its overrides aren't stale; it registers no
// command or component, so nothing reaches a gate). Its Reporter is OK for ModeOff (the row's mode
// says Off), whatever problems the module's settings have; otherwise it has the problems.
func StandIn(module string, st Static, mode core.Mode, problems []core.Problem) core.Module {
	return standIn{name: module, st: st, mode: mode, problems: slices.Clone(problems)}
}

type standIn struct {
	name     string
	st       Static
	mode     core.Mode
	problems []core.Problem
}

var (
	_ core.Reporter     = standIn{}
	_ core.Permissioned = standIn{}
	_ core.Capable      = standIn{}
	_ core.Scoped       = standIn{}
)

// Capabilities is the replaced module's.
func (u standIn) Capabilities() []core.Capability { return u.st.Capabilities }

// Scopes is the replaced module's.
func (u standIn) Scopes() []core.Scope { return u.st.Scopes }

func (u standIn) Name() string { return u.name }

// Permissions is the replaced module's.
func (u standIn) Permissions() discord.Permissions { return u.st.Permissions }

// Health is OK for an Off module, else its problems.
func (u standIn) Health(context.Context) core.Health {
	var h core.Health
	if u.mode != core.ModeOff {
		h.AddAll(u.problems)
	}
	return h
}
