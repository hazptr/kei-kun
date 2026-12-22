package core

import (
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// FieldError is a problem with one setting, by its key in the settings group; a cross-field
// rule names the field to change. Validate returns them by value (not pointer), alone or joined
// with errors.Join; decoding and text parsing report theirs the same way.
//
// The message is a catalog message (core's namespace, locales/en/core.json) whose {field}
// placeholder is the setting, its subject, written once and rendered by each editor: Error (the
// CLI, logs) in English with keys and values ("honeypot_delete_messages: must be above 0 when
// honeypot_action is softban"), the dashboard with labels and choice labels ("Delete history
// must be above 0 when Action is Softban."), a printer in a locale. Build it with the Err…
// constructors, so every argument a message names is there and of its kind, and change its
// setting only with WithField, so the key and the message's subject agree. A group-level
// problem (Field "") is TextError's.
//
// A FieldError isn't comparable (its message's arguments are a slice); compare Field and
// Error, or whole errors with reflect.DeepEqual.
type FieldError struct {
	field string
	msg   Msg
}

// FieldArg is the placeholder of the setting a FieldError is about: its subject.
const FieldArg = "field"

// Field is the setting's key; "" for the group as a whole.
func (e FieldError) Field() string { return e.field }

// Msg is the message, its FieldArg argument KeyRef(Field).
func (e FieldError) Msg() Msg { return e.msg }

// WithField is e about the setting key instead (a decoded value's key, or a key qualified by its
// group), its subject changed with it. A group-level TextError becomes ErrText(key, text).
func (e FieldError) WithField(key string) FieldError {
	if e.msg.ID == MsgText("").ID {
		return FieldError{key, MsgFieldText(KeyRef(key), argString(e.msg, "text"))}
	}
	m := e.msg
	m.Args = append([]Arg(nil), m.Args...)
	for i := range m.Args {
		if m.Args[i].Name == FieldArg {
			m.Args[i].Value = KeyRef(key)
		}
	}
	return FieldError{key, m}
}

// argString is m's string argument name, "" when it has none.
func argString(m Msg, name string) string {
	for _, a := range m.Args {
		if s, ok := a.Value.(string); ok && a.Name == name {
			return s
		}
	}
	return ""
}

// Error is the English message for the CLI and the logs: the setting as "key:", other settings
// and values as keys and values ("dup_window: must be above 0").
func (e FieldError) Error() string {
	subject := Literal(noSubject)
	if e.field != "" {
		subject = Literal(e.field + ":")
	}
	return e.render(subject, nil, Msg.English)
}

// English is the message in English with the setting and its values named by key and value
// ("dup_window must be above 0"): Render(nil, Msg.English).
func (e FieldError) English() string { return e.Render(nil, Msg.English) }

// Render is the message as text renders a Msg (Msg.English, or a printer's Text), with the
// setting (its subject), every other setting and each value named by name (nil: by key and
// value as written; values of a list joined by core.list), and a role or channel ID of the
// setting named by name(Field, the ID in decimal) when it has a name. A subject of "" is left out
// with the space beside it, so the text has no double space. The text is trimmed. Never fails.
func (e FieldError) Render(name Namer, text func(Msg) string) string {
	subject := Literal(noSubject)
	if e.field != "" {
		subject = KeyRef(e.field).Msg(name)
	}
	return e.render(subject, name, text)
}

// Named is the message with the setting (its subject), every other setting, each value and the
// setting's role or channel IDs named by name, as Render names them: the message to keep where the
// text is rendered later.
func (e FieldError) Named(name Namer) Msg { return e.named(KeyRef(e.field).Msg(name), name) }

func (e FieldError) render(subject Msg, name Namer, text func(Msg) string) string {
	return strings.TrimSpace(dropSubject(text(e.named(subject, name))))
}

func (e FieldError) named(subject Msg, name Namer) Msg {
	m := e.msg
	m.Args = make([]Arg, len(e.msg.Args))
	for i, a := range e.msg.Args {
		switch v := a.Value.(type) {
		case Ref:
			a.Value = v.Msg(name)
		case snowflake.ID:
			if name != nil {
				if n, ok := name(e.field, v.String()); ok {
					a.Value = n
				}
			}
		}
		if a.Name == FieldArg {
			a.Value = subject
		}
		m.Args[i] = a
	}
	return m
}

// Bound is the type of a numeric bound in a message: a number or a duration.
type Bound interface{ int | time.Duration }

// TextError is a group-level problem whose message is text as it is: an error from outside
// the catalog, passed in as a String argument and never translated.
func TextError(text string) FieldError { return FieldError{msg: MsgText(text)} }

// ErrText is TextError about the setting key: text from outside the catalog, a String
// argument, after the setting.
func ErrText(key, text string) FieldError {
	return FieldError{key, MsgFieldText(KeyRef(key), text)}
}

// ErrUnset reports that the value must be set.
func ErrUnset(key string) FieldError { return FieldError{key, MsgUnset(KeyRef(key))} }

// ErrNotBool reports that a stored value isn't true or false.
func ErrNotBool(key string) FieldError { return FieldError{key, MsgNotBool(KeyRef(key))} }

// ErrNotInt reports that the value isn't a whole number.
func ErrNotInt(key string) FieldError { return FieldError{key, MsgNotInt(KeyRef(key))} }

// ErrNotDuration reports that the value isn't a duration.
func ErrNotDuration(key string) FieldError { return FieldError{key, MsgNotDuration(KeyRef(key))} }

// ErrNotString reports that a stored value isn't a string.
func ErrNotString(key string) FieldError { return FieldError{key, MsgNotString(KeyRef(key))} }

// ErrNotIDOrNull reports that a stored ID is neither a decimal string nor null.
func ErrNotIDOrNull(key string) FieldError { return FieldError{key, MsgNotIDOrNull(KeyRef(key))} }

// ErrNotIDList reports that a stored list isn't a list of decimal strings.
func ErrNotIDList(key string) FieldError { return FieldError{key, MsgNotIDList(KeyRef(key))} }

// ErrNotNameList reports that a stored list isn't a list of strings.
func ErrNotNameList(key string) FieldError { return FieldError{key, MsgNotNameList(KeyRef(key))} }

// ErrListNotName reports that an entry of the list, input, isn't a name.
func ErrListNotName(key, input string) FieldError {
	return FieldError{key, MsgListNotName(KeyRef(key), Quoted(input))}
}

// ErrUndefinedGroup reports that the setting names group, which no group of the access
// settings has.
func ErrUndefinedGroup(key, group string) FieldError {
	return FieldError{key, MsgUndefinedGroup(KeyRef(key), Quoted(group))}
}

// ErrHoldsEveryone reports that a role list holds @everyone (the role whose ID is the guild's).
func ErrHoldsEveryone(key string) FieldError { return FieldError{key, MsgHoldsEveryone(KeyRef(key))} }

// ErrNotGroupID reports that input isn't a custom group's ID: [a-z0-9-], 1 to 32.
func ErrNotGroupID(key, input string) FieldError {
	return FieldError{key, MsgNotGroupID(KeyRef(key), Quoted(input))}
}

// ErrBuiltinGroup reports that a custom group takes a built-in group's ID.
func ErrBuiltinGroup(key, input string) FieldError {
	return FieldError{key, MsgBuiltinGroup(KeyRef(key), Quoted(input))}
}

// ErrNotAccessID reports that input isn't written as a capability or scope ID: [a-z0-9_.].
func ErrNotAccessID(key, input string) FieldError {
	return FieldError{key, MsgNotAccessID(KeyRef(key), Quoted(input))}
}

// ErrNameTwice reports that a list of names holds name twice.
func ErrNameTwice(key, name string) FieldError {
	return FieldError{key, MsgNameTwice(KeyRef(key), Quoted(name))}
}

// ErrBlank reports that the text is only whitespace.
func ErrBlank(key string) FieldError { return FieldError{key, MsgBlank(KeyRef(key))} }

// ErrPadded reports that the text starts or ends with whitespace.
func ErrPadded(key string) FieldError { return FieldError{key, MsgPadded(KeyRef(key))} }

// ErrControl reports that the text holds a control character other than newline or tab.
func ErrControl(key string) FieldError { return FieldError{key, MsgControl(KeyRef(key))} }

// ErrTooLong reports that the text is longer than most characters allow.
func ErrTooLong(key string, most int) FieldError {
	return FieldError{key, MsgTooLong(KeyRef(key), most)}
}

// ErrNotChoice reports that the value isn't one of choices (the enum's values).
func ErrNotChoice(key string, choices ...string) FieldError {
	return FieldError{key, MsgNotChoice(KeyRef(key), ValueRef(key, choices...))}
}

// ErrNotID reports that input isn't an ID.
func ErrNotID(key, input string) FieldError {
	return FieldError{key, MsgNotID(KeyRef(key), Quoted(input))}
}

// ErrListNotID reports that an entry of the list, input, isn't an ID.
func ErrListNotID(key, input string) FieldError {
	return FieldError{key, MsgListNotID(KeyRef(key), Quoted(input))}
}

// ErrContainsZero reports that the list holds ID 0.
func ErrContainsZero(key string) FieldError { return FieldError{key, MsgContainsZero(KeyRef(key))} }

// ErrListedTwice reports that the list holds id twice.
func ErrListedTwice(key string, id snowflake.ID) FieldError {
	return FieldError{key, MsgListedTwice(KeyRef(key), id)}
}

// ErrAboveZero reports that the value must be above 0.
func ErrAboveZero(key string) FieldError { return FieldError{key, MsgAboveZero(KeyRef(key))} }

// ErrAtLeast reports that the value must be at least the bound least.
func ErrAtLeast[N Bound](key string, least N) FieldError {
	if isDuration(least) {
		return FieldError{key, MsgAtLeastDuration(KeyRef(key), time.Duration(least))}
	}
	return FieldError{key, MsgAtLeast(KeyRef(key), int(least))}
}

// ErrBetween reports that the value must be from low to high, both included.
func ErrBetween[N Bound](key string, low, high N) FieldError {
	if isDuration(low) {
		return FieldError{key, MsgBetweenDuration(KeyRef(key), time.Duration(low), time.Duration(high))}
	}
	return FieldError{key, MsgBetween(KeyRef(key), int(low), int(high))}
}

// isDuration reports whether a bound is a duration, which has its own messages.
func isDuration[N Bound](n N) bool {
	_, ok := any(n).(time.Duration)
	return ok
}

// ErrAboveZeroWhen reports that the value must be above 0 while the other setting is value.
func ErrAboveZeroWhen(key, setting, value string) FieldError {
	return FieldError{key, MsgAboveZeroWhen(KeyRef(key), KeyRef(setting), ValueRef(setting, value))}
}

// Item is the name of item n (from 1) of the records setting key, as a FieldError about the item
// as a whole names it: "escalation_steps.2". Its first part is the setting.
func Item(key string, n int) string { return key + "." + strconv.Itoa(n) }

// ItemField is the name of field in item n (from 1) of the records setting key, as a FieldError
// about it names it: "escalation_steps.2.duration". Its first part is the setting.
func ItemField(key string, n int, field string) string { return Item(key, n) + "." + field }

// SplitItemField is Item's and ItemField's inverse (field "" for Item's): false when name names
// no item.
func SplitItemField(name string) (key string, n int, field string, ok bool) {
	parts := strings.Split(name, ".")
	if len(parts) < 2 || len(parts) > 3 || parts[0] == "" || len(parts) == 3 && parts[2] == "" {
		return "", 0, "", false
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil || n < 1 || strconv.Itoa(n) != parts[1] {
		return "", 0, "", false
	}
	if len(parts) == 3 {
		field = parts[2]
	}
	return parts[0], n, field, true
}

// SettingKey is the setting a FieldError's Field names: the key itself, or an item's or item
// field's setting (the name's first part).
func SettingKey(name string) string {
	key, _, _ := strings.Cut(name, ".")
	return key
}

// ErrNotRecords reports that a records value isn't a list of items (JSON objects), or is null in
// a change.
func ErrNotRecords(key string) FieldError { return FieldError{key, MsgNotRecords(KeyRef(key))} }

// ErrAtMostItems reports that the list holds more than most items.
func ErrAtMostItems(key string, most int) FieldError {
	return FieldError{key, MsgAtMostItems(KeyRef(key), most)}
}

// ErrNotAssignment reports that input, a word of an item's text, isn't field=value; name is the
// item (Item).
func ErrNotAssignment(name, input string) FieldError {
	return FieldError{name, MsgNotAssignment(KeyRef(name), Quoted(input))}
}

// ErrNoSuchField reports that an item names input, which isn't one of its fields; name is the
// item (Item).
func ErrNoSuchField(name, input string) FieldError {
	return FieldError{name, MsgNoSuchField(KeyRef(name), Quoted(input))}
}

// ErrSetTwice reports that an item sets its field input twice; name is the item (Item).
func ErrSetTwice(name, input string) FieldError {
	return FieldError{name, MsgSetTwice(KeyRef(name), Quoted(input))}
}

// ErrUnterminatedQuote reports that an item's text opens a quote it never closes; name is the
// item (Item).
func ErrUnterminatedQuote(name string) FieldError {
	return FieldError{name, MsgUnterminatedQuote(KeyRef(name))}
}

// ErrAfterQuote reports that input, a word of an item's text, goes on after its closing quote;
// name is the item (Item).
func ErrAfterQuote(name, input string) FieldError {
	return FieldError{name, MsgAfterQuote(KeyRef(name), Quoted(input))}
}

// ErrDoubleQuote reports that input, a word or value of an item's text, starts with a double
// quote, which the text form reserves; name is the item (Item).
func ErrDoubleQuote(name, input string) FieldError {
	return FieldError{name, MsgDoubleQuote(KeyRef(name), Quoted(input))}
}

// ErrNeedsQuotes reports that input, a word of an item's text, holds "=" after something that
// isn't a field name: a value that needs quoting; name is the item (Item).
func ErrNeedsQuotes(name, input string) FieldError {
	return FieldError{name, MsgNeedsQuotes(KeyRef(name), Quoted(input))}
}

// ErrSameKey reports that the natural key name (an ItemField) has the value it has in item n.
func ErrSameKey(name string, n int) FieldError {
	return FieldError{name, MsgSameKey(KeyRef(name), n)}
}

// ErrRequiredWhen reports that the value must be set while the other setting is value.
func ErrRequiredWhen(key, setting, value string) FieldError {
	return FieldError{key, MsgRequiredWhen(KeyRef(key), KeyRef(setting), ValueRef(setting, value))}
}

// ErrRequiredWithout reports that the value must be set while the other setting is unset: one
// of the two is needed.
func ErrRequiredWithout(key, setting string) FieldError {
	return FieldError{key, MsgRequiredWithout(KeyRef(key), KeyRef(setting))}
}

// ErrUnknownPlaceholder reports that a template names a placeholder that doesn't exist; input is
// the placeholder as written ("{name}").
func ErrUnknownPlaceholder(key, input string) FieldError {
	return FieldError{key, MsgUnknownPlaceholder(KeyRef(key), Quoted(input))}
}

// ErrUnknownSetting reports a stored key no setting of the group has, where the group reads its
// keys one by one and lists such a key as a problem (the modules group, ADR 0020 §3).
func ErrUnknownSetting(key string) FieldError { return FieldError{key, MsgUnknownSetting(KeyRef(key))} }

// ErrNotHTTPSURL reports that the value isn't an absolute https URL with a host, or holds user
// info or a fragment.
func ErrNotHTTPSURL(key string) FieldError { return FieldError{key, MsgNotHTTPSURL(KeyRef(key))} }

// ErrNotPageURL reports that a link template isn't an https URL with a host and no user info
// once filled in, or lacks placeholder ("{pkg}"), or has it in the host.
func ErrNotPageURL(key, placeholder string) FieldError {
	return FieldError{key, MsgNotPageURL(KeyRef(key), Quoted(placeholder))}
}

// ErrNotColor reports that the text isn't a color written #rrggbb.
func ErrNotColor(key string) FieldError { return FieldError{key, MsgNotColor(KeyRef(key))} }

// ErrForbiddenChar reports that the text holds input, a character the setting refuses.
func ErrForbiddenChar(key, input string) FieldError {
	return FieldError{key, MsgForbiddenChar(KeyRef(key), Quoted(input))}
}

// ErrNotLanguage reports that input, an entry of a list of language codes, isn't one.
func ErrNotLanguage(key, input string) FieldError {
	return FieldError{key, MsgNotLanguage(KeyRef(key), Quoted(input))}
}

// ErrNotGitHubRepo reports that the value isn't a GitHub repository as owner/name.
func ErrNotGitHubRepo(key string) FieldError { return FieldError{key, MsgNotGithubRepo(KeyRef(key))} }

// ErrNotIssueForm reports that the value isn't a GitHub issue form as owner/name/file.yml.
func ErrNotIssueForm(key string) FieldError { return FieldError{key, MsgNotIssueForm(KeyRef(key))} }

// ErrEmptyEntry reports that a list written as text has an empty entry.
func ErrEmptyEntry(key string) FieldError { return FieldError{key, MsgEmptyEntry(KeyRef(key))} }

// ErrEntryTooLong reports that an entry of a list written as text is over most runes.
func ErrEntryTooLong(key string, most int) FieldError {
	return FieldError{key, MsgEntryTooLong(KeyRef(key), most)}
}

// ErrEntryTwice reports that a list written as text holds input, an entry, twice.
func ErrEntryTwice(key, input string) FieldError {
	return FieldError{key, MsgEntryTwice(KeyRef(key), Quoted(input))}
}

// ErrNotLowercase reports that the text holds an upper-case letter.
func ErrNotLowercase(key string) FieldError { return FieldError{key, MsgNotLowercase(KeyRef(key))} }

// ErrLeadingChar reports that the text starts with input, a character allowed only after the
// first.
func ErrLeadingChar(key, input string) FieldError {
	return FieldError{key, MsgLeadingChar(KeyRef(key), Quoted(input))}
}
