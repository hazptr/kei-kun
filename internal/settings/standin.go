package settings

import (
	"context"
	"strings"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// Static are a feature module's static declarations, which StandIn keeps.
type Static struct {
	Permissions  discord.Permissions
	Capabilities []core.Capability
	Scopes       []core.Scope
}

// StandIn stands in for a feature module that isn't built (ADR 0020 §1): Off, or Down because
// its settings are invalid or its Resume failed. It keeps the module's name, its permissions
// (so the invite link and the required set don't change with the mode) and its access
// declarations (so its grants stay configurable and its overrides aren't stale; it registers no
// command or component, so nothing reaches a gate). Its Reporter is OK with no detail for
// ModeOff (the row's mode says Off), whatever problems the module's settings have; otherwise Down with the problems as its
// detail, one health field each. Settings problems name their field (group.key, or the group:
// cmd/kei-kun qualifies them) and read "invalid settings: …"; a problem naming no field (a
// failed Resume) is the detail as it is.
func StandIn(module string, st Static, mode core.Mode, problems []core.FieldError) core.Module {
	return standIn{name: module, st: st, mode: mode, problems: append([]core.FieldError(nil), problems...)}
}

type standIn struct {
	name     string
	st       Static
	mode     core.Mode
	problems []core.FieldError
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

// Health is OK for an Off module, else Down naming each problem.
func (u standIn) Health(context.Context) core.Health {
	if u.mode == core.ModeOff {
		return core.Health{State: core.StateOK}
	}
	msgs := make([]string, len(u.problems))
	fields := make([]core.Field, len(u.problems))
	settings := false
	for i, p := range u.problems {
		msgs[i] = p.Error()
		name := p.Field()
		if name == "" {
			name = "error"
		} else {
			settings = true
		}
		fields[i] = core.Field{Name: name, Value: p.English()}
	}
	detail := strings.Join(msgs, "; ")
	if settings {
		detail = "invalid settings: " + detail
	}
	return core.Health{State: core.StateDown, Detail: detail, Fields: fields}
}
