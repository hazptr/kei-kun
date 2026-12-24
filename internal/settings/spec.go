// Package settings describes the guild settings groups (ADR 0004): one spec per group, a field
// list that drives encoding, decoding, text input and the dashboard form; Live, the source
// modules read the current value from; and the registry, which stores each group in
// guild_settings (with every version in guild_settings_audit) and installs what it commits.
//
// A group's stored form is a JSON object (the document): keys [a-z0-9_], IDs as decimal
// strings, durations as duration.Format writes them ("30s", "1d12h"), enums and strings
// as strings, lists as arrays, an unset ID as null. Decoding starts from the defaults and
// overlays the stored keys, so an absent key takes its default; keys no field knows are
// reported and left alone.
package settings

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// Spec describes one settings group. A field of T tagged `settings:"-"` is bootstrap
// configuration its Default sets (the bound guild, for a Validate that needs it): no field
// reaches it, it is never stored, and decoding keeps Default's value. Its text (the title, sections, labels, help and choice
// labels) is not in the spec: each is a catalog message whose ID the group's name and the keys
// derive (MessageIDs), resolved from the English catalog when the group is added (English).
type Spec[T core.Settings] struct {
	Name   string // group key, [a-z0-9-], not "settings"; its messages' namespace
	Module string // the owner's Name(); "core" for shared
	// Default returns the defaults; they must validate. Each call returns a fresh value that
	// shares no slice with an earlier one, since it becomes a snapshot.
	Default func() T
	Fields  []Field[T]
	// Scopes place the module's scopes in its form (ScopeRef); they store nothing.
	Scopes []ScopeRef
}

// ScopeRef places one of the module's scopes in its group's form (ADR 0032 §5): the list of who is
// in it, edited there. The group stores nothing of it: the access document does, saved through the
// Access page's API and by the scope's own editor.
type ScopeRef struct {
	// Scope is the group's module's scope ("<module>.<name>").
	Scope core.ScopeID
	// Section is the key of the heading the list sits under; a section no field names is a heading
	// of its own, after the fields' sections.
	Section string
	// After is the key of the section's field the list follows; "" puts it after the last one.
	After string
	// When names the setting the list depends on, as Opts.When; zero: it always counts.
	When When
}

// ScopeInfo is a ScopeRef with its heading resolved (Group.Scopes).
type ScopeInfo struct {
	Scope   core.ScopeID
	Section core.Msg
	After   string
	When    When
}

// Field is one setting of T. Built by the constructors in this package; its other methods are
// unexported.
type Field[T any] interface {
	// Info describes the field for forms and text input.
	Info() FieldInfo

	encode(v *T) (json.RawMessage, error)
	// decode sets the field from a document value; the error is a FieldError, or several
	// joined (a records field's, named by core.ItemField). dropped lists the keys of records
	// no record field knows (core.ItemField names), which the value loses.
	decode(v *T, raw json.RawMessage) (dropped []string, err error)
	// target is the pointer the accessor returns, for CheckSpec.
	target(v *T) any
}

// Opts are a field's options. Its label and help are messages: <group>.settings.<key>.label
// and .help (MessageIDs).
type Opts struct {
	// Section is the key of the field's heading within the group's form ([a-z][a-z0-9_]*, its
	// message <group>.settings.section.<key>); every field has one, and a section's fields are
	// listed together (CheckSpec).
	Section string
	// Optional lets a String be "" (unset, meaning off); a String that isn't must not be blank,
	// checked on decode before Validate. ID and list kinds are always optional (null, empty):
	// a module that needs one set says so in Validate. Other kinds can't be unset.
	Optional bool
	// MaxLen bounds String (runes), enforced on decode; 0 is no bound.
	MaxLen       int
	ChannelTypes []discord.ChannelType // picker filter
	// MaxItems bounds Records, enforced on decode: required, at most maxRecords.
	MaxItems int
	// Protected: changing it on the dashboard needs settings.protected besides the group's
	// settings capability (ADR 0018 §8); others see it read-only. For a setting staff mustn't
	// change for themselves: where logs go, what isn't logged.
	Protected bool
	// Caps are capabilities changing it on the dashboard needs too, all of them, besides the
	// group's and Protected's; others see it read-only. For a setting that hands out what the
	// capabilities allow. The CLI checks no capability.
	Caps []core.CapID
	// NaturalKey marks a required record field as its records' identity (ADR 0010 §2): at most
	// one per Records. The group's Validate keeps it unique, compared normalised; feature state
	// may be keyed by it.
	NaturalKey bool
	// StaleAsDefault, on a LiteralEnum only: a stored value that is no longer one of the
	// choices (data that dropped it, or a rollback) is stale. The running bot reads it as the
	// default, Register logs it and the group stays valid; the document keeps it until a write
	// sets the field, and a write or Check that sets it to a value outside the choices is
	// refused as for any enum.
	StaleAsDefault bool
	// Silent, on a Bool or an Enum: the field is an inner switch that can keep a feature of its
	// running module silent (ADR 0020 §1), named in the module's core.Health.Silent by its
	// "<group>.<key>". Its message <group>.settings.<key>.silent is the state that does
	// ("Issue hints: Shadow").
	Silent bool
	// UnsetOff, on a Channel: unset turns the feature off, so forms show it as Off.
	UnsetOff bool
	// Multiline, on a String: the text may run over several lines, so forms give it a text
	// area and trim the value they send (a trailing newline isn't padding to refuse).
	Multiline bool
	// Words, on a String: the value is words separated by white space, kept with one space
	// between them and each word once, the first of its repeats.
	Words bool
	// Placeholder, on a String: the field has the message <group>.settings.<key>.placeholder,
	// shown in the empty input (what an empty value stands for).
	Placeholder bool
	// Search: the field has the message <group>.settings.<key>.search, the other words people use
	// for it, separated by commas: the dashboard's search finds it by them.
	Search bool
	// When names the setting this one depends on; zero: it always counts.
	When When
}

// When is the choice of another setting a field counts with: the form shows the field only then,
// or while it holds an unsaved change or a problem. The other one is listed first, in the same
// group (of a record field: the same record), and may depend on one itself: a field whose setting
// doesn't count doesn't either. It is about the form alone: the value is stored, validated and
// written either way, and what reads it asks the other setting itself.
type When struct {
	// Key is the other setting's.
	Key string
	// Values are the choices of an Enum; empty for another kind: any value (a Bool on, an ID set, a
	// list or text not empty).
	Values []string
}

// Kind is a field's value type.
type Kind string

// The kinds. A new kind is a new constructor; nothing else changes.
const (
	KindBool     Kind = "bool"
	KindInt      Kind = "int"
	KindDuration Kind = "duration"
	KindString   Kind = "string"
	KindEnum     Kind = "enum"
	KindChannel  Kind = "channel"
	KindChannels Kind = "channels"
	KindRole     Kind = "role"
	KindRoles    Kind = "roles"
	KindNames    Kind = "names"
	KindRecords  Kind = "records"
)

// FieldInfo describes a field. Label, Help, Section and the choices' labels are the catalog's
// messages once resolved (Group.Fields, Fields); a bare Field.Info has them zero, fit only for
// keys, kinds and options.
type FieldInfo struct {
	Key                  string
	Label, Help, Section core.Msg // Section: zero for a record field
	Kind                 Kind
	Choices              []Choice // an enum's values
	Optional             bool     // may be unset: always for IDs and lists
	MaxLen               int
	ChannelTypes         []discord.ChannelType
	// Silent is the switch's state that keeps a feature of its running module silent, as Health
	// and the dashboard name it ("Issue hints: Shadow"); zero for a field that
	// isn't an inner switch (Opts.Silent).
	Silent    core.Msg
	UnsetOff  bool // Opts.UnsetOff: unset is Off
	Multiline bool // Opts.Multiline: a text area
	// Placeholder is the text the empty input shows (Opts.Placeholder); zero for none.
	Placeholder core.Msg
	// Search holds other words for the field (Opts.Search); zero for none.
	Search     core.Msg
	Protected  bool         // Opts.Protected
	Caps       []core.CapID // Opts.Caps
	Items      []FieldInfo  // Records: the record's fields, in order
	MaxItems   int          // Records: the most records the value holds
	NaturalKey bool         // a record field: its records' identity
	When       When         // Opts.When

	section string // Opts.Section, the section's key
	silent  bool   // Opts.Silent
	// literal: a LiteralEnum, whose choices carry their labels and derive no message ID.
	literal bool
	// staleAsDefault: Opts.StaleAsDefault.
	staleAsDefault bool
	// placeholder: Opts.Placeholder.
	placeholder bool
	// search: Opts.Search.
	search bool
	// words: Opts.Words.
	words bool
}

// clone is i with its own slices, so a caller can't change the field's description.
func (i FieldInfo) clone() FieldInfo {
	i.Choices = slices.Clone(i.Choices)
	i.ChannelTypes = slices.Clone(i.ChannelTypes)
	i.When.Values = slices.Clone(i.When.Values)
	i.Caps = slices.Clone(i.Caps)
	if i.Items != nil {
		items := make([]FieldInfo, len(i.Items))
		for n := range i.Items {
			items[n] = i.Items[n].clone()
		}
		i.Items = items
	}
	return i
}

// Bool is a true/false setting.
func Bool[T any](key string, f func(*T) *bool, o Opts) Field[T] {
	return newField(key, KindBool, f, o, codec[bool]{encodeJSON[bool], decodeBool})
}

// Int is a whole-number setting.
func Int[T any](key string, f func(*T) *int, o Opts) Field[T] {
	return newField(key, KindInt, f, o, codec[int]{encodeJSON[int], decodeInt})
}

// Duration is a duration setting, stored as duration.Format's text ("1h30m", "1w");
// Go's form ("1h30m0s") decodes too.
func Duration[T any](key string, f func(*T) *time.Duration, o Opts) Field[T] {
	return newField(key, KindDuration, f, o, codec[time.Duration]{encodeDuration, decodeDuration})
}

// String is a text setting, at most o.MaxLen runes when that is set.
func String[T any](key string, f func(*T) *string, o Opts) Field[T] {
	return newField(key, KindString, f, o, codec[string]{encodeJSON[string], decodeString})
}

// Choice is one value of an enum and its label in forms. A spec gives only Value: the label is
// the message <group>.settings.<key>.<value>, set when the spec is resolved.
type Choice struct {
	Value string
	Label core.Msg
}

// Enum is a setting that takes one of the choices' values.
func Enum[T any, E ~string](key string, f func(*T) *E, choices []Choice, o Opts) Field[T] {
	fd := newField(key, KindEnum, f, o, codec[E]{encodeEnum[E], decodeEnum[E]})
	fd.info.Choices = slices.Clone(choices)
	return fd
}

// LiteralChoice is a choice of a LiteralEnum: its value and its label, shown as written in
// every locale (a language's own name for itself, "Deutsch").
type LiteralChoice struct {
	Value, Label string
}

// LiteralEnum is an enum whose choices come from data rather than code, so their values need
// not be key parts ("pt-BR") and their labels are core.Literals, the same in every locale, not
// catalog messages: no message ID is derived from a choice (MessageIDs lists only the field's
// label and help). A top-level field only.
func LiteralEnum[T any, E ~string](key string, f func(*T) *E, choices []LiteralChoice, o Opts) Field[T] {
	fd := newField(key, KindEnum, f, o, codec[E]{encodeEnum[E], decodeEnum[E]})
	fd.info.Choices = make([]Choice, len(choices))
	for i, c := range choices {
		fd.info.Choices[i] = Choice{Value: c.Value, Label: core.Literal(c.Label)}
	}
	fd.info.literal = true
	return fd
}

// Channel is one channel ID; 0 is unset (null).
func Channel[T any](key string, f func(*T) *snowflake.ID, o Opts) Field[T] {
	return newField(key, KindChannel, f, nullable(o), codec[snowflake.ID]{encodeID, decodeID})
}

// Channels is a list of channel IDs; empty is unset.
func Channels[T any](key string, f func(*T) *[]snowflake.ID, o Opts) Field[T] {
	return newField(key, KindChannels, f, nullable(o), codec[[]snowflake.ID]{encodeIDs, decodeIDs})
}

// Role is one role ID; 0 is unset (null).
func Role[T any](key string, f func(*T) *snowflake.ID, o Opts) Field[T] {
	return newField(key, KindRole, f, nullable(o), codec[snowflake.ID]{encodeID, decodeID})
}

// Roles is a list of role IDs; empty is unset.
func Roles[T any](key string, f func(*T) *[]snowflake.ID, o Opts) Field[T] {
	return newField(key, KindRoles, f, nullable(o), codec[[]snowflake.ID]{encodeIDs, decodeIDs})
}

// NameList is a list of names, each [a-z0-9_.-], 1 to maxName characters (group IDs, ADR 0018); empty
// is unset.
func NameList[T any](key string, f func(*T) *[]string, o Opts) Field[T] {
	return newField(key, KindNames, f, nullable(o), codec[[]string]{encodeNames, decodeNames})
}

// nullable marks an ID or list field optional, as those always are.
func nullable(o Opts) Opts {
	o.Optional = true
	return o
}

// codec converts one kind between its Go value and its document value.
type codec[V any] struct {
	encode func(v V) (json.RawMessage, error)
	decode func(info FieldInfo, raw json.RawMessage) (V, error)
}

type field[T, V any] struct {
	info  FieldInfo
	ptr   func(*T) *V
	codec codec[V]
}

func newField[T, V any](key string, kind Kind, ptr func(*T) *V, o Opts, c codec[V]) field[T, V] {
	return field[T, V]{
		info: FieldInfo{
			Key:          key,
			section:      o.Section,
			Kind:         kind,
			Optional:     o.Optional,
			MaxLen:       o.MaxLen,
			ChannelTypes: slices.Clone(o.ChannelTypes),
			MaxItems:     o.MaxItems,
			Protected:    o.Protected,
			Caps:         slices.Clone(o.Caps),
			NaturalKey:   o.NaturalKey,
			UnsetOff:     o.UnsetOff,
			Multiline:    o.Multiline,
			When:         When{Key: o.When.Key, Values: slices.Clone(o.When.Values)},

			silent:         o.Silent,
			staleAsDefault: o.StaleAsDefault,
			placeholder:    o.Placeholder,
			search:         o.Search,
			words:          o.Words,
		},
		ptr:   ptr,
		codec: c,
	}
}

func (f field[T, V]) Info() FieldInfo { return f.info.clone() }

func (f field[T, V]) encode(v *T) (json.RawMessage, error) { return f.codec.encode(*f.ptr(v)) }

func (f field[T, V]) decode(v *T, raw json.RawMessage) ([]string, error) {
	x, err := f.codec.decode(f.info, raw)
	if err != nil {
		return nil, err
	}
	*f.ptr(v) = x
	return nil, nil
}

func (f field[T, V]) target(v *T) any { return f.ptr(v) }
