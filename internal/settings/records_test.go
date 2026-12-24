package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/testdb"
)

type stepAction string

// step is a record of the ladder test group.
type step struct {
	Action stepAction
	Span   time.Duration
}

// ladder has a records field between two plain ones.
type ladder struct {
	Shadow bool
	Steps  []step
	Window time.Duration
}

// Validate: a timeout step needs a span (by item field); window at least 1h; with a window
// under 2h at most one step (a rule about steps as a whole) and the first step's span above 0
// (by item field). The default steps break both short-window rules, so a short window with
// steps that don't decode makes Validate report on steps the decode problem suppresses.
func (l ladder) Validate() error {
	var errs []error
	for n, s := range l.Steps {
		if s.Action == "timeout" && s.Span <= 0 {
			errs = append(errs, core.ErrAboveZero(core.ItemField("steps", n+1, "span")))
		}
	}
	if l.Window < time.Hour {
		errs = append(errs, core.ErrAtLeast("window", time.Hour))
	}
	if l.Window < 2*time.Hour && len(l.Steps) > 1 {
		errs = append(errs, core.ErrText("steps", "too many for the window"))
	}
	if l.Window < 2*time.Hour && len(l.Steps) > 0 && l.Steps[0].Span <= 0 {
		errs = append(errs, core.ErrAboveZero(core.ItemField("steps", 1, "span")))
	}
	return errors.Join(errs...)
}

func ladderDefault() ladder {
	return ladder{Shadow: true, Steps: []step{{Action: "warn"}, {Action: "timeout", Span: 10 * time.Minute}}, Window: 24 * time.Hour}
}

func stepFields() []Field[step] {
	return []Field[step]{
		Enum("action", func(s *step) *stepAction { return &s.Action },
			[]Choice{{Value: "warn"}, {Value: "timeout"}, {Value: "ban"}},
			Opts{}),
		Duration("span", func(s *step) *time.Duration { return &s.Span }, Opts{}),
	}
}

func ladderSpec() Spec[ladder] {
	return Spec[ladder]{
		Name: "ladder", Module: "ladder",
		Default: ladderDefault,
		Fields: []Field[ladder]{
			Bool("shadow", func(l *ladder) *bool { return &l.Shadow }, Opts{Section: "escalation"}),
			Records("steps", func(l *ladder) *[]step { return &l.Steps }, stepFields(),
				Opts{Section: "escalation", MaxItems: 3}),
			Duration("window", func(l *ladder) *time.Duration { return &l.Window }, Opts{Section: "escalation"}),
		},
	}
}

func stepsInfo() FieldInfo { return ladderSpec().Fields[1].Info() }

func TestLadderSpec(t *testing.T) {
	t.Parallel()
	if err := CheckSpec(ladderSpec(), testEnglish(t)); err != nil {
		t.Fatal(err)
	}
}

// TestRecordsInfo: the kind, the record's fields and the bound are described, in copies.
func TestRecordsInfo(t *testing.T) {
	t.Parallel()
	f := ladderSpec().Fields[1]
	i := f.Info()
	if i.Kind != KindRecords || i.MaxItems != 3 || !i.Optional || len(i.Items) != 2 ||
		i.Items[0].Key != "action" || i.Items[0].Kind != KindEnum || len(i.Items[0].Choices) != 3 ||
		i.Items[1].Key != "span" || i.Items[1].Kind != KindDuration {
		t.Fatalf("Info = %+v", i)
	}
	if r := resolved(t, ladderSpec())[1]; r.Items[1].Label.English() != "Duration" || r.Items[0].Choices[0].Label.English() != "Warning" {
		t.Errorf("resolved items = %+v", r.Items)
	}
	i.Items[0].Choices[0].Value = "changed"
	i.Items[1].Key = "changed"
	if j := f.Info(); j.Items[0].Choices[0].Value != "warn" || j.Items[1].Key != "span" {
		t.Errorf("Info shares its slices: %+v", j.Items)
	}
}

// TestRecordsRoundTrip: values encode to canonical objects with every record field and decode
// back; null and [] decode as nil.
func TestRecordsRoundTrip(t *testing.T) {
	t.Parallel()
	s := ladderSpec()
	tests := []struct {
		name   string
		steps  []step
		stored string
	}{
		{"default", ladderDefault().Steps, `[{"action":"warn","span":"0"},{"action":"timeout","span":"10m"}]`},
		{
			"three",
			[]step{{"warn", 0}, {"timeout", 36 * time.Hour}, {"ban", 0}},
			`[{"action":"warn","span":"0"},{"action":"timeout","span":"1d12h"},{"action":"ban","span":"0"}]`,
		},
		{"none", nil, `[]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := ladderDefault()
			v.Steps = tt.steps
			doc, err := encode(s, v)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(doc["steps"]); got != tt.stored {
				t.Errorf("stored %s, want %s", got, tt.stored)
			}
			got, unknown, _, problems := decode(s, roundTripJSON(t, doc))
			if len(unknown) != 0 || len(problems) != 0 || !reflect.DeepEqual(got, v) {
				t.Errorf("decode = %+v, %v, %v; want %+v", got, unknown, problems, v)
			}
		})
	}
	for _, raw := range []string{`null`, `[]`} {
		got, _, _, problems := decode(s, parseDoc(t, `{"steps": `+raw+`}`))
		if len(problems) != 0 || got.Steps != nil {
			t.Errorf("%s decodes as %#v, %v; want nil", raw, got.Steps, problems)
		}
	}
	// A record decodes from the zero value: a missing span is 0; other forms are canonical.
	got, _, _, problems := decode(s, parseDoc(t, `{"steps": [{"action": "warn"}, {"span": "60m", "action": "timeout"}]}`))
	if len(problems) != 0 || !reflect.DeepEqual(got.Steps, []step{{"warn", 0}, {"timeout", time.Hour}}) {
		t.Errorf("decode = %+v, %v", got.Steps, problems)
	}
}

// TestRecordsDecodeErrors: the value as a whole by key, a record field by core.ItemField; every
// record's problems are reported; the field keeps its default.
func TestRecordsDecodeErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, raw string
		want      []string // Error() of each problem
	}{
		{"object", `{"action": "warn"}`, []string{"steps: must be a list of items"}},
		{"string", `"warn"`, []string{"steps: must be a list of items"}},
		{"not objects", `["warn"]`, []string{"steps: must be a list of items"}},
		{"null record", `[{"action": "warn"}, null]`, []string{"steps: must be a list of items"}},
		{"too many", `[{"action":"warn"},{"action":"warn"},{"action":"warn"},{"action":"warn"}]`, []string{"steps: must have at most 3 items"}},
		{"step 2 duration", `[{"action":"warn"},{"action":"timeout","span":"x"}]`, []string{
			"steps.2.span: must be a duration (30s, 1h30m, 7d)",
		}},
		{"missing action", `[{"span":"1m"}]`, []string{"steps.1.action: must be one of warn, timeout, ban"}},
		{"several", `[{"action":"kick"},{"action":"warn","span":5},{"action":null}]`, []string{
			"steps.1.action: must be one of warn, timeout, ban",
			"steps.2.span: must be a duration (30s, 1h30m, 7d)",
			"steps.3.action: must be a string",
		}},
		{"key twice", `[{"action":"warn"},{"action":"warn","span":"1m","span":"2m"}]`, []string{`steps.2: sets "span" twice`}},
	}
	s := ladderSpec()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, _, _, problems := decode(s, parseDoc(t, `{"steps": `+tt.raw+`}`))
			msgs := make([]string, len(problems))
			for i, p := range problems {
				msgs[i] = p.Error()
			}
			if !slices.Equal(msgs, tt.want) {
				t.Errorf("problems = %q, want %q", msgs, tt.want)
			}
			if !reflect.DeepEqual(got, ladderDefault()) {
				t.Errorf("a value that doesn't decode must keep its default: %+v", got)
			}
		})
	}
}

// TestRecordsUnknownKeys: keys no item field knows are dropped, named by core.ItemField, apart
// from the document's own unknown keys.
func TestRecordsUnknownKeys(t *testing.T) {
	t.Parallel()
	s := ladderSpec()
	doc := parseDoc(t, `{"zeta": 1, "steps": [{"action":"warn","note":"x"},{"action":"ban","b":1,"a":2}]}`)
	got, unknown, dropped, problems := decode(s, doc)
	if len(problems) != 0 || !slices.Equal(unknown, []string{"zeta"}) || len(got.Steps) != 2 ||
		!slices.Equal(dropped, []string{"steps.1.note", "steps.2.a", "steps.2.b"}) {
		t.Fatalf("decode = %+v, unknown %v, dropped %v, problems %v", got, unknown, dropped, problems)
	}
	enc, err := encode(s, got)
	if err != nil {
		t.Fatal(err)
	}
	if string(enc["steps"]) != `[{"action":"warn","span":"0"},{"action":"ban","span":"0"}]` {
		t.Errorf("encoded again: %s", enc["steps"])
	}
}

// TestRecordsSuppression: a decode problem in step 2 keeps its name and suppresses Validate's
// problems about steps, whole or by record field; others stay.
func TestRecordsSuppression(t *testing.T) {
	t.Parallel()
	s := ladderSpec()
	tests := []struct {
		name, doc string
		want      []string
	}{
		{
			"validate alone",
			`{"window": "1h", "steps": [{"action":"warn"},{"action":"timeout"}]}`,
			[]string{"steps.2.span: must be above 0", "steps: too many for the window", "steps.1.span: must be above 0"},
		},
		{
			"the default steps break the short-window rules",
			`{"window": "1h"}`,
			[]string{"steps: too many for the window", "steps.1.span: must be above 0"},
		},
		{
			"step 2 doesn't decode",
			`{"window": "1h", "steps": [{"action":"warn"},{"action":"timeout","span":"x"}]}`,
			[]string{"steps.2.span: must be a duration (30s, 1h30m, 7d)"},
		},
		{
			"others stay",
			`{"window": "30m", "steps": [{"action":"nope"}]}`,
			[]string{"steps.1.action: must be one of warn, timeout, ban", "window: must be at least 1h"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, problems := load(s, parseDoc(t, tt.doc))
			msgs := make([]string, len(problems))
			for i, p := range problems {
				msgs[i] = p.Error()
			}
			if !slices.Equal(msgs, tt.want) {
				t.Errorf("problems = %q, want %q", msgs, tt.want)
			}
		})
	}
}

// TestRecordsValidateNames: Validate may name an item or an item's field; a field the items
// don't have, an item past the value's last one, or an item of another kind is about the group.
func TestRecordsValidateNames(t *testing.T) {
	t.Parallel()
	s := ladderSpec()
	err := errors.Join(
		core.ErrAboveZero(core.ItemField("steps", 2, "span")),
		core.ErrSetTwice(core.Item("steps", 1), "span"),
		core.ErrAboveZero(core.ItemField("steps", 2, "nope")),
		core.ErrAboveZero(core.ItemField("steps", 3, "span")),
		core.ErrAboveZero(core.ItemField("window", 1, "span")),
	)
	got := fieldErrors(s, ladderDefault(), err)
	fields := make([]string, len(got))
	for i, p := range got {
		fields[i] = p.Field()
	}
	if want := []string{"steps.2.span", "steps.1", "", "", ""}; !slices.Equal(fields, want) {
		t.Errorf("fieldErrors fields = %q, want %q", fields, want)
	}
}

func TestRecordsParseText(t *testing.T) {
	t.Parallel()
	f := stepsInfo()
	tests := []struct {
		in, want string
	}{
		{"warn span=0; timeout span=10m; ban", `[{"action":"warn","span":"0"},{"action":"timeout","span":"10m"},{"action":"ban","span":"0"}]`},
		{"  warn ;timeout  span=60m;; ", `[{"action":"warn","span":"0"},{"action":"timeout","span":"1h"}]`},
		{"span=1h action=timeout", `[{"action":"timeout","span":"1h"}]`},
		{"action=warn", `[{"action":"warn","span":"0"}]`},
		{"", `[]`},
		{" ; ", `[]`},
	}
	for _, tt := range tests {
		got, err := ParseText(f, tt.in)
		if err != nil || string(got) != tt.want {
			t.Errorf("ParseText(%q) = %s, %v; want %s", tt.in, got, err, tt.want)
		}
	}
	bad := []struct {
		in, field, msg string
	}{
		{"kick", "steps.1.action", "must be one of warn, timeout, ban"},
		{"warn; timeout span=x", "steps.2.span", "must be a duration (30s, 1h30m, 7d)"},
		{"warn 10m", "steps.1", `contains "10m", not field=value`},
		{"warn =10m", "steps.1", `contains "=10m", not field=value`},
		{"warn; =ban", "steps.2", `contains "=ban", not field=value`},
		{"warn note=x", "steps.1", `has no field "note"`},
		{"warn; warn action=ban", "steps.2", `sets "action" twice`},
		{"span=1m", "steps.1.action", "must be one of warn, timeout, ban"},
		{"warn; warn; warn; warn", "steps", "must have at most 3 items"},
		{"warn span==1m", "steps.1.span", "must be a duration (30s, 1h30m, 7d)"},
	}
	for _, tt := range bad {
		_, err := ParseText(f, tt.in)
		var fe core.FieldError
		if !errors.As(err, &fe) || fe.Field() != tt.field || fe.Error() != tt.field+": "+tt.msg {
			t.Errorf("ParseText(%q) = %v, want %s: %s", tt.in, err, tt.field, tt.msg)
		}
	}
}

// TestRecordsFormatText: every record field in order, the first bare; text round-trips.
func TestRecordsFormatText(t *testing.T) {
	t.Parallel()
	f := stepsInfo()
	tests := []struct {
		raw, want string
	}{
		{
			`[{"action":"warn","span":"0"},{"span":"240m","action":"timeout"},{"action":"timeout","span":"24h0m0s"}]`,
			"warn span=0; timeout span=4h; timeout span=1d",
		},
		{`[{"action":"ban"}]`, "ban span=0"},
		{`[{"action":"ban","extra":true}]`, "ban span=0"},
		{`[]`, ""},
		{`null`, ""},
	}
	for _, tt := range tests {
		got, err := FormatText(f, json.RawMessage(tt.raw))
		if err != nil || got != tt.want {
			t.Errorf("FormatText(%s) = %q, %v; want %q", tt.raw, got, err, tt.want)
			continue
		}
		raw, err := ParseText(f, got)
		if err != nil || !SameValue(f, raw, json.RawMessage(tt.raw)) {
			t.Errorf("ParseText(%q) = %s, %v; want the value of %s", got, raw, err, tt.raw)
		}
		again, err := FormatText(f, raw)
		if err != nil || again != got {
			t.Errorf("FormatText again = %q, %v; want %q", again, err, got)
		}
	}
	_, err := FormatText(f, json.RawMessage(`[{"action":"warn"},{"action":"x"}]`))
	var fe core.FieldError
	if !errors.As(err, &fe) || fe.Field() != "steps.2.action" {
		t.Errorf("FormatText of a bad record = %v, want a problem with steps.2.action", err)
	}
}

// TestRecordsSameValue: records compare decoded, in order.
func TestRecordsSameValue(t *testing.T) {
	t.Parallel()
	f := stepsInfo()
	same := [][2]string{
		{`[{"action":"timeout","span":"60m"}]`, `[{"span":"1h","action":"timeout"}]`},
		{`[{"action":"warn"}]`, `[{"action":"warn","span":"0"}]`},
		{`[{"action":"warn","note":1}]`, `[{"action":"warn","span":"0"}]`},
		{`null`, `[]`},
	}
	for _, p := range same {
		if !SameValue(f, json.RawMessage(p[0]), json.RawMessage(p[1])) {
			t.Errorf("%s and %s differ", p[0], p[1])
		}
	}
	differ := [][2]string{
		{`[{"action":"warn"},{"action":"ban"}]`, `[{"action":"ban"},{"action":"warn"}]`},
		{`[{"action":"warn"}]`, `[{"action":"warn"},{"action":"warn"}]`},
		{`[{"action":"timeout","span":"1h"}]`, `[{"action":"timeout","span":"2h"}]`},
		{`[{"action":"x"}]`, `[{"action":"y"}]`},
	}
	for _, p := range differ {
		if SameValue(f, json.RawMessage(p[0]), json.RawMessage(p[1])) {
			t.Errorf("%s and %s are the same", p[0], p[1])
		}
	}
}

// TestRecordsFormMessage: an item is named by the setting's label and its position, an item's
// field with the field's label too; an enum's values by their labels.
func TestRecordsFormMessage(t *testing.T) {
	t.Parallel()
	fields := resolved(t, ladderSpec())
	p := englishPrinter(t)
	tests := []struct {
		err            core.FieldError
		cli, dashboard string
	}{
		{
			core.ErrBetween(core.ItemField("steps", 2, "span"), time.Second, 28*24*time.Hour-time.Minute),
			"steps.2.span: must be between 1s and 27d23h59m", "Steps 2: Duration: must be between 1s and 27d23h59m.",
		},
		{
			core.ErrNotChoice(core.ItemField("steps", 1, "action"), "warn", "timeout", "ban"),
			"steps.1.action: must be one of warn, timeout, ban", "Steps 1: Action: must be one of Warning, Timeout, Ban.",
		},
		{
			core.ErrAboveZeroWhen("window", core.ItemField("steps", 3, "action"), "timeout"),
			"window: must be above 0 when steps.3.action is timeout", "Window: must be above 0 when Steps 3: Action is Timeout.",
		},
		{core.ErrAtMostItems("steps", 3), "steps: must have at most 3 items", "Steps: must have at most 3 items."},
		{core.ErrSetTwice(core.Item("steps", 2), "span"), `steps.2: sets "span" twice`, `Steps 2: sets "span" twice.`},
		{core.ErrAboveZero("steps.2.nope"), "steps.2.nope: must be above 0", "steps.2.nope: must be above 0."},
	}
	for _, tt := range tests {
		if got := tt.err.Error(); got != tt.cli {
			t.Errorf("Error() = %q, want %q", got, tt.cli)
		}
		if got := FormMessage(p, fields, tt.err, nil); got != tt.dashboard {
			t.Errorf("FormMessage = %q, want %q", got, tt.dashboard)
		}
	}
	// A decode problem renders the same way.
	_, err := ParseText(stepsInfo(), "warn; timeout span=x")
	var fe core.FieldError
	if !errors.As(err, &fe) {
		t.Fatalf("ParseText = %v", err)
	}
	if got, want := FormMessage(p, fields, fe, nil), "Steps 2: Duration: must be a duration (30s, 1h30m, 7d)."; got != want {
		t.Errorf("FormMessage = %q, want %q", got, want)
	}
}

type badStep struct {
	Action stepAction
	Note   string
	Span   time.Duration
}

type badLadder struct {
	Steps []badStep
}

func (badLadder) Validate() error { return nil }

// TestRecordsCheckSpec: CheckSpec refuses what the records kind can't hold.
func TestRecordsCheckSpec(t *testing.T) {
	t.Parallel()
	action := func(choices ...string) Field[badStep] {
		cs := make([]Choice, len(choices))
		for i, c := range choices {
			cs[i] = Choice{Value: c}
		}
		return Enum("action", func(s *badStep) *stepAction { return &s.Action }, cs, Opts{})
	}
	note := String("note", func(s *badStep) *string { return &s.Note }, Opts{})
	span := Duration("span", func(s *badStep) *time.Duration { return &s.Span }, Opts{})
	spec := func(o Opts, fields ...Field[badStep]) Spec[badLadder] {
		o.Section = "main"
		return Spec[badLadder]{
			Name: "bad", Module: "bad", Default: func() badLadder { return badLadder{} },
			Fields: []Field[badLadder]{Records("steps", func(l *badLadder) *[]badStep { return &l.Steps }, fields, o)},
		}
	}
	noteAsEnum := Enum("note", func(s *badStep) *string { return &s.Note }, []Choice{{Value: "n"}}, Opts{})
	tests := []struct {
		name string
		spec Spec[badLadder]
		want string // "" for valid
	}{
		{"valid", spec(Opts{MaxItems: 25}, action("a"), noteAsEnum, span), ""},
		{"string field", spec(Opts{MaxItems: 5}, action("a"), note, span), ""},
		{"literal enum", spec(Opts{MaxItems: 5}, LiteralEnum("action", func(s *badStep) *stepAction { return &s.Action },
			[]LiteralChoice{{"a", "A"}}, Opts{}), noteAsEnum, span), `record field "action": a LiteralEnum is a top-level field`},
		{"semicolon", spec(Opts{MaxItems: 5}, action("a;b"), noteAsEnum, span), `record field "action": choice "a;b": no ';', '=' or whitespace`},
		{"equals", spec(Opts{MaxItems: 5}, action("a=b"), noteAsEnum, span), `choice "a=b": no ';'`},
		{"space", spec(Opts{MaxItems: 5}, action("a b"), noteAsEnum, span), `choice "a b": no ';'`},
		{"tab", spec(Opts{MaxItems: 5}, action("a\tb"), noteAsEnum, span), `choice "a\tb": no ';'`},
		{"no MaxItems", spec(Opts{}, action("a"), noteAsEnum, span), "MaxItems 0: want 1 to 128"},
		{"MaxItems over 128", spec(Opts{MaxItems: 129}, action("a"), noteAsEnum, span), "MaxItems 129: want 1 to 128"},
		{"unlisted record leaf", spec(Opts{MaxItems: 5}, action("a"), span), `key "steps": record: settings.badStep.Note has no field`},
		{"record field twice", spec(Opts{MaxItems: 5}, action("a"), noteAsEnum, span, span), `record field "span": listed twice`},
		{"no record fields", spec(Opts{MaxItems: 5}), "records have no fields"},
		{
			"record field with a section", spec(Opts{MaxItems: 5}, action("a"), noteAsEnum,
				Duration("span", func(s *badStep) *time.Duration { return &s.Span }, Opts{Section: "x"})),
			`record field "span": no Section, MaxItems, Protected, Caps, Silent, UnsetOff, Multiline, Placeholder, Search or Words on a record field`,
		},
		{"record field key not a key part", spec(Opts{MaxItems: 5}, action("a"), noteAsEnum,
			Duration("Span", func(s *badStep) *time.Duration { return &s.Span }, Opts{})), `record field "Span": key "Span": want [a-z][a-z0-9_]*`},
		{"record field label", spec(Opts{MaxItems: 5}, action("a"), noteAsEnum,
			Duration("label", func(s *badStep) *time.Duration { return &s.Span }, Opts{})), `record field "label": key "label": reserved for message IDs`},
		{"record field help", spec(Opts{MaxItems: 5}, action("a"), noteAsEnum,
			Duration("help", func(s *badStep) *time.Duration { return &s.Span }, Opts{})), `record field "help": key "help": reserved for message IDs`},
		{"record field section", spec(Opts{MaxItems: 5}, action("a"), noteAsEnum,
			Duration("section", func(s *badStep) *time.Duration { return &s.Span }, Opts{})), `record field "section": key "section": reserved for message IDs`},
		{"record choice label", spec(Opts{MaxItems: 5}, action("label"), noteAsEnum, span), `record field "action": choice "label": reserved for message IDs`},
		{"record choice help", spec(Opts{MaxItems: 5}, action("help"), noteAsEnum, span), `record field "action": choice "help": reserved for message IDs`},
		{"record choice section", spec(Opts{MaxItems: 5}, action("section"), noteAsEnum, span), `record field "action": choice "section": reserved for message IDs`},
		{"leading quote", spec(Opts{MaxItems: 5}, action("'a"), noteAsEnum, span), `choice "'a": no leading quote`},
		{"leading double quote", spec(Opts{MaxItems: 5}, action(`"a`), noteAsEnum, span), `choice "\"a": no leading quote`},
		{"optional duration", spec(Opts{MaxItems: 5}, action("a"), noteAsEnum,
			Duration("span", func(s *badStep) *time.Duration { return &s.Span }, Opts{Optional: true})), `record field "span": duration can't be optional`},
		{"enum with channel types", spec(Opts{MaxItems: 5}, noteAsEnum, span,
			Enum("action", func(s *badStep) *stepAction { return &s.Action }, []Choice{{Value: "a"}},
				Opts{ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText}})), `record field "action": ChannelTypes are for channels`},
		{"depends on a field of its record", spec(Opts{MaxItems: 5}, action("a", "b"), noteAsEnum,
			Duration("span", func(s *badStep) *time.Duration { return &s.Span }, Opts{When: When{Key: "action", Values: []string{"a"}}})), ""},
		{"depends on a setting outside its record", spec(Opts{MaxItems: 5}, action("a"), noteAsEnum,
			Duration("span", func(s *badStep) *time.Duration { return &s.Span }, Opts{When: When{Key: "steps"}})), `key "steps": key "span": Opts.When: "steps" isn't listed before it`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := CheckSpec(tt.spec, testEnglish(t))
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("CheckSpec = %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("CheckSpec = %v, want %q", err, tt.want)
			}
		})
	}
	// MaxItems is for records only.
	s := sampleSpec()
	s.Fields[2] = Int("count", func(s *sample) *int { return &s.Count }, Opts{Section: "main", MaxItems: 3})
	if err := CheckSpec(s, testEnglish(t)); err == nil || !strings.Contains(err.Error(), "MaxItems is for records") {
		t.Errorf("CheckSpec = %v, want MaxItems refused", err)
	}
}

// TestRecordsWriteAndHistory: a records value is written canonical, keys no record field knows
// are dropped and logged once per decode, and history holds both versions.
func TestRecordsWriteAndHistory(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	var logs bytes.Buffer
	reg := NewRegistry(pool, guild+7, testEnglish(t), slog.New(slog.NewTextHandler(&logs, nil)))
	if _, rep, err := Register(t.Context(), reg, ladderSpec(), nil); err != nil || len(rep.Problems) != 0 || !rep.Seeded {
		t.Fatalf("Register = %+v, %v", rep, err)
	}
	g, _ := reg.Group("ladder")
	doc, err := g.Write(t.Context(), Actor{Via: ViaCLI}, Patch{BaseVersion: 1, Values: map[string]json.RawMessage{
		"steps": json.RawMessage(`[{"action":"timeout","span":"60m","note":"x"},{"action":"ban"}]`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	var stored []map[string]string // JSONB orders keys its own way
	if jerr := json.Unmarshal(doc.Values["steps"], &stored); jerr != nil || doc.Version != 2 ||
		!reflect.DeepEqual(stored, []map[string]string{{"action": "timeout", "span": "1h"}, {"action": "ban", "span": "0"}}) {
		t.Errorf("written %d: %s (%v)", doc.Version, doc.Values["steps"], jerr)
	}
	if n := strings.Count(logs.String(), "unknown record keys dropped"); n != 1 || !strings.Contains(logs.String(), "steps.1.note") {
		t.Errorf("logged %d times: %s", n, logs.String())
	}
	// The same steps in another form write nothing.
	if same, werr := g.Write(t.Context(), Actor{Via: ViaCLI}, Patch{BaseVersion: 2, Values: map[string]json.RawMessage{
		"steps": json.RawMessage(`[{"span":"1h","action":"timeout"},{"action":"ban","span":"0s"}]`),
	}}); werr != nil || same.Version != 2 {
		t.Errorf("same steps wrote version %d, %v", same.Version, werr)
	}
	// A problem in step 2 is refused by name, Validate's about steps dropped.
	_, err = g.Write(t.Context(), Actor{Via: ViaCLI}, Patch{BaseVersion: 2, Values: map[string]json.RawMessage{
		"steps":  json.RawMessage(`[{"action":"timeout"},{"action":"timeout","span":"x"},{"action":"ban"}]`),
		"window": json.RawMessage(`"30m"`),
	}})
	var ve ValidationError
	if !errors.As(err, &ve) || len(ve.Fields) != 2 || ve.Fields[0].Field() != "steps.2.span" || ve.Fields[1].Field() != "window" {
		t.Errorf("Write = %v, want steps.2.span and window", err)
	}
	h, err := g.History(t.Context(), 0, 10)
	if err != nil || len(h) != 2 {
		t.Fatalf("history = %+v, %v", h, err)
	}
	f := stepsInfo()
	before, _ := FormatText(f, h[0].Before["steps"])
	after, _ := FormatText(f, h[0].After["steps"])
	if before != "warn span=0; timeout span=10m" || after != "timeout span=1h; ban span=0" {
		t.Errorf("history: %q -> %q", before, after)
	}
	loaded, err := g.Load(t.Context())
	if err != nil || len(loaded.Problems) != 0 || strings.Count(logs.String(), "unknown record keys dropped") != 1 {
		t.Errorf("Load = %+v, %v; logs %s", loaded, err, logs.String())
	}
}

// TestRecordsStoredUnknownKeys: unknown item keys already stored are logged by Register, shown
// by Load without a log, stripped by a write to another key (logged once for it), and a change
// setting the records to null is refused.
func TestRecordsStoredUnknownKeys(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	const g0 = guild + 8
	if _, _, err := Register(t.Context(), NewRegistry(pool, g0, testEnglish(t), slog.New(slog.DiscardHandler)), ladderSpec(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE guild_settings SET value = jsonb_set(value, '{steps}',
		'[{"action":"warn","span":"0","note":"x"},{"action":"timeout","span":"1h","old":1}]') WHERE guild_id = $1 AND grp = 'ladder'`,
		int64(g0)); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	reg := NewRegistry(pool, g0, testEnglish(t), slog.New(slog.NewTextHandler(&logs, nil)))
	_, rep, err := Register(t.Context(), reg, ladderSpec(), nil)
	if err != nil || len(rep.Problems) != 0 {
		t.Fatalf("Register = %+v, %v", rep, err)
	}
	logged := func() int { return strings.Count(logs.String(), "unknown record keys dropped") }
	if logged() != 1 || !strings.Contains(logs.String(), "steps.1.note") || !strings.Contains(logs.String(), "count=2") {
		t.Errorf("Register logged: %s", logs.String())
	}
	g, _ := reg.Group("ladder")
	want := []string{"steps.1.note", "steps.2.old"}
	if snap := g.Snapshot(); !slices.Equal(snap.Dropped, want) {
		t.Errorf("snapshot dropped %v, want %v", snap.Dropped, want)
	}
	doc, err := g.Load(t.Context())
	if err != nil || !slices.Equal(doc.Dropped, want) || logged() != 1 {
		t.Errorf("Load dropped %v, %v; logged %d", doc.Dropped, err, logged())
	}
	// A change to another key rewrites the records without them, logged once.
	doc, err = g.Set(t.Context(), Actor{Via: ViaDashboard}, Patch{BaseVersion: doc.Version, Values: map[string]json.RawMessage{
		"window": json.RawMessage(`"2d"`),
	}})
	if err != nil || doc.Version != 2 || len(doc.Dropped) != 0 {
		t.Fatalf("Set = %+v, %v", doc, err)
	}
	if strings.Contains(string(doc.Values["steps"]), "note") || strings.Contains(string(doc.Values["steps"]), "old") || logged() != 2 {
		t.Errorf("written steps %s; logged %d", doc.Values["steps"], logged())
	}
	// Null is refused in a change; [] is no steps.
	null := Patch{BaseVersion: 2, Values: map[string]json.RawMessage{"steps": json.RawMessage(`null`)}}
	if probs := g.Check(null); len(probs) != 1 || probs[0].Error() != "steps: must be a list of items" {
		t.Errorf("Check(null) = %v", probs)
	}
	var ve ValidationError
	if _, err := g.Write(t.Context(), Actor{Via: ViaCLI}, null); !errors.As(err, &ve) || ve.Fields[0].Field() != "steps" {
		t.Errorf("Write(null) = %v", err)
	}
}
