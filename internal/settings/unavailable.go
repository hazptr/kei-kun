package settings

import (
	"context"
	"strings"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// Unavailable stands in for a module whose settings are invalid, so it isn't built: same
// name, the module's permissions (needs, so the required set doesn't change while its settings
// are fixed), and a Reporter that is Down with the problems as its detail, one health field
// each.
func Unavailable(module string, needs discord.Permissions, problems []core.FieldError) core.Module {
	return unavailable{name: module, needs: needs, problems: append([]core.FieldError(nil), problems...)}
}

type unavailable struct {
	name     string
	needs    discord.Permissions
	problems []core.FieldError
}

var (
	_ core.Reporter     = unavailable{}
	_ core.Permissioned = unavailable{}
)

func (u unavailable) Name() string { return u.name }

// Permissions is the replaced module's.
func (u unavailable) Permissions() discord.Permissions { return u.needs }

// Health is Down, naming each problem.
func (u unavailable) Health(context.Context) core.Health {
	msgs := make([]string, len(u.problems))
	fields := make([]core.Field, len(u.problems))
	for i, p := range u.problems {
		msgs[i] = p.Error()
		name := p.Field()
		if name == "" {
			name = "settings"
		}
		fields[i] = core.Field{Name: name, Value: p.English()}
	}
	return core.Health{
		State:  core.StateDown,
		Detail: "invalid settings: " + strings.Join(msgs, "; "),
		Fields: fields,
	}
}
