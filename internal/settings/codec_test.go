package settings

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings/settingstest"
)

type mode string

// sample has one field of every kind, one nested, and a shadow toggle.
type sample struct {
	Shadow bool
	On     bool
	Count  int
	Wait   time.Duration
	Name   string
	Note   string // optional, at most 3 runes
	Mode   mode
	Room   snowflake.ID
	Rooms  []snowflake.ID
	Role   snowflake.ID
	Roles  []snowflake.ID
	Inner  struct{ Limit int }
}

// Validate: Count 99 is a plain error, 98 a FieldError for a key the spec doesn't have; On with
// the default Name is a cross-field rule naming name.
func (s sample) Validate() error {
	var errs []error
	switch {
	case s.Count < 0:
		errs = append(errs, core.ErrText("count", "must not be negative"))
	case s.Count == 99:
		errs = append(errs, errors.New("plain"))
	case s.Count == 98:
		errs = append(errs, core.ErrText("gone", "old key"))
	}
	if s.On && s.Name == "x" {
		errs = append(errs, core.ErrText("name", "must be changed when on"))
	}
	if s.Inner.Limit > 10 {
		errs = append(errs, core.ErrText("limit", "at most 10"))
	}
	return errors.Join(errs...)
}

func sampleDefault() sample {
	return sample{Shadow: true, Count: 3, Wait: 30 * time.Second, Name: "x", Mode: "a"}
}

func sampleSpec() Spec[sample] {
	return Spec[sample]{
		Name: "sample", Module: "sample",
		Default: sampleDefault,
		Fields: []Field[sample]{
			Shadow(func(s *sample) *bool { return &s.Shadow }),
			Bool("on", func(s *sample) *bool { return &s.On }, Opts{Section: "main"}),
			Int("count", func(s *sample) *int { return &s.Count }, Opts{Section: "main"}),
			Duration("wait", func(s *sample) *time.Duration { return &s.Wait }, Opts{Section: "main"}),
			String("name", func(s *sample) *string { return &s.Name }, Opts{Section: "main"}),
			String("note", func(s *sample) *string { return &s.Note }, Opts{Section: "main", Optional: true, MaxLen: 3}),
			Enum("mode", func(s *sample) *mode { return &s.Mode }, choicesAB(), Opts{Section: "main"}),
			Channel("room", func(s *sample) *snowflake.ID { return &s.Room }, Opts{
				Section: "main", ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText},
			}),
			Channels("rooms", func(s *sample) *[]snowflake.ID { return &s.Rooms }, Opts{
				Section: "main", ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText},
			}),
			Role("role", func(s *sample) *snowflake.ID { return &s.Role }, Opts{Section: "main"}),
			Roles("roles", func(s *sample) *[]snowflake.ID { return &s.Roles }, Opts{Section: "main"}),
			Int("limit", func(s *sample) *int { return &s.Inner.Limit }, Opts{Section: "main"}),
		},
	}
}

// sameProblems reports whether a and b are the same problems: field and English message.
func sameProblems(a, b []core.FieldError) bool {
	return slices.EqualFunc(a, b, func(x, y core.FieldError) bool { return x.Field() == y.Field() && x.Error() == y.Error() })
}

func choicesAB() []Choice { return []Choice{{Value: "a"}, {Value: "b"}} }

// testEnglish is the English of the package's test specs (settingstest.English), with the labels
// their keys don't spell.
func testEnglish(tb testing.TB) English {
	tb.Helper()
	return settingstest.English(tb, map[core.MsgID]string{
		"ladder.settings.steps.span.label":  "Duration",
		"ladder.settings.steps.action.warn": "Warning",
		"feeds.settings.sources.url.label":  "URL",
		"feeds.settings.sources.url.help":   "Index URL.",
		"feeds.settings.sources.link.apk":   "APK",
	})
}

// englishPrinter is the shipped catalogs' English printer, the dashboard's in English.
func englishPrinter(tb testing.TB) Printer {
	tb.Helper()
	return i18ntest.Catalog(tb).Printer()
}

// resolved is s's fields with their text from testEnglish.
func resolved[T core.Settings](tb testing.TB, s Spec[T]) []FieldInfo {
	tb.Helper()
	fields, err := Fields(s, testEnglish(tb))
	if err != nil {
		tb.Fatal(err)
	}
	return fields
}

func TestSampleSpec(t *testing.T) {
	t.Parallel()
	if err := CheckSpec(sampleSpec(), testEnglish(t)); err != nil {
		t.Fatal(err)
	}
}

// TestRoundTrip encodes a value per kind, checks the stored form, and decodes it back.
func TestRoundTrip(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		modify func(s *sample)
		key    string
		stored string
	}{
		{"bool true", func(s *sample) { s.On = true }, "on", `true`},
		{"bool false", func(s *sample) { s.On = false }, "on", `false`},
		{"shadow off", func(s *sample) { s.Shadow = false }, "shadow", `false`},
		{"int", func(s *sample) { s.Count = -42 }, "count", `-42`},
		{"duration", func(s *sample) { s.Wait = 90 * time.Minute }, "wait", `"1h30m"`},
		{"duration zero", func(s *sample) { s.Wait = 0 }, "wait", `"0"`},
		{"duration in days", func(s *sample) { s.Wait = 36 * time.Hour }, "wait", `"1d12h"`},
		{"duration in weeks", func(s *sample) { s.Wait = 14*duration.Day + time.Hour }, "wait", `"2w1h"`},
		{"duration sub-second", func(s *sample) { s.Wait = 1500 * time.Microsecond }, "wait", `"1ms500us"`},
		{"string", func(s *sample) { s.Name = `quote " and ünïcode` }, "name", `"quote \" and ünïcode"`},
		{"string with newline and tab", func(s *sample) { s.Name = "a\n\tb" }, "name", `"a\n\tb"`},
		{"optional string unset", func(s *sample) { s.Note = "" }, "note", `""`},
		{"string at max length", func(s *sample) { s.Note = "äöü" }, "note", `"äöü"`},
		{"enum", func(s *sample) { s.Mode = "b" }, "mode", `"b"`},
		{"channel", func(s *sample) { s.Room = 1234567890123456789 }, "room", `"1234567890123456789"`},
		{"channel max", func(s *sample) { s.Room = math.MaxInt64 }, "room", `"9223372036854775807"`},
		{"channel unset", func(s *sample) { s.Room = 0 }, "room", `null`},
		{"channels", func(s *sample) { s.Rooms = []snowflake.ID{1, 2} }, "rooms", `["1","2"]`},
		{"channels empty", func(s *sample) { s.Rooms = nil }, "rooms", `[]`},
		{"role", func(s *sample) { s.Role = 7 }, "role", `"7"`},
		{"role unset", func(s *sample) { s.Role = 0 }, "role", `null`},
		{"roles", func(s *sample) { s.Roles = []snowflake.ID{9, 8, 7} }, "roles", `["9","8","7"]`},
		{"nested", func(s *sample) { s.Inner.Limit = 4 }, "limit", `4`},
	}
	s := sampleSpec()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := sampleDefault()
			tt.modify(&v)
			doc, err := encode(s, v)
			if err != nil {
				t.Fatal(err)
			}
			if len(doc) != len(s.Fields) {
				t.Errorf("document has %d keys, want %d", len(doc), len(s.Fields))
			}
			if got := string(doc[tt.key]); got != tt.stored {
				t.Errorf("stored %s = %s, want %s", tt.key, got, tt.stored)
			}
			got, unknown, _, problems := decode(s, roundTripJSON(t, doc))
			if len(unknown) != 0 || len(problems) != 0 {
				t.Fatalf("unknown %v, problems %v", unknown, problems)
			}
			if !reflect.DeepEqual(got, v) {
				t.Errorf("decoded %+v, want %+v", got, v)
			}
		})
	}
}

// roundTripJSON passes doc through its JSON text, as the database does.
func roundTripJSON(tb testing.TB, doc map[string]json.RawMessage) map[string]json.RawMessage {
	tb.Helper()
	b, err := json.Marshal(doc)
	if err != nil {
		tb.Fatal(err)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(b, &out); err != nil {
		tb.Fatal(err)
	}
	return out
}

func TestDecodeOverlaysDefaults(t *testing.T) {
	t.Parallel()
	s := sampleSpec()
	tests := []struct {
		name string
		doc  string
		want func(s *sample)
	}{
		{"empty document is the defaults", `{}`, func(*sample) {}},
		{"absent keys keep defaults", `{"count": 7}`, func(s *sample) { s.Count = 7 }},
		{"ID null is unset", `{"role": null}`, func(*sample) {}},
		{"list null is unset", `{"rooms": null}`, func(*sample) {}},
		{"list empty is nil", `{"rooms": []}`, func(*sample) {}},
		{"ID set", `{"room": "3"}`, func(s *sample) { s.Room = 3 }},
		{"optional string empty", `{"note": ""}`, func(*sample) {}},
		{"duration in any Go form", `{"wait": "1m30s"}`, func(s *sample) { s.Wait = 90 * time.Second }},
		{"ID with leading zeros", `{"room": "007"}`, func(s *sample) { s.Room = 7 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, unknown, _, problems := decode(s, parseDoc(t, tt.doc))
			want := sampleDefault()
			tt.want(&want)
			if len(unknown) != 0 || len(problems) != 0 || !reflect.DeepEqual(got, want) {
				t.Errorf("decode = %+v, %v, %v; want %+v", got, unknown, problems, want)
			}
		})
	}
}

func parseDoc(tb testing.TB, s string) map[string]json.RawMessage {
	tb.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &doc); err != nil {
		tb.Fatal(err)
	}
	return doc
}

func TestDecodeErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, key, raw, msg string
	}{
		{"bool null", "on", `null`, "must be true or false"},
		{"bool as string", "on", `"true"`, "must be true or false"},
		{"int fraction", "count", `1.5`, "must be a whole number"},
		{"int written as float", "count", `5.0`, "must be a whole number"},
		{"int as string", "count", `"3"`, "must be a whole number"},
		{"int null", "count", `null`, "must be a whole number"},
		{"duration number", "wait", `30`, "must be a duration (30s, 1h30m, 7d)"},
		{"duration without unit", "wait", `"30"`, "must be a duration (30s, 1h30m, 7d)"},
		{"duration with an unknown unit", "wait", `"7y"`, "must be a duration (30s, 1h30m, 7d)"},
		{"string null", "name", `null`, "must be a string"},
		{"required string empty", "name", `""`, "must be set"},
		{"required string blank", "name", `" \t"`, "is blank"},
		{"optional string blank", "note", `"  "`, "is blank"},
		{"string with NUL", "name", `"a\u0000b"`, "contains a control character other than newline or tab"},
		{"string with escape", "name", `"\u001b[0m"`, "contains a control character other than newline or tab"},
		{"string with DEL", "note", `"a\u007f"`, "contains a control character other than newline or tab"},
		{"string with C1 control", "note", `"a\u0085"`, "contains a control character other than newline or tab"},
		{"string with leading space", "name", `" a"`, "starts or ends with whitespace"},
		{"string with trailing newline", "note", `"a\n"`, "starts or ends with whitespace"},
		{"string too long", "note", `"abcd"`, "must be at most 3 characters"},
		{"string too long in runes", "note", `"äöüß"`, "must be at most 3 characters"},
		{"enum unknown", "mode", `"c"`, "must be one of a, b"},
		{"enum empty", "mode", `""`, "must be one of a, b"},
		{"enum case", "mode", `"A"`, "must be one of a, b"},
		{"ID as number", "room", `5`, "must be an ID as a decimal string, or null"},
		{"ID zero", "room", `"0"`, `must be an ID, not "0"`},
		{"ID negative", "role", `"-1"`, `must be an ID, not "-1"`},
		{"ID overflow", "role", `"18446744073709551616"`, `must be an ID, not "18446744073709551616"`},
		{"ID above BIGINT", "role", `"9223372036854775808"`, `must be an ID, not "9223372036854775808"`},
		{"ID not a number", "role", `"<@&1>"`, `must be an ID, not "<@&1>"`},
		{"list of numbers", "rooms", `[1]`, "must be a list of IDs as decimal strings"},
		{"list with zero", "roles", `["1","0"]`, `contains "0", not an ID`},
		{"list as string", "roles", `"1,2"`, "must be a list of IDs as decimal strings"},
	}
	s := sampleSpec()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, _, _, problems := decode(s, map[string]json.RawMessage{tt.key: json.RawMessage(tt.raw)})
			if len(problems) != 1 || problems[0].Field() != tt.key || problems[0].Error() != tt.key+": "+tt.msg {
				t.Errorf("problems = %v, want %s: %s", problems, tt.key, tt.msg)
			}
			if !reflect.DeepEqual(got, sampleDefault()) {
				t.Errorf("a field that doesn't decode must keep its default: %+v", got)
			}
		})
	}
}

func TestDecodeUnknownKeys(t *testing.T) {
	t.Parallel()
	got, unknown, _, problems := decode(sampleSpec(), parseDoc(t, `{"zeta": 1, "count": 4, "mid": [], "alpha": null, "beta": "x"}`))
	if !slices.Equal(unknown, []string{"alpha", "beta", "mid", "zeta"}) || len(problems) != 0 || got.Count != 4 {
		t.Errorf("decode = %+v, unknown %v, problems %v", got, unknown, problems)
	}
}

func TestPatchKeepsOtherKeys(t *testing.T) {
	t.Parallel()
	doc := parseDoc(t, `{"count": 1, "zeta": "kept", "wait": "1s"}`)
	got := patch(doc, parseDoc(t, `{"count": 2, "role": "9"}`))
	want := parseDoc(t, `{"count": 2, "zeta": "kept", "wait": "1s", "role": "9"}`)
	if len(got) != len(want) {
		t.Fatalf("patched = %v, want %v", got, want)
	}
	for k, v := range want {
		if string(got[k]) != string(v) {
			t.Errorf("%s = %s, want %s", k, got[k], v)
		}
	}
	if string(doc["count"]) != "1" || len(doc) != 3 {
		t.Errorf("patch changed its input: %v", doc)
	}
	if got := patch(nil, parseDoc(t, `{"on": true}`)); string(got["on"]) != "true" {
		t.Errorf("patch of no document = %v", got)
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		doc  string
		want []core.FieldError
	}{
		{"valid", `{"count": 1}`, nil},
		{"field error", `{"count": -1}`, []core.FieldError{core.ErrText("count", "must not be negative")}},
		{"nested field", `{"limit": 11}`, []core.FieldError{core.ErrText("limit", "at most 10")}},
		{"two fields", `{"count": -1, "limit": 11}`, []core.FieldError{
			core.ErrText("count", "must not be negative"), core.ErrText("limit", "at most 10"),
		}},
		{"plain error is group-level", `{"count": 99}`, []core.FieldError{core.TextError("plain")}},
		{"unknown key is group-level", `{"count": 98}`, []core.FieldError{core.TextError("gone: old key")}},
		{"decode and Validate problems together", `{"count": -1, "on": 1}`, []core.FieldError{
			core.ErrText("on", "must be true or false"), core.ErrText("count", "must not be negative"),
		}},
		{"cross-field rule", `{"on": true}`, []core.FieldError{core.ErrText("name", "must be changed when on")}},
		{"Validate on a key that didn't decode is dropped", `{"on": true, "name": 5, "count": -1}`, []core.FieldError{
			core.ErrText("name", "must be a string"), core.ErrText("count", "must not be negative"),
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, problems := load(sampleSpec(), parseDoc(t, tt.doc))
			if !sameProblems(problems, tt.want) {
				t.Errorf("problems = %v, want %v", problems, tt.want)
			}
		})
	}
}

// TestLoadSubjects: every problem decoding or Validate reports names one setting both ways, its
// key and its message's subject, so each editor renders the setting it is about: the problem is
// the one its constructor builds for that key. A decode error comes from a FieldError built with
// key "" and moved with WithField.
func TestLoadSubjects(t *testing.T) {
	t.Parallel()
	doc := `{"on": 1, "count": "x", "wait": "soon", "name": 5, "mode": "c", "room": "x", "rooms": ["0", "1", "1"], "note": "toolong"}`
	_, _, _, problems := load(sampleSpec(), parseDoc(t, doc))
	if len(problems) < 7 {
		t.Fatalf("problems = %v, want one per bad value", problems)
	}
	for _, p := range problems {
		if !reflect.DeepEqual(p, p.WithField(p.Field())) {
			t.Errorf("%s: key and subject differ: %+v", p.Field(), p)
		}
	}
	want := map[string]core.FieldError{
		"on": core.ErrNotBool("on"), "count": core.ErrNotInt("count"), "wait": core.ErrNotDuration("wait"),
		"name": core.ErrNotString("name"), "mode": core.ErrNotChoice("mode", "a", "b"),
	}
	for _, p := range problems {
		if w, ok := want[p.Field()]; ok && !reflect.DeepEqual(p, w) {
			t.Errorf("%s: %+v, want %+v", p.Field(), p, w)
		}
	}
}

func TestFieldErrorsWrapped(t *testing.T) {
	t.Parallel()
	fe := core.ErrText("count", "bad")
	got := fieldErrors(sampleSpec(), sampleDefault(), errors.Join(fe, errors.Join(fe, nil)))
	if want := []core.FieldError{fe, fe}; !sameProblems(got, want) {
		t.Errorf("fieldErrors = %v, want %v", got, want)
	}
	if got := fieldErrors(sampleSpec(), sampleDefault(), nil); got != nil {
		t.Errorf("fieldErrors(nil) = %v", got)
	}
}

func TestInfo(t *testing.T) {
	t.Parallel()
	choices := choicesAB()
	f := Enum("mode", func(s *sample) *mode { return &s.Mode }, choices, Opts{Section: "s"})
	choices[0].Value = "changed"
	i := f.Info()
	i.Choices[1].Value = "changed"
	want := FieldInfo{Key: "mode", section: "s", Kind: KindEnum, Choices: choicesAB()}
	if got := f.Info(); !reflect.DeepEqual(got, want) {
		t.Errorf("Info = %+v, want %+v (and callers can't change it)", got, want)
	}
	types := []discord.ChannelType{discord.ChannelTypeGuildText}
	c := Channel("room", func(s *sample) *snowflake.ID { return &s.Room }, Opts{Section: "main", ChannelTypes: types})
	types[0] = discord.ChannelTypeGuildVoice
	ci := c.Info()
	ci.ChannelTypes[0] = discord.ChannelTypeGuildVoice
	if got := c.Info(); got.ChannelTypes[0] != discord.ChannelTypeGuildText || !got.Optional {
		t.Errorf("channel Info = %+v, want its own text-channel filter, optional", got)
	}
	sh := Shadow(func(s *sample) *bool { return &s.Shadow }).Info()
	if sh.Key != "shadow" || !sh.Shadow || sh.Kind != KindBool || sh.section != sectionMode || sh.Label.ID != "" {
		t.Errorf("Shadow info = %+v", sh)
	}
}

// TestSilentField: an Opts.Silent field's silent state is its <group>.settings.<key>.silent
// message, one of its MessageIDs; UnsetOff is in its info.
func TestSilentField(t *testing.T) {
	t.Parallel()
	s := sampleSpec()
	s.Fields[6] = Enum("mode", func(s *sample) *mode { return &s.Mode }, choicesAB(), Opts{Section: "main", Silent: true})
	s.Fields[7] = Channel("room", func(s *sample) *snowflake.ID { return &s.Room }, Opts{Section: "main", UnsetOff: true})
	fields := resolved(t, s)
	if got := fields[6].Silent.ID; got != "sample.settings.mode.silent" {
		t.Errorf("silent %q", got)
	}
	if !slices.Contains(MessageIDs(s), "sample.settings.mode.silent") {
		t.Errorf("MessageIDs lack the silent state: %q", MessageIDs(s))
	}
	if !fields[7].UnsetOff || fields[8].UnsetOff {
		t.Errorf("UnsetOff %v %v", fields[7].UnsetOff, fields[8].UnsetOff)
	}
}

// TestFields: resolved text: the title's, sections', labels', help's and choices' IDs with the
// English pattern; Shadow's from its group, its silent state its label, its section from the
// settings namespace; a scope line's section, its own or a field's.
func TestFields(t *testing.T) {
	t.Parallel()
	s := sampleSpec()
	s.Scopes = []ScopeRef{{Scope: "sample.exempt", Section: "main"}, {Scope: "sample.quiet", Section: "exempt"}}
	fields, err := Fields(s, testEnglish(t))
	if err != nil {
		t.Fatal(err)
	}
	msg := func(id core.MsgID, pattern string) core.Msg { return core.Msg{ID: id, Pattern: pattern} }
	sh, mode := fields[0], fields[6]
	scopes := resolve(s, testEnglish(t)).scopes
	checks := []struct {
		name      string
		got, want core.Msg
	}{
		{"shadow label", sh.Label, msg("sample.settings.shadow.label", "Shadow")},
		{"shadow help", sh.Help, msg("sample.settings.shadow.help", "Shadow help.")},
		{"shadow silent", sh.Silent, msg("sample.settings.shadow.label", "Shadow")},
		{"shadow section", sh.Section, msg("settings.settings.section.mode", "Silent")},
		{"mode not silent", mode.Silent, core.Msg{}},
		{"mode label", mode.Label, msg("sample.settings.mode.label", "Mode")},
		{"mode help", mode.Help, msg("sample.settings.mode.help", "Mode help.")},
		{"mode section", mode.Section, msg("sample.settings.section.main", "Main")},
		{"mode choice", mode.Choices[1].Label, msg("sample.settings.mode.b", "B")},
		{"scope in main", scopes[0].Section, msg("sample.settings.section.main", "Main")},
		{"scope of its own", scopes[1].Section, msg("sample.settings.section.exempt", "Exempt")},
	}
	for _, c := range checks {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %+v, want %+v", c.name, c.got, c.want)
		}
	}
	if scopes[0].Scope != "sample.exempt" || scopes[1].Scope != "sample.quiet" || len(scopes) != 2 {
		t.Errorf("scopes = %+v", scopes)
	}
	if _, err := Fields(s, func(core.MsgID) (string, bool) { return "", false }); err == nil {
		t.Error("Fields with an empty English: nil error")
	}
}
