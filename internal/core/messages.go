package core

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/duration"
)

// FieldError is a problem with one setting, by its key in the settings group; a cross-field
// rule names the field to change. Validate returns them by value (not pointer), alone or joined
// with errors.Join; decoding and text parsing report theirs the same way.
//
// The message is a catalog ID and named arguments, written once and rendered by each editor:
// Error (the CLI, logs) in English with keys and values ("honeypot_delete_messages: must be
// above 0 when honeypot_action is softban"), the dashboard with labels and choice labels
// ("Delete history must be above 0 when Action is Softban."). Build it with the Err…
// constructors, so every argument a message names is there and of its kind.
//
// A FieldError isn't comparable (Args is a slice); compare Field and Error, or the IDs and
// arguments with reflect.DeepEqual.
type FieldError struct {
	Field string // the setting's key; "" for the group as a whole
	ID    MsgID
	// Args fill the message's placeholders by name. Read-only once built: copies of a
	// FieldError share them. The setting itself is the implicit "field" placeholder.
	Args []Arg
}

// Arg is one named argument of a message. Value is one of: a Ref (another setting, or values
// of one), a Quoted (text from input), a time.Duration, an int, a snowflake.ID (a role or
// channel of the setting), or a string (text as it is: MsgText and MsgFieldText only).
type Arg struct {
	Name  string
	Value any
}

// Quoted is an argument holding text from input, shown quoted.
type Quoted string

// Ref is an argument naming a setting of the same group (KeyRef) or values of one (ValueRef),
// so each editor names it its own way.
type Ref struct {
	Key    string
	Values []string // none: the setting itself
}

// KeyRef names the setting key.
func KeyRef(key string) Ref { return Ref{Key: key} }

// ValueRef names values of the setting key: one, or a list ("one of {choices}").
func ValueRef(key string, values ...string) Ref { return Ref{Key: key, Values: values} }

// String is the key, or the values joined with ", ".
func (r Ref) String() string {
	if len(r.Values) == 0 {
		return r.Key
	}
	return strings.Join(r.Values, ", ")
}

// Error reports that the English message for the CLI and the logs: the setting as "key:", other settings
// and values as keys and values.
func (e FieldError) Error() string {
	return e.Render(nil, func(a Arg) (string, bool) {
		if a.Name == FieldArg {
			if e.Field == "" {
				return "", true
			}
			return e.Field + ":", true
		}
		return "", false
	})
}

// Msg is the English message without its subject ("must be above 0"), for a list that names
// the setting itself, such as a health field.
func (e FieldError) Msg() string {
	return e.Render(nil, func(a Arg) (string, bool) { return "", a.Name == FieldArg })
}

// FieldArg is the placeholder of the setting a FieldError is about, filled with KeyRef(Field).
const FieldArg = "field"

// Render is the message as catalog has it for e.ID (English's text when catalog is nil or
// doesn't have it), each {name} placeholder filled with the argument of that name: as arg
// renders it when arg returns true, else as ArgText does. The setting itself is the argument
// FieldArg, a KeyRef. A placeholder without an argument stays "{name}"; an ID no catalog has
// renders as the ID and its arguments. Never fails.
func (e FieldError) Render(catalog func(MsgID) string, arg func(Arg) (string, bool)) string {
	args := append([]Arg{{Name: FieldArg, Value: KeyRef(e.Field)}}, e.Args...)
	text := func(a Arg) string {
		if arg != nil {
			if s, ok := arg(a); ok {
				return s
			}
		}
		return ArgText(a.Value)
	}
	var format string
	if catalog != nil {
		format = catalog(e.ID)
	}
	if format == "" {
		format = English(e.ID)
	}
	if format == "" {
		parts := make([]string, len(args))
		for i, a := range args {
			parts[i] = a.Name + "=" + text(a)
		}
		return string(e.ID) + " (" + strings.Join(parts, ", ") + ")"
	}
	out := fill(format, func(name string) (string, bool) {
		i := slices.IndexFunc(args, func(a Arg) bool { return a.Name == name })
		if i < 0 {
			return "", false
		}
		return text(args[i]), true
	})
	return strings.TrimSpace(out)
}

// fill replaces each {name} in format (name: lowercase letters, digits, _) with value(name);
// a placeholder value doesn't know stays as it is, and so does any other brace. This is the
// {name} subset of ICU MessageFormat.
func fill(format string, value func(name string) (string, bool)) string {
	var b strings.Builder
	for {
		open := strings.IndexByte(format, '{')
		if open < 0 {
			break
		}
		end := strings.IndexByte(format[open:], '}')
		if end < 0 {
			break
		}
		name := format[open+1 : open+end]
		b.WriteString(format[:open])
		if v, ok := value(name); validArgName(name) && ok {
			b.WriteString(v)
		} else {
			b.WriteString(format[open : open+end+1])
		}
		format = format[open+end+1:]
	}
	b.WriteString(format)
	return b.String()
}

// placeholders lists the names of format's {name} placeholders, in order.
func placeholders(format string) []string {
	var names []string
	fill(format, func(name string) (string, bool) {
		names = append(names, name)
		return "", true
	})
	return names
}

func validArgName(s string) bool {
	return s != "" && strings.IndexFunc(s, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_'
	}) < 0
}

// ArgText is an argument's value as English text: a Ref as Ref.String, a Quoted in Go quotes,
// a duration as duration.Format writes it, an ID and a number in decimal, a string as it is.
func ArgText(v any) string {
	switch v := v.(type) {
	case Ref:
		return v.String()
	case Quoted:
		return strconv.Quote(string(v))
	case time.Duration:
		return duration.Format(v)
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

// MsgID identifies a FieldError message. IDs are stable: a translation catalog is keyed by
// them, so a changed meaning gets a new ID, while the English text may be reworded.
type MsgID string

// The messages, generic so every group's rules share them. A new rule reuses one, or adds an
// ID here, its English text in englishCatalog and its Err… constructor.
const (
	MsgText          MsgID = "text"       // {text}: an error from outside the catalog, group-level
	MsgFieldText     MsgID = "field_text" // {field} {text}: the same about one setting
	MsgUnset         MsgID = "unset"
	MsgNotBool       MsgID = "not_bool"
	MsgNotInt        MsgID = "not_int"
	MsgNotDuration   MsgID = "not_duration"
	MsgNotString     MsgID = "not_string"
	MsgNotIDOrNull   MsgID = "not_id_or_null"
	MsgNotIDList     MsgID = "not_id_list"
	MsgBlank         MsgID = "blank"
	MsgPadded        MsgID = "padded"
	MsgControl       MsgID = "control"
	MsgTooLong       MsgID = "too_long"
	MsgNotChoice     MsgID = "not_choice"
	MsgNotID         MsgID = "not_id"
	MsgListNotID     MsgID = "list_not_id"
	MsgContainsZero  MsgID = "contains_zero"
	MsgListedTwice   MsgID = "listed_twice"
	MsgAboveZero     MsgID = "above_zero"
	MsgAtLeast       MsgID = "at_least"
	MsgBetween       MsgID = "between"
	MsgAboveZeroWhen MsgID = "above_zero_when"
)

// English is the English text of id, "" for an ID the catalog doesn't have.
func English(id MsgID) string { return englishCatalog()[id] }

// EnglishCatalog is every message's English text by ID. Each message about a setting starts
// with {field}, its subject; lowercase, terse, no final period.
func EnglishCatalog() map[MsgID]string { return englishCatalog() }

func englishCatalog() map[MsgID]string {
	return map[MsgID]string{
		MsgText:          "{text}",
		MsgFieldText:     "{field} {text}",
		MsgUnset:         "{field} must be set",
		MsgNotBool:       "{field} must be true or false",
		MsgNotInt:        "{field} must be a whole number",
		MsgNotDuration:   "{field} must be a duration (30s, 1h30m, 7d)",
		MsgNotString:     "{field} must be a string",
		MsgNotIDOrNull:   "{field} must be an ID as a decimal string, or null",
		MsgNotIDList:     "{field} must be a list of IDs as decimal strings",
		MsgBlank:         "{field} is blank",
		MsgPadded:        "{field} starts or ends with whitespace",
		MsgControl:       "{field} contains a control character other than newline or tab",
		MsgTooLong:       "{field} must be at most {max} characters",
		MsgNotChoice:     "{field} must be one of {choices}",
		MsgNotID:         "{field} must be an ID, not {input}",
		MsgListNotID:     "{field} contains {input}, not an ID",
		MsgContainsZero:  "{field} contains 0",
		MsgListedTwice:   "{field} lists {id} twice",
		MsgAboveZero:     "{field} must be above 0",
		MsgAtLeast:       "{field} must be at least {min}",
		MsgBetween:       "{field} must be between {low} and {high}",
		MsgAboveZeroWhen: "{field} must be above 0 when {setting} is {value}",
	}
}

// Bound is the type of a numeric bound in a message: a number or a duration.
type Bound interface{ int | time.Duration }

func fieldError(key string, id MsgID, args ...Arg) FieldError {
	return FieldError{Field: key, ID: id, Args: args}
}

// TextError is a group-level problem whose message is text as it is: an error from outside
// the catalog, passed on untranslated.
func TextError(text string) FieldError { return fieldError("", MsgText, Arg{"text", text}) }

// ErrText is TextError about the setting key.
func ErrText(key, text string) FieldError { return fieldError(key, MsgFieldText, Arg{"text", text}) }

// ErrUnset reports that the value must be set.
func ErrUnset(key string) FieldError { return fieldError(key, MsgUnset) }

// ErrNotBool reports that a stored value isn't true or false.
func ErrNotBool(key string) FieldError { return fieldError(key, MsgNotBool) }

// ErrNotInt reports that the value isn't a whole number.
func ErrNotInt(key string) FieldError { return fieldError(key, MsgNotInt) }

// ErrNotDuration reports that the value isn't a duration.
func ErrNotDuration(key string) FieldError { return fieldError(key, MsgNotDuration) }

// ErrNotString reports that a stored value isn't a string.
func ErrNotString(key string) FieldError { return fieldError(key, MsgNotString) }

// ErrNotIDOrNull reports that a stored ID is neither a decimal string nor null.
func ErrNotIDOrNull(key string) FieldError { return fieldError(key, MsgNotIDOrNull) }

// ErrNotIDList reports that a stored list isn't a list of decimal strings.
func ErrNotIDList(key string) FieldError { return fieldError(key, MsgNotIDList) }

// ErrBlank reports that the text is only whitespace.
func ErrBlank(key string) FieldError { return fieldError(key, MsgBlank) }

// ErrPadded reports that the text starts or ends with whitespace.
func ErrPadded(key string) FieldError { return fieldError(key, MsgPadded) }

// ErrControl reports that the text holds a control character other than newline or tab.
func ErrControl(key string) FieldError { return fieldError(key, MsgControl) }

// ErrTooLong reports that the text is longer than most characters allow.
func ErrTooLong(key string, most int) FieldError {
	return fieldError(key, MsgTooLong, Arg{"max", most})
}

// ErrNotChoice reports that the value isn't one of choices (the enum's values).
func ErrNotChoice(key string, choices ...string) FieldError {
	return fieldError(key, MsgNotChoice, Arg{"choices", ValueRef(key, choices...)})
}

// ErrNotID reports that input isn't an ID.
func ErrNotID(key, input string) FieldError {
	return fieldError(key, MsgNotID, Arg{"input", Quoted(input)})
}

// ErrListNotID reports that an entry of the list, input, isn't an ID.
func ErrListNotID(key, input string) FieldError {
	return fieldError(key, MsgListNotID, Arg{"input", Quoted(input)})
}

// ErrContainsZero reports that the list holds ID 0.
func ErrContainsZero(key string) FieldError { return fieldError(key, MsgContainsZero) }

// ErrListedTwice reports that the list holds id twice.
func ErrListedTwice(key string, id snowflake.ID) FieldError {
	return fieldError(key, MsgListedTwice, Arg{"id", id})
}

// ErrAboveZero reports that the value must be above 0.
func ErrAboveZero(key string) FieldError { return fieldError(key, MsgAboveZero) }

// ErrAtLeast reports that the value must be at least the bound least.
func ErrAtLeast[N Bound](key string, least N) FieldError {
	return fieldError(key, MsgAtLeast, Arg{"min", least})
}

// ErrBetween reports that the value must be from low to high, both included.
func ErrBetween[N Bound](key string, low, high N) FieldError {
	return fieldError(key, MsgBetween, Arg{"low", low}, Arg{"high", high})
}

// ErrAboveZeroWhen reports that the value must be above 0 while the other setting is value.
func ErrAboveZeroWhen(key, setting, value string) FieldError {
	return fieldError(key, MsgAboveZeroWhen, Arg{"setting", KeyRef(setting)}, Arg{"value", ValueRef(setting, value)})
}
