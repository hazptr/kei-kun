package core

import (
	"strconv"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/msgfmt"
)

// MsgID identifies a catalog message: "<namespace>.<key>" (ADR 0007 §5). IDs are stable: the
// translations are keyed by them, so a changed meaning gets a new ID, while the English text
// may be reworded.
type MsgID string

// Msg is user-facing text (ADR 0007 §3): a message ID, its named arguments and its English
// pattern, the text when no catalog has the ID. Generated accessors build it (cmd/i18ngen, one
// messages_gen.go per package owning a catalog namespace), or Literal; a printer renders it in
// a locale, English renders it in English.
type Msg struct {
	ID      MsgID // "<namespace>.<key>"; "" for Literal
	Args    []Arg // read-only once built: copies of a Msg share them
	Pattern string
}

// Arg is one named argument of a message. Value is one of: a string (shown as it is: text from
// outside the catalog, user content, a mention, Discord timestamp markup, an ID), an integer or
// float (a number), a snowflake.ID (a setting's role or channel), a time.Duration, a Size, a
// Ref (another setting, or values of one), a Quoted (text from input), or a Msg (rendered in the
// same locale).
type Arg struct {
	Name  string
	Value any
}

// Literal is the message whose text is s in every locale, with no ID, arguments or ICU syntax:
// text from outside the catalog, such as a name.
func Literal(s string) Msg { return Msg{Pattern: s} }

// English is m in English, the text of the CLI, the logs and every fallback: its pattern
// rendered by msgfmt in English. A number renders as its placeholder says (plain decimal in
// "{n}", grouped in "{n, number}" and "#"), a Quoted in Go quotes (Quoted.Escaped), a duration
// as duration.Format writes it whatever its placeholder's format (the CLI's and the logs' value
// syntax), a Size as Size.English writes it, a Ref by key or values (joined by core.list), a
// nested Msg as its English, anything else as fmt prints it. A Literal is its text as it is; a
// pattern that doesn't parse renders as it is written, an empty one as the ID. A placeholder
// without an argument shows as "{name}". Never fails.
func (m Msg) English() string {
	if m.ID == "" {
		return m.Pattern
	}
	if m.Pattern == "" {
		return string(m.ID)
	}
	parsed, err := msgfmt.Parse(m.Pattern)
	if err != nil {
		return m.Pattern
	}
	args := make([]msgfmt.Arg, len(m.Args))
	for i, a := range m.Args {
		args[i] = msgfmt.Arg{Name: a.Name, Value: englishArg(a.Value)}
	}
	return msgfmt.FormatEnglish(parsed, args)
}

// englishArg is a value as English renders it: what msgfmt doesn't render itself as text.
func englishArg(v any) any {
	switch v := v.(type) {
	case Quoted:
		return `"` + v.Escaped() + `"`
	case time.Duration:
		return duration.Format(v)
	case Size:
		return v.English()
	case Ref:
		return v.Msg(nil).English()
	case Msg:
		return v.English()
	default:
		return v
	}
}

// Quoted is an argument holding text from input, shown quoted.
type Quoted string

// Escaped is the text escaped as strconv.Quote escapes it, without the outer quotes: what goes
// between the quote marks in English and every locale (common.quoted).
func (q Quoted) Escaped() string {
	s := strconv.Quote(string(q))
	return s[1 : len(s)-1]
}

// Ref is an argument naming a setting of the same group (KeyRef) or values of one (ValueRef),
// so each editor names it its own way: the CLI by key and values, the dashboard by label and
// choice labels.
type Ref struct {
	Key    string
	Values []string // none: the setting itself
}

// KeyRef names the setting key.
func KeyRef(key string) Ref { return Ref{Key: key} }

// ValueRef names values of the setting key: one, or a list ("one of {choices}").
func ValueRef(key string, values ...string) Ref { return Ref{Key: key, Values: values} }

// String is the key, or the values joined with ", ", as English names them.
func (r Ref) String() string { return r.Msg(nil).English() }

// Namer names, for an editor, a setting (value "") or one value of the setting key: a choice,
// or a role or channel ID of it in decimal. False keeps the key or value as it is written. The
// name is a message, so an editor can name in a locale (a label from the catalog) or give text
// as it is (Literal).
type Namer func(key, value string) (Msg, bool)

// Msg is r named by name (nil: by key and values as written): the setting, or its values, more
// than one joined by core.list.
func (r Ref) Msg(name Namer) Msg {
	if len(r.Values) == 0 {
		return named(name, r.Key, "", r.Key)
	}
	m := named(name, r.Key, r.Values[len(r.Values)-1], r.Values[len(r.Values)-1])
	for i := len(r.Values) - 2; i >= 0; i-- {
		m = MsgList(named(name, r.Key, r.Values[i], r.Values[i]), m)
	}
	return m
}

// named is name(key, value), or written as it is when name is nil or has no name for it.
func named(name Namer, key, value, written string) Msg {
	if name != nil {
		if m, ok := name(key, value); ok {
			return m
		}
	}
	return Literal(written)
}

// noSubject stands for the subject of a field error about no setting while it renders: it is
// removed with the colon or space beside it, so the text has no double space wherever a locale puts it.
const noSubject = "﷐"

// dropSubject removes noSubject, the colon after it and one space beside it from text.
func dropSubject(text string) string {
	for _, s := range []string{noSubject + ": ", noSubject + " : ", " " + noSubject + " ", noSubject + " ", " " + noSubject} {
		text = strings.ReplaceAll(text, s, strings.Repeat(" ", strings.Count(s, " ")-1))
	}
	return strings.ReplaceAll(text, noSubject, "")
}
