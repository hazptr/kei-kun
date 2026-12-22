package settings

import (
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
)

// HealthProblems are the problems of stored settings as health shows them, each in state: the
// message with the setting named by its label, and fixed at its key. Each problem names its field
// "group.key", or the group; fields are a group's resolved fields (Group.Fields), nil for a group
// it doesn't know, whose settings then read by key.
func HealthProblems(state core.State, problems []core.FieldError, fields func(group string) []FieldInfo) []core.Problem {
	out := make([]core.Problem, len(problems))
	for i, e := range problems {
		group, key, _ := strings.Cut(e.Field(), ".")
		out[i] = core.Problem{State: state, Text: e.Named(groupNamer(group, fields(group)))}
		if group == "" {
			continue
		}
		if item, _, _, ok := core.SplitItemField(key); ok {
			key = item
		}
		out[i].Fix = core.FixSetting(group, key)
	}
	return out
}

// NotStarted is the problem of a module whose Resume failed; the log has the error.
func NotStarted() core.Problem {
	return core.Problem{State: core.StateDown, Text: msgHealthNotStarted()}
}

// groupNamer is formNamer for messages naming group's settings with or without the group.
func groupNamer(group string, fields []FieldInfo) core.Namer {
	name := formNamer(fields, nil)
	return func(key, value string) (core.Msg, bool) { return name(strings.TrimPrefix(key, group+"."), value) }
}
