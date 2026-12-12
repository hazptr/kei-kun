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
// is. The text is English (core.English) until translations exist; the CLI's form is
// e.Error().
func FormMessage(fields []FieldInfo, e core.FieldError, names Names) string {
	msg := e.Render(nil, func(a core.Arg) (string, bool) {
		switch v := a.Value.(type) {
		case core.Ref:
			return formRef(fields, v), true
		case snowflake.ID:
			return formID(fields, e.Field, v, names)
		default:
			return "", false
		}
	})
	if msg == "" || strings.HasSuffix(msg, ".") || strings.HasSuffix(msg, "!") || strings.HasSuffix(msg, "?") {
		return msg
	}
	return msg + "."
}

// formID is a role or channel ID of the setting key by name.
func formID(fields []FieldInfo, key string, id snowflake.ID, names Names) (string, bool) {
	i := slices.IndexFunc(fields, func(f FieldInfo) bool { return f.Key == key })
	if names == nil || i < 0 {
		return "", false
	}
	return names(fields[i].Kind, id)
}

func formRef(fields []FieldInfo, r core.Ref) string {
	if len(r.Values) == 0 {
		return label(fields, r.Key)
	}
	i := slices.IndexFunc(fields, func(f FieldInfo) bool { return f.Key == r.Key })
	out := make([]string, len(r.Values))
	for j, v := range r.Values {
		out[j] = v
		if i < 0 {
			continue
		}
		if c := slices.IndexFunc(fields[i].Choices, func(c Choice) bool { return c.Value == v }); c >= 0 {
			out[j] = fields[i].Choices[c].Label
		}
	}
	return strings.Join(out, ", ")
}

// label is the label of the setting key, or key if fields doesn't have it.
func label(fields []FieldInfo, key string) string {
	if i := slices.IndexFunc(fields, func(f FieldInfo) bool { return f.Key == key }); i >= 0 {
		return fields[i].Label
	}
	return key
}
