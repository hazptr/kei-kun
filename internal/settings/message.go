package settings

import (
	"slices"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// Names gives a role's or channel's name by ID for the dashboard (from the bot's cache): kind
// is the kind of the setting the ID belongs to. False shows the ID.
type Names func(kind Kind, id snowflake.ID) (string, bool)

// Printer renders settings text and field errors in one locale (*i18n.Printer): Text a
// message, FieldError with settings and values named by name, Sentence ending a rendered text
// as a sentence of the locale.
type Printer interface {
	Text(m core.Msg) string
	FieldError(e core.FieldError, name core.Namer) string
	Sentence(text string) string
}

// FormMessage is e as the dashboard's form shows it, rendered by p: the catalog's message with
// the setting (its {field} subject) and every other setting named by label, values of an enum by
// their choice labels, and a role or channel ID of the setting by name when names knows it
// (names may be nil), ended as a sentence (p.Sentence): "Delete history must be above 0 when
// Action is Softban." An item's field is named by the setting's label, the item's position and
// the field's label ("Steps 2: Duration must be between 1s and 27d23h59m."). A key or value
// fields doesn't describe shows as it is written. fields are resolved (Group.Fields), so labels
// and choice labels render in p's locale. The CLI's form is e.Error().
func FormMessage(p Printer, fields []FieldInfo, e core.FieldError, names Names) string {
	return p.Sentence(p.FieldError(e, formNamer(fields, names)))
}

// formNamer names a setting by its label (an item and an item's field by formLabel), a value of
// an enum by its choice label, and a role or channel ID of a role or channel setting by names;
// anything fields doesn't describe stays as it is written.
func formNamer(fields []FieldInfo, names Names) core.Namer {
	return func(key, value string) (core.Msg, bool) {
		f, ok := lookup(fields, key)
		if !ok {
			return core.Msg{}, false
		}
		if value == "" {
			return formLabel(fields, key, f), true
		}
		if c := slices.IndexFunc(f.Choices, func(c Choice) bool { return c.Value == value }); c >= 0 {
			return f.Choices[c].Label, true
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

// formLabel is the label of the setting name, which f describes: an item's as the setting's
// label and the item's position ("Steps 2"), an item field's with the field's label too ("Steps
// 2: Duration").
func formLabel(fields []FieldInfo, name string, f FieldInfo) core.Msg {
	key, n, field, isItem := core.SplitItemField(name)
	switch {
	case !isItem:
		return f.Label
	case field == "":
		return core.MsgItem(f.Label, n)
	}
	parent, _ := lookup(fields, key)
	return core.MsgItemField(parent.Label, n, f.Label)
}

// lookup describes the setting name: a key of fields, an item of a records setting (core.Item,
// described as the setting) or an item's field (core.ItemField).
func lookup(fields []FieldInfo, name string) (FieldInfo, bool) {
	find := func(fields []FieldInfo, key string) (FieldInfo, bool) {
		if i := slices.IndexFunc(fields, func(f FieldInfo) bool { return f.Key == key }); i >= 0 {
			return fields[i], true
		}
		return FieldInfo{}, false
	}
	key, _, item, isItem := core.SplitItemField(name)
	if !isItem {
		return find(fields, name)
	}
	parent, ok := find(fields, key)
	switch {
	case !ok || parent.Kind != KindRecords:
		return FieldInfo{}, false
	case item == "":
		return parent, true
	}
	return find(parent.Items, item)
}
