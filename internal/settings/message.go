package settings

import (
	"slices"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// Names gives a role's or channel's name by ID for the dashboard (from the bot's cache): kind
// is the kind of the setting the ID belongs to. False shows the ID.
type Names func(kind Kind, id snowflake.ID) (string, bool)

// FormMessage is e as the dashboard's form shows it: the catalog's message with the setting
// (its {field} subject) and every other setting named by label, values of an enum by their
// choice labels, and a role or channel ID of the setting by name when names knows it (names may
// be nil). It ends with a period unless the message already ends a sentence: "Delete history
// must be above 0 when Action is Softban." A key or value fields doesn't describe shows as it
// is. The text is English (core.Msg.English) until the dashboard renders in the viewer's locale
// (ADR 0007, i18n-settings); the CLI's form is e.Error().
func FormMessage(fields []FieldInfo, e core.FieldError, names Names) string {
	msg := e.Render(formNamer(fields, names), core.Msg.English)
	if msg == "" || strings.HasSuffix(msg, ".") || strings.HasSuffix(msg, "!") || strings.HasSuffix(msg, "?") {
		return msg
	}
	return msg + "."
}

// formNamer names a setting by its label, a value of an enum by its choice label, and a role or
// channel ID of a role or channel setting by names; anything fields doesn't describe stays as
// it is written.
func formNamer(fields []FieldInfo, names Names) core.Namer {
	return func(key, value string) (core.Msg, bool) {
		i := slices.IndexFunc(fields, func(f FieldInfo) bool { return f.Key == key })
		if i < 0 {
			return core.Msg{}, false
		}
		f := fields[i]
		if value == "" {
			return core.Literal(f.Label), true
		}
		if c := slices.IndexFunc(f.Choices, func(c Choice) bool { return c.Value == value }); c >= 0 {
			return core.Literal(f.Choices[c].Label), true
		}
		switch f.Kind {
		case KindRole, KindRoles, KindChannel, KindChannels:
			id, err := snowflake.Parse(value)
			if err != nil || names == nil {
				return core.Msg{}, false
			}
			name, ok := names(f.Kind, id)
			return core.Literal(name), ok
		default:
			return core.Msg{}, false
		}
	}
}
