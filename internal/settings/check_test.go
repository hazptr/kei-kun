package settings

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

func TestCheckSpec(t *testing.T) {
	t.Parallel()
	outside := 0
	add := func(f Field[sample]) func(s *Spec[sample]) {
		return func(s *Spec[sample]) { s.Fields = append(s.Fields, f) }
	}
	withDefault := func(modify func(v *sample)) func(s *Spec[sample]) {
		return func(s *Spec[sample]) {
			s.Default = func() sample {
				v := sampleDefault()
				modify(&v)
				return v
			}
		}
	}
	replace := func(key string, f Field[sample]) func(s *Spec[sample]) {
		return func(s *Spec[sample]) {
			for i := range s.Fields {
				if s.Fields[i].Info().Key == key {
					s.Fields[i] = f
				}
			}
		}
	}
	tests := []struct {
		name   string
		modify func(s *Spec[sample])
		want   string // a part of the error; "" means valid
	}{
		{"valid", func(*Spec[sample]) {}, ""},
		{"unlisted struct field", func(s *Spec[sample]) { s.Fields = s.Fields[:len(s.Fields)-1] }, "settings.sample.Inner.Limit has no field"},
		{"unlisted first field", func(s *Spec[sample]) { s.Fields = s.Fields[1:] }, "settings.sample.Shadow has no field"},
		{"duplicate keys", replace("limit", Int("count", func(s *sample) *int { return &s.Inner.Limit }, Opts{Section: "main"})), `key "count": listed twice`},
		{"one leaf, two fields", add(Int("count2", func(s *sample) *int { return &s.Count }, Opts{Section: "main"})), `keys "count" and "count2" both set Count`},
		{"accessor outside T", add(Int("ext", func(*sample) *int { return &outside }, Opts{Section: "main"})), `key "ext": accessor doesn't reach a field of settings.sample`},
		{"accessor nil", add(Int("nil", func(*sample) *int { return nil }, Opts{Section: "main"})), `key "nil": accessor returns nil`},
		{"bad key", replace("on", Bool("On", func(s *sample) *bool { return &s.On }, Opts{Section: "main"})), `key "On": want [a-z][a-z0-9_]*`},
		{"key with dash", replace("on", Bool("o-n", func(s *sample) *bool { return &s.On }, Opts{Section: "main"})), `key "o-n": want [a-z][a-z0-9_]*`},
		{"empty key", replace("on", Bool("", func(s *sample) *bool { return &s.On }, Opts{Section: "main"})), `key "": want [a-z][a-z0-9_]*`},
		{"key starting with a digit", replace("on", Bool("1on", func(s *sample) *bool { return &s.On }, Opts{Section: "main"})), `key "1on": want [a-z][a-z0-9_]*`},
		{"key section", replace("on", Bool("section", func(s *sample) *bool { return &s.On }, Opts{Section: "main"})), `key "section": reserved for message IDs`},
		{"key label is fine", replace("on", Bool("label", func(s *sample) *bool { return &s.On }, Opts{Section: "main"})), ""},
		{"silent enum", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode }, choicesAB(), Opts{Section: "main", Silent: true})), ""},
		{"silent int", replace("count", Int("count", func(s *sample) *int { return &s.Count }, Opts{Section: "main", Silent: true})), `key "count": Opts.Silent is for a bool or an enum`},
		{"unset off channel", replace("room", Channel("room", func(s *sample) *snowflake.ID { return &s.Room }, Opts{Section: "main", UnsetOff: true})), ""},
		{"unset off role", replace("role", Role("role", func(s *sample) *snowflake.ID { return &s.Role }, Opts{Section: "main", UnsetOff: true})), `key "role": UnsetOff is for a channel`},
		{"multiline placeholder string", replace("note", String("note", func(s *sample) *string { return &s.Note }, Opts{
			Section: "main", Optional: true, MaxLen: 3, Multiline: true, Placeholder: true,
		})), ""},
		{"multiline int", replace("count", Int("count", func(s *sample) *int { return &s.Count }, Opts{Section: "main", Multiline: true})), `key "count": Opts.Multiline is for a string`},
		{"words int", replace("count", Int("count", func(s *sample) *int { return &s.Count }, Opts{Section: "main", Words: true})), `key "count": Opts.Words is for a string`},
		{"placeholder duration", replace("wait", Duration("wait", func(s *sample) *time.Duration { return &s.Wait }, Opts{Section: "main", Placeholder: true})), `key "wait": Opts.Placeholder is for a string`},
		{"placeholder channel", replace("room", Channel("room", func(s *sample) *snowflake.ID { return &s.Room }, Opts{Section: "main", Placeholder: true})), `key "room": Opts.Placeholder is for a string`},
		{"bad group name", func(s *Spec[sample]) { s.Name = "my_group" }, `group name "my_group"`},
		{"group settings", func(s *Spec[sample]) { s.Name = "settings" }, `group name "settings": this package's namespace`},
		{"no module", func(s *Spec[sample]) { s.Module = "" }, `module ""`},
		{"no default", func(s *Spec[sample]) { s.Default = nil }, "no default"},
		{"default invalid", withDefault(func(v *sample) { v.Count = -1 }), "default doesn't validate: count: must not be negative"},
		{"default string blank", withDefault(func(v *sample) { v.Name = " " }), "default doesn't decode: name: is blank"},
		{"bad module characters", func(s *Spec[sample]) { s.Module = "sam ple" }, `module "sam ple"`},
		{"module with underscore", func(s *Spec[sample]) { s.Module = "sam_ple" }, `module "sam_ple"`},
		{"channels with channel types", replace("rooms", Channels("rooms", func(s *sample) *[]snowflake.ID { return &s.Rooms }, Opts{
			Section: "main", ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText, discord.ChannelTypeGuildForum},
		})), ""},
		{"optional ID is fine", replace("role", Role("role", func(s *sample) *snowflake.ID { return &s.Role }, Opts{Section: "main", Optional: true})), ""},
		{"default empty list not nil", withDefault(func(v *sample) { v.Rooms = []snowflake.ID{} }), "empty lists must be nil"},
		{"default string too long", withDefault(func(v *sample) { v.Note = "abcd" }), "default doesn't decode: note: must be at most 3 characters"},
		{"optional int", replace("count", Int("count", func(s *sample) *int { return &s.Count }, Opts{Section: "main", Optional: true})), "int can't be optional"},
		{"optional bool", replace("on", Bool("on", func(s *sample) *bool { return &s.On }, Opts{Section: "main", Optional: true})), "bool can't be optional"},
		{"optional duration", replace("wait", Duration("wait", func(s *sample) *time.Duration { return &s.Wait }, Opts{Section: "main", Optional: true})), "duration can't be optional"},
		{"literal enum", replace("mode", LiteralEnum("mode", func(s *sample) *mode { return &s.Mode }, []LiteralChoice{{"a", "A-1"}, {"pt-BR", "Português"}}, Opts{Section: "main"})), ""},
		{"literal enum blank value", replace("mode", LiteralEnum("mode", func(s *sample) *mode { return &s.Mode }, []LiteralChoice{{"a", "A"}, {" ", "B"}}, Opts{Section: "main"})), "choice: blank value"},
		{"literal enum blank label", replace("mode", LiteralEnum("mode", func(s *sample) *mode { return &s.Mode }, []LiteralChoice{{"a", "A"}, {"b", " "}}, Opts{Section: "main"})), `choice "b": blank label`},
		{"literal enum twice", replace("mode", LiteralEnum("mode", func(s *sample) *mode { return &s.Mode }, []LiteralChoice{{"a", "A"}, {"a", "B"}}, Opts{Section: "main"})), `choice "a" listed twice`},
		{"literal enum no choices", replace("mode", LiteralEnum[sample, mode]("mode", func(s *sample) *mode { return &s.Mode }, nil, Opts{Section: "main"})), "enum has no choices"},
		{"optional enum", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode }, choicesAB(), Opts{Section: "main", Optional: true})), "enum can't be optional"},
		{"MaxLen on int", replace("count", Int("count", func(s *sample) *int { return &s.Count }, Opts{Section: "main", MaxLen: 3})), "MaxLen is for strings"},
		{"negative MaxLen", replace("name", String("name", func(s *sample) *string { return &s.Name }, Opts{Section: "main", MaxLen: -1})), "MaxLen is for strings, and not negative"},
		{"channel types on a role", replace("role", Role("role", func(s *sample) *snowflake.ID { return &s.Role }, Opts{
			Section: "main", ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText},
		})), "ChannelTypes are for channels"},
		{"enum values repeated", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode },
			append(choicesAB(), Choice{Value: "a"}), Opts{Section: "main"})), `choice "a" listed twice`},
		{"enum without choices", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode }, nil, Opts{Section: "main"})), "enum has no choices"},
		{"enum with empty value", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode },
			append(choicesAB(), Choice{}), Opts{Section: "main"})), `choice "": want [a-z][a-z0-9_]*`},
		{"choice not a key part", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode },
			[]Choice{{Value: "a"}, {Value: "B"}}, Opts{Section: "main"})), `choice "B": want [a-z][a-z0-9_]*`},
		{"choice with a dash", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode },
			[]Choice{{Value: "a"}, {Value: "b-c"}}, Opts{Section: "main"})), `choice "b-c": want [a-z][a-z0-9_]*`},
		{"choice label", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode },
			[]Choice{{Value: "a"}, {Value: "label"}}, Opts{Section: "main"})), `choice "label": reserved for message IDs`},
		{"choice help", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode },
			[]Choice{{Value: "a"}, {Value: "help"}}, Opts{Section: "main"})), `choice "help": reserved for message IDs`},
		{"choice section", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode },
			[]Choice{{Value: "a"}, {Value: "section"}}, Opts{Section: "main"})), `choice "section": reserved for message IDs`},
		{"choice with a label of its own", replace("mode", Enum("mode", func(s *sample) *mode { return &s.Mode },
			[]Choice{{Value: "a"}, {Value: "b", Label: core.Literal("B")}}, Opts{Section: "main"})), `choice "b": its label is the catalog's`},
		{"default not a choice", withDefault(func(v *sample) { v.Mode = "c" }), "default doesn't decode: mode: must be one of a, b"},
		{"no section", replace("on", Bool("on", func(s *sample) *bool { return &s.On }, Opts{})), `key "on": no section`},
		{
			"split section", replace("count", Int("count", func(s *sample) *int { return &s.Count }, Opts{Section: "other"})),
			`key "wait": section "main" is split; list its fields together`,
		},
		{"blank section", replace("on", Bool("on", func(s *sample) *bool { return &s.On }, Opts{Section: "  "})), `key "on": section "  ": want [a-z][a-z0-9_]*`},
		{"no spurious split for missing sections", func(s *Spec[sample]) {
			s.Fields[1] = Bool("on", func(s *sample) *bool { return &s.On }, Opts{})
			s.Fields[3] = Duration("wait", func(s *sample) *time.Duration { return &s.Wait }, Opts{})
		}, `key "wait": no section`},
		{"section not a key part", replace("on", Bool("on", func(s *sample) *bool { return &s.On }, Opts{Section: "Main"})), `key "on": section "Main": want [a-z][a-z0-9_]*`},
		{"section with a space", replace("on", Bool("on", func(s *sample) *bool { return &s.On }, Opts{Section: " main"})), `key "on": section " main": want [a-z][a-z0-9_]*`},
		{"section label", replace("limit", Int("limit", func(s *sample) *int { return &s.Inner.Limit }, Opts{Section: "label"})), `key "limit": section "label": reserved for message IDs`},
		{"section help", replace("limit", Int("limit", func(s *sample) *int { return &s.Inner.Limit }, Opts{Section: "help"})), `key "limit": section "help": reserved for message IDs`},
		{"section section", replace("limit", Int("limit", func(s *sample) *int { return &s.Inner.Limit }, Opts{Section: "section"})), `key "limit": section "section": reserved for message IDs`},
		{"scope in a field's section", func(s *Spec[sample]) { s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "main"}} }, ""},
		{"scope in a section of its own", func(s *Spec[sample]) {
			s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "exempt"}, {Scope: "sample.quiet", Section: "exempt"}}
		}, ""},
		{"scope of another module", func(s *Spec[sample]) { s.Scopes = []ScopeRef{{Scope: "other.exempt", Section: "main"}} }, `scope "other.exempt": want one of module sample's scopes`},
		{"scope without a name", func(s *Spec[sample]) { s.Scopes = []ScopeRef{{Scope: "sample.", Section: "main"}} }, `scope "sample.": want one of module sample's scopes`},
		{"scope twice", func(s *Spec[sample]) {
			s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "main"}, {Scope: "sample.exempt", Section: "main"}}
		}, `scope "sample.exempt": listed twice`},
		{"scope section not a key part", func(s *Spec[sample]) { s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "Main"}} }, `scope "sample.exempt": section "Main": want [a-z][a-z0-9_]*`},
		{"scope after a field", func(s *Spec[sample]) {
			s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "main", After: "on", When: When{Key: "mode", Values: []string{"a"}}}}
		}, ""},
		{"scope after no field", func(s *Spec[sample]) { s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "main", After: "gone"}} }, `scope "sample.exempt": After: "gone" is no field of section "main"`},
		{"scope after another section's field", func(s *Spec[sample]) { s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "exempt", After: "on"}} }, `After: "on" is no field of section "exempt"`},
		{"scope when no field", func(s *Spec[sample]) {
			s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "main", When: When{Key: "gone"}}}
		}, `scope "sample.exempt": When: "gone" isn't listed`},
		{"scope when no choice", func(s *Spec[sample]) {
			s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "main", When: When{Key: "mode", Values: []string{"z"}}}}
		}, `scope "sample.exempt": When: value "z"`},
		{"section of its own", replace("limit", Int("limit", func(s *sample) *int { return &s.Inner.Limit }, Opts{Section: "other"})), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := sampleSpec()
			tt.modify(&s)
			err := CheckSpec(s, testEnglish(t))
			if tt.want == "" {
				if err != nil {
					t.Errorf("CheckSpec = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("CheckSpec = %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

// TestCheckSpecWhen: a field depends on one listed before it, with a choice that can hide it.
func TestCheckSpecWhen(t *testing.T) {
	t.Parallel()
	// on, count, wait, name, mode, room and rooms are listed before roles.
	roles := func(w When) Spec[sample] {
		s := sampleSpec()
		for i := range s.Fields {
			if s.Fields[i].Info().Key == "roles" {
				s.Fields[i] = Roles("roles", func(s *sample) *[]snowflake.ID { return &s.Roles }, Opts{Section: "main", When: w})
			}
		}
		return s
	}
	tests := []struct {
		name string
		when When
		want string // "" for valid
	}{
		{"bool", When{Key: "on"}, ""},
		{"string", When{Key: "name"}, ""},
		{"channel", When{Key: "room"}, ""},
		{"list", When{Key: "rooms"}, ""},
		{"enum", When{Key: "mode", Values: []string{"b"}}, ""},
		{"unknown", When{Key: "nope"}, `key "roles": Opts.When: "nope" isn't listed before it`},
		{"itself", When{Key: "roles"}, `"roles" isn't listed before it`},
		{"later", When{Key: "limit"}, `"limit" isn't listed before it`},
		{"values alone", When{Values: []string{"a"}}, `"" isn't listed before it`},
		{"int", When{Key: "count"}, `"count" is int, which is always set`},
		{"duration", When{Key: "wait"}, `"wait" is duration, which is always set`},
		{"enum without values", When{Key: "mode"}, `0 values: want some of the 2 choices of "mode"`},
		{"enum with every value", When{Key: "mode", Values: []string{"a", "b"}}, `2 values: want some of the 2 choices of "mode"`},
		{"not a choice", When{Key: "mode", Values: []string{"c"}}, `value "c": want choices of "mode", each once`},
		{"choice twice", When{Key: "mode", Values: []string{"a", "a"}}, `value "a": want choices of "mode", each once`},
		{"values on a bool", When{Key: "on", Values: []string{"true"}}, `values are for an enum, "on" is bool`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := CheckSpec(roles(tt.when), testEnglish(t))
			if tt.want == "" && err != nil {
				t.Errorf("CheckSpec = %v, want nil", err)
			}
			if tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("CheckSpec = %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

type flag bool

func (flag) Validate() error { return nil }

func TestCheckSpecNotAStruct(t *testing.T) {
	t.Parallel()
	s := Spec[flag]{
		Name: "flag", Module: "flag",
		Default: func() flag { return true },
		Fields:  []Field[flag]{Bool("on", func(f *flag) *bool { return (*bool)(f) }, Opts{Section: "main"})},
	}
	if err := CheckSpec(s, testEnglish(t)); err == nil || !strings.Contains(err.Error(), "want a struct") {
		t.Errorf("CheckSpec = %v, want a struct error", err)
	}
}

// TestCheckSpecMessages: every message of MessageIDs must be in English with a pattern that
// isn't empty or blank; one missing or empty is named, and a nil English is refused.
func TestCheckSpecMessages(t *testing.T) {
	t.Parallel()
	all := testEnglish(t)
	without := func(gone ...core.MsgID) English {
		return func(id core.MsgID) (string, bool) {
			if slices.Contains(gone, id) {
				return "", false
			}
			return all(id)
		}
	}
	with := func(patterns map[core.MsgID]string) English {
		return func(id core.MsgID) (string, bool) {
			if p, ok := patterns[id]; ok {
				return p, true
			}
			return all(id)
		}
	}
	tests := []struct {
		name    string
		english English
		want    []string // parts of the error, in order; none means valid
	}{
		{"all there", all, nil},
		{"title", without("sample.settings.title"), []string{"message sample.settings.title: not in the English catalog"}},
		{"label and choice", without("sample.settings.count.label", "sample.settings.mode.b"), []string{
			"message sample.settings.count.label: not in the English catalog",
			"message sample.settings.mode.b: not in the English catalog",
		}},
		{"help", without("sample.settings.wait.help"), []string{"message sample.settings.wait.help: not in"}},
		{"section", without("sample.settings.section.main"), []string{"message sample.settings.section.main: not in"}},
		{"empty label", with(map[core.MsgID]string{"sample.settings.count.label": ""}), []string{"message sample.settings.count.label: empty"}},
		{"blank help", with(map[core.MsgID]string{"sample.settings.wait.help": " \t"}), []string{"message sample.settings.wait.help: empty"}},
		{"empty title and choice", with(map[core.MsgID]string{"sample.settings.title": "", "sample.settings.mode.a": ""}), []string{
			"message sample.settings.title: empty", "message sample.settings.mode.a: empty",
		}},
		{"nil", nil, []string{"no English catalog"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := CheckSpec(sampleSpec(), tt.english)
			if len(tt.want) == 0 {
				if err != nil {
					t.Errorf("CheckSpec = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("CheckSpec = nil, want %q", tt.want)
			}
			rest := err.Error()
			for _, w := range tt.want {
				i := strings.Index(rest, w)
				if i < 0 {
					t.Fatalf("CheckSpec = %v, want %q (in order)", err, w)
				}
				rest = rest[i+len(w):]
			}
		})
	}
}

// TestMessageIDs: a spec's message IDs, each once, in spec order: sections once, record fields under their setting, then a scope line's
// section when no field names it.
func TestMessageIDs(t *testing.T) {
	t.Parallel()
	s := ladderSpec()
	s.Scopes = []ScopeRef{{Scope: "ladder.exempt", Section: "escalation"}, {Scope: "ladder.quiet", Section: "exempt"}}
	got := MessageIDs(s)
	want := []core.MsgID{
		"ladder.settings.title",
		"ladder.settings.section.escalation", "ladder.settings.shadow.label", "ladder.settings.shadow.help",
		"ladder.settings.steps.label", "ladder.settings.steps.help",
		"ladder.settings.steps.action.label", "ladder.settings.steps.action.help",
		"ladder.settings.steps.action.warn", "ladder.settings.steps.action.timeout", "ladder.settings.steps.action.ban",
		"ladder.settings.steps.span.label", "ladder.settings.steps.span.help",
		"ladder.settings.window.label", "ladder.settings.window.help",
		"ladder.settings.section.exempt",
	}
	if !slices.Equal(got, want) {
		t.Errorf("MessageIDs =\n%q\nwant\n%q", got, want)
	}
}

// TestPlaceholderMessage: a string with Opts.Placeholder has the message
// <group>.settings.<key>.placeholder, among MessageIDs after its help and required in English;
// Multiline is carried as it is; a field without either has neither.
func TestPlaceholderMessage(t *testing.T) {
	t.Parallel()
	s := sampleSpec()
	for i := range s.Fields {
		if s.Fields[i].Info().Key == "note" {
			s.Fields[i] = String("note", func(s *sample) *string { return &s.Note }, Opts{
				Section: "main", Optional: true, MaxLen: 3, Multiline: true, Placeholder: true,
			})
		}
	}
	ids := MessageIDs(s)
	help := slices.Index(ids, "sample.settings.note.help")
	if help < 0 || help+1 >= len(ids) || ids[help+1] != "sample.settings.note.placeholder" {
		t.Errorf("message IDs = %v, want sample.settings.note.placeholder after the note's help", ids)
	}
	for _, f := range resolved(t, s) {
		switch f.Key {
		case "note":
			if !f.Multiline || f.Placeholder.ID != "sample.settings.note.placeholder" || f.Placeholder.Pattern == "" {
				t.Errorf("note = multiline %v, placeholder %+v; want multiline and its placeholder", f.Multiline, f.Placeholder)
			}
		default:
			if f.Multiline || f.Placeholder.ID != "" {
				t.Errorf("%s = multiline %v, placeholder %+v; want neither", f.Key, f.Multiline, f.Placeholder)
			}
		}
	}
	all := testEnglish(t)
	without := func(id core.MsgID) (string, bool) {
		if id == "sample.settings.note.placeholder" {
			return "", false
		}
		return all(id)
	}
	if err := CheckSpec(s, without); err == nil || !strings.Contains(err.Error(), "message sample.settings.note.placeholder: not in the English catalog") {
		t.Errorf("CheckSpec without the placeholder = %v", err)
	}
}

// TestSearchMessage: a field with Opts.Search has the message <group>.settings.<key>.search, among
// MessageIDs after its help and required in English; the others have none.
func TestSearchMessage(t *testing.T) {
	t.Parallel()
	s := sampleSpec()
	for i := range s.Fields {
		if s.Fields[i].Info().Key == "wait" {
			s.Fields[i] = Duration("wait", func(s *sample) *time.Duration { return &s.Wait }, Opts{Section: "main", Search: true})
		}
	}
	const id = "sample.settings.wait.search"
	ids := MessageIDs(s)
	if i := slices.Index(ids, id); i < 1 || ids[i-1] != "sample.settings.wait.help" {
		t.Errorf("message IDs = %v, want %s after the help", ids, id)
	}
	for _, f := range resolved(t, s) {
		if want := f.Key == "wait"; (f.Search.ID == id) != want || (f.Search.ID == "") == want {
			t.Errorf("%s: search %+v", f.Key, f.Search)
		}
	}
	all := testEnglish(t)
	err := CheckSpec(s, func(m core.MsgID) (string, bool) {
		if m == id {
			return "", false
		}
		return all(m)
	})
	if err == nil || !strings.Contains(err.Error(), "message "+id+": not in the English catalog") {
		t.Errorf("CheckSpec without the words = %v", err)
	}
}
