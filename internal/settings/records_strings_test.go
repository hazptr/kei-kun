package settings

import (
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/testdb"
)

type linkKind string

// source is a record with string and channel fields, its URL the natural key.
type source struct {
	URL     string
	Channel snowflake.ID
	Link    linkKind
	Note    string
}

// feeds is a test group with a records field of sources and a fallback channel.
type feeds struct {
	Sources []source
	Channel snowflake.ID
}

// Validate: URLs unique (compared case-insensitively, standing in for a feature's normalising);
// each source's channel or the group's set.
func (f feeds) Validate() error {
	var errs []error
	seen := make(map[string]bool, len(f.Sources))
	for n, s := range f.Sources {
		if key := strings.ToLower(s.URL); seen[key] {
			errs = append(errs, core.ErrText(core.ItemField("sources", n+1, "url"), "listed twice"))
		} else {
			seen[key] = true
		}
		if s.Channel == 0 && f.Channel == 0 {
			errs = append(errs, core.ErrUnset(core.ItemField("sources", n+1, "channel")))
		}
	}
	return errors.Join(errs...)
}

func feedsSpec() Spec[feeds] {
	return Spec[feeds]{
		Name: "feeds", Module: "feeds", Title: "Feeds",
		Default: func() feeds { return feeds{} },
		Fields: []Field[feeds]{
			Records("sources", func(f *feeds) *[]source { return &f.Sources }, []Field[source]{
				String("url", func(s *source) *string { return &s.URL }, Opts{Label: "URL", Help: "Index URL.", MaxLen: 60, NaturalKey: true}),
				Channel("channel", func(s *source) *snowflake.ID { return &s.Channel },
					Opts{Label: "Channel", ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText}}),
				Enum("link", func(s *source) *linkKind { return &s.Link },
					[]Choice{{Value: "apk", Label: "APK"}, {Value: "none", Label: "None"}}, Opts{Label: "Link"}),
				String("note", func(s *source) *string { return &s.Note }, Opts{Label: "Note", Optional: true, MaxLen: 60}),
			}, Opts{Label: "Sources", Section: "Sources", MaxItems: 3}),
			Channel("channel", func(f *feeds) *snowflake.ID { return &f.Channel }, Opts{Label: "Channel", Section: "Posts"}),
		},
	}
}

func sourcesInfo() FieldInfo { return feedsSpec().Fields[0].Info() }

func TestFeedsSpec(t *testing.T) {
	t.Parallel()
	if err := CheckSpec(feedsSpec()); err != nil {
		t.Fatal(err)
	}
	i := sourcesInfo()
	if url, ch, note := i.Items[0], i.Items[1], i.Items[3]; !url.NaturalKey || url.Kind != KindString || url.MaxLen != 60 ||
		url.Optional || url.Help != "Index URL." || ch.Kind != KindChannel || !ch.Optional || ch.NaturalKey ||
		!slices.Equal(ch.ChannelTypes, []discord.ChannelType{discord.ChannelTypeGuildText}) || !note.Optional {
		t.Errorf("Items = %+v", i.Items)
	}
}

// TestRecordsQuotedText: values holding the text form's separators, quotes, backslashes and
// spaces are quoted, read back the same, and encode and decode unchanged.
func TestRecordsQuotedText(t *testing.T) {
	t.Parallel()
	s := feedsSpec()
	f := sourcesInfo()
	tests := []struct {
		name   string
		src    source
		text   string
		stored string
	}{
		{
			"plain",
			source{"https://example.org/index.json", 0, "apk", ""},
			`'https://example.org/index.json' channel='' link=apk note=''`,
			`[{"url":"https://example.org/index.json","channel":null,"link":"apk","note":""}]`,
		},
		{
			"separators",
			source{"https://example.org/?a=b;c=d", 12, "none", "a b"},
			`'https://example.org/?a=b;c=d' channel=12 link=none note='a b'`,
			`[{"url":"https://example.org/?a=b;c=d","channel":"12","link":"none","note":"a b"}]`,
		},
		{
			"quotes and backslashes",
			source{`https://x/it's\path`, 5, "apk", `say "hi" \' ; x=y`},
			`'https://x/it\'s\\path' channel=5 link=apk note='say "hi" \\\' ; x=y'`,
			`[{"url":"https://x/it's\\path","channel":"5","link":"apk","note":"say \"hi\" \\' ; x=y"}]`,
		},
		{
			"newline and tab",
			source{"https://x/", 5, "apk", "a\nb\tc"},
			"'https://x/' channel=5 link=apk note='a\nb\tc'",
			`[{"url":"https://x/","channel":"5","link":"apk","note":"a\nb\tc"}]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := feeds{Sources: []source{tt.src}, Channel: 1}
			doc, err := encode(s, v)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(doc["sources"]); got != tt.stored {
				t.Errorf("stored %s, want %s", got, tt.stored)
			}
			got, _, _, problems := decode(s, roundTripJSON(t, doc))
			if len(problems) != 0 || !reflect.DeepEqual(got, v) {
				t.Errorf("decode = %+v, %v; want %+v", got, problems, v)
			}
			text, err := FormatText(f, doc["sources"])
			if err != nil || text != tt.text {
				t.Errorf("FormatText = %q, %v; want %q", text, err, tt.text)
			}
			raw, err := ParseText(f, text)
			if err != nil || string(raw) != tt.stored {
				t.Errorf("ParseText(%q) = %s, %v; want %s", text, raw, err, tt.stored)
			}
		})
	}
	// Several records, and a ";" inside quotes that doesn't split them.
	two := `'https://a/;b' link=apk; 'https://c/' link=none note='x; y'`
	raw, err := ParseText(f, two)
	want := `[{"url":"https://a/;b","channel":null,"link":"apk","note":""},{"url":"https://c/","channel":null,"link":"none","note":"x; y"}]`
	if err != nil || string(raw) != want {
		t.Errorf("ParseText(%q) = %s, %v; want %s", two, raw, err, want)
	}
}

// TestRecordsQuotedParse: where quotes apply and where text stays literal.
func TestRecordsQuotedParse(t *testing.T) {
	t.Parallel()
	f := sourcesInfo()
	tests := []struct {
		name, in string
		want     source // the one record
	}{
		{"bare first field", `https://x/ link=apk`, source{"https://x/", 0, "apk", ""}},
		{"named first field", `link=apk url=https://x/?a=b`, source{"https://x/?a=b", 0, "apk", ""}},
		{"quoted named first field", `link=apk url='https://x/ y'`, source{"https://x/ y", 0, "apk", ""}},
		{"quoted word later", `link=apk 'https://x/'`, source{"https://x/", 0, "apk", ""}},
		{"quoted enum", `'https://x/' link='apk'`, source{"https://x/", 0, "apk", ""}},
		{"backslash outside quotes", `https://x/\'a link=apk note=a\'b\\`, source{`https://x/\'a`, 0, "apk", `a\'b\\`}},
		{"quote inside a bare word", `https://x/it's link=apk note=it's`, source{"https://x/it's", 0, "apk", "it's"}},
		{"other escapes stay", `'https://x/\n' link=apk note='\t'`, source{`https://x/\n`, 0, "apk", `\t`}},
		{"escaped quote then more", `'a\' b' link=apk`, source{"a' b", 0, "apk", ""}},
		{"empty optional", `'https://x/' link=apk note='' channel=''`, source{"https://x/", 0, "apk", ""}},
		{"channel", `'https://x/' link=apk channel=42`, source{"https://x/", 42, "apk", ""}},
		{"quoted channel", `'https://x/' link=apk channel='42'`, source{"https://x/", 42, "apk", ""}},
		{"quoted value trimmed", `'https://x/' link=apk note=' x '`, source{"https://x/", 0, "apk", "x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			raw, err := ParseText(f, tt.in)
			if err != nil {
				t.Fatalf("ParseText(%q) = %v", tt.in, err)
			}
			got, _, _, problems := decode(feedsSpec(), map[string]json.RawMessage{"sources": raw})
			if len(problems) != 0 || len(got.Sources) != 1 || got.Sources[0] != tt.want {
				t.Errorf("ParseText(%q) = %s: %+v, %v; want %+v", tt.in, raw, got.Sources, problems, tt.want)
			}
		})
	}
	bad := []struct {
		in, field, cli, form string
	}{
		{`'https://x/ link=apk`, "sources.1", "has an unclosed quote", "Sources 1 has an unclosed quote."},
		{`'https://x/\' link=apk`, "sources.1", "has an unclosed quote", "Sources 1 has an unclosed quote."},
		{`'https://x/' link=apk; 'y link=apk`, "sources.2", "has an unclosed quote", "Sources 2 has an unclosed quote."},
		{`'https://x/' link=apk note='a`, "sources.1", "has an unclosed quote", "Sources 1 has an unclosed quote."},
		{
			`'https://x/'y link=apk`, "sources.1", `has text after a closing quote in "'https://x/'y"`,
			`Sources 1 has text after a closing quote in "'https://x/'y".`,
		},
		{
			`'https://x/' link=apk; 'z' link=apk note='a'b'`, "sources.2", `has text after a closing quote in "note='a'b'"`,
			`Sources 2 has text after a closing quote in "note='a'b'".`,
		},
		{`'' link=apk`, "sources.1.url", "must be set", "Sources 1: URL must be set."},
		{`'https://x/' link=apk channel=x`, "sources.1.channel", `must be an ID, not "x"`, ""},
		{`'https://x/' link=apk 'y'`, "sources.1", `sets "url" twice`, `Sources 1 sets "url" twice.`},
		{`'https://x/' link=apk ='y'`, "sources.1", `contains "='y'", not field=value`, ""},
		{
			`'` + strings.Repeat("x", 61) + `' link=apk`, "sources.1.url", "must be at most 60 characters",
			"Sources 1: URL must be at most 60 characters.",
		},
		{`"https://x/" link=apk`, "sources.1", `contains "\"https://x/\"", which starts with a double quote; use single quotes`, ""},
		{
			`'https://x/' link=apk note="a b"`, "sources.1", `contains "note=\"a", which starts with a double quote; use single quotes`,
			`Sources 1 contains "note=\"a", which starts with a double quote; use single quotes.`,
		},
		// A quote left open that runs into a later one is reported as left open.
		{`'https://x/ link=apk; 'y' link=apk`, "sources.1", "has an unclosed quote", ""},
		{`'https://x/ link=apk 'y'z`, "sources.1", "has an unclosed quote", ""},
		{`'https://x/ link=apk note='a b'`, "sources.1", "has an unclosed quote", ""},
		{`'https://x/' link=apk note='a'` + strings.Repeat("b", 50), "sources.1", `has text after a closing quote in "…` + strings.Repeat("b", 39) + `"`, ""},
		{
			`https://x/?a=b link=apk`, "sources.1", `contains "https://x/?a=b"; quote a value containing =`,
			`Sources 1 contains "https://x/?a=b"; quote a value containing =.`,
		},
		{`'https://x/' Link=apk`, "sources.1", `contains "Link=apk"; quote a value containing =`, ""},
		{`'https://x/' link=apk; 'https://x/' link=none`, "sources.2.url", "is the same as in item 1", "Sources 2: URL is the same as in item 1."},
	}
	fields := []FieldInfo{sourcesInfo()}
	for _, tt := range bad {
		_, err := ParseText(f, tt.in)
		var fe core.FieldError
		if !errors.As(err, &fe) || fe.Field() != tt.field || fe.Error() != tt.field+": "+tt.cli {
			t.Errorf("ParseText(%q) = %v, want %s: %s", tt.in, err, tt.field, tt.cli)
			continue
		}
		if got := FormMessage(fields, fe, nil); tt.form != "" && got != tt.form {
			t.Errorf("FormMessage of %q = %q, want %q", tt.in, got, tt.form)
		}
	}
}

// TestRecordsChannelField: a channel record field decodes from an ID or null (omitted is null),
// refuses anything else by item field, and the group's Validate sees it.
func TestRecordsChannelField(t *testing.T) {
	t.Parallel()
	s := feedsSpec()
	tests := []struct {
		name, doc string
		want      []source
		problems  []string
	}{
		{
			"id and null",
			`{"channel": "9", "sources": [{"url":"https://a/","channel":"42","link":"apk"},{"url":"https://b/","channel":null,"link":"none"}]}`,
			[]source{{"https://a/", 42, "apk", ""}, {"https://b/", 0, "none", ""}},
			nil,
		},
		{
			"omitted is null", `{"channel": "9", "sources": [{"url":"https://a/","link":"apk"}]}`,
			[]source{{"https://a/", 0, "apk", ""}},
			nil,
		},
		{
			"not an ID", `{"channel": "9", "sources": [{"url":"https://a/","link":"apk"},{"url":"https://b/","channel":"x","link":"apk"}]}`,
			nil,
			[]string{`sources.2.channel: must be an ID, not "x"`},
		},
		{
			"a number", `{"sources": [{"url":"https://a/","channel":42,"link":"apk"}]}`,
			nil,
			[]string{"sources.1.channel: must be an ID as a decimal string, or null"},
		},
		{
			"validated", `{"sources": [{"url":"https://a/","channel":"4","link":"apk"},{"url":"https://b/","link":"apk"},{"url":"HTTPS://A/","channel":"4","link":"apk"}]}`,
			nil,
			[]string{"sources.2.channel: must be set", "sources.3.url: listed twice"},
		},
		{
			"same key, byte for byte", `{"channel": "9", "sources": [{"url":"https://a/","link":"apk"},{"url":"https://b/","link":"apk"},{"url":"https://a/","link":"none"}]}`,
			nil,
			[]string{"sources.3.url: is the same as in item 1"},
		},
		{
			"string zero values", `{"channel": "9", "sources": [{"link":"apk"}]}`,
			nil,
			[]string{"sources.1.url: must be set"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, _, _, problems := load(s, parseDoc(t, tt.doc))
			msgs := make([]string, len(problems))
			for i, p := range problems {
				msgs[i] = p.Error()
			}
			if !slices.Equal(msgs, tt.problems) {
				t.Errorf("problems = %q, want %q", msgs, tt.problems)
			}
			if tt.problems == nil && !reflect.DeepEqual(got.Sources, tt.want) {
				t.Errorf("sources = %+v, want %+v", got.Sources, tt.want)
			}
		})
	}
	// The dashboard names a channel by its name.
	fields := []FieldInfo{sourcesInfo()}
	names := func(kind Kind, id snowflake.ID) (string, bool) { return "#feed", kind == KindChannel && id == 42 }
	e := core.ErrAboveZeroWhen("channel", core.ItemField("sources", 1, "channel"), "42")
	if got, want := FormMessage(fields, e, names), "channel must be above 0 when Sources 1: Channel is #feed."; got != want {
		t.Errorf("FormMessage = %q, want %q", got, want)
	}
}

type optRecord struct {
	Name    string
	Room    snowflake.ID
	Mode    stepAction
	Comment string
}

type optGroup struct{ Items []optRecord }

func (optGroup) Validate() error { return nil }

// TestRecordsCheckSpecOptions: CheckSpec allows on a record field only the options its kind
// fits, and at most one natural key, which is required.
func TestRecordsCheckSpecOptions(t *testing.T) {
	t.Parallel()
	name := func(o Opts) Field[optRecord] {
		o.Label = "Name"
		return String("name", func(r *optRecord) *string { return &r.Name }, o)
	}
	room := func(o Opts) Field[optRecord] {
		o.Label = "Room"
		return Channel("room", func(r *optRecord) *snowflake.ID { return &r.Room }, o)
	}
	mode := func(o Opts) Field[optRecord] {
		o.Label = "Mode"
		return Enum("mode", func(r *optRecord) *stepAction { return &r.Mode }, []Choice{{Value: "a", Label: "A"}}, o)
	}
	comment := func(o Opts) Field[optRecord] {
		o.Label = "Comment"
		return String("comment", func(r *optRecord) *string { return &r.Comment }, o)
	}
	spec := func(fields ...Field[optRecord]) Spec[optGroup] {
		return Spec[optGroup]{
			Name: "opt", Module: "opt", Title: "Opt", Default: func() optGroup { return optGroup{} },
			Fields: []Field[optGroup]{Records("items", func(g *optGroup) *[]optRecord { return &g.Items }, fields,
				Opts{Label: "Items", Section: "Main", MaxItems: 5})},
		}
	}
	tests := []struct {
		name   string
		fields []Field[optRecord]
		want   string // "" for valid
	}{
		{"valid", []Field[optRecord]{
			name(Opts{Help: "h", MaxLen: 10, NaturalKey: true}), room(Opts{Help: "h", ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildNews}}),
			mode(Opts{Help: "h"}), comment(Opts{Optional: true, MaxLen: 5}),
		}, ""},
		{"section", []Field[optRecord]{name(Opts{Section: "X"}), room(Opts{}), mode(Opts{}), comment(Opts{})}, `record field "name": no Section, MaxItems or AdminOnly on a record field`},
		{"admin only", []Field[optRecord]{name(Opts{}), room(Opts{}), mode(Opts{AdminOnly: true}), comment(Opts{})}, `record field "mode": no Section, MaxItems or AdminOnly`},
		{"max items", []Field[optRecord]{name(Opts{}), room(Opts{MaxItems: 2}), mode(Opts{}), comment(Opts{})}, `record field "room": no Section, MaxItems or AdminOnly`},
		{"MaxLen on a channel", []Field[optRecord]{name(Opts{}), room(Opts{MaxLen: 3}), mode(Opts{}), comment(Opts{})}, `record field "room": MaxLen is for strings`},
		{"MaxLen on an enum", []Field[optRecord]{name(Opts{}), room(Opts{}), mode(Opts{MaxLen: 3}), comment(Opts{})}, `record field "mode": MaxLen is for strings`},
		{"negative MaxLen", []Field[optRecord]{name(Opts{MaxLen: -1}), room(Opts{}), mode(Opts{}), comment(Opts{})}, `record field "name": MaxLen is for strings, and not negative`},
		{"ChannelTypes on a string", []Field[optRecord]{
			name(Opts{ChannelTypes: []discord.ChannelType{discord.ChannelTypeGuildText}}), room(Opts{}), mode(Opts{}), comment(Opts{}),
		}, `record field "name": ChannelTypes are for channels`},
		{"optional enum", []Field[optRecord]{name(Opts{}), room(Opts{}), mode(Opts{Optional: true}), comment(Opts{})}, `record field "mode": enum can't be optional`},
		{"optional natural key", []Field[optRecord]{name(Opts{Optional: true, NaturalKey: true}), room(Opts{}), mode(Opts{}), comment(Opts{})}, `record field "name": a natural key must be a required field`},
		{"channel natural key", []Field[optRecord]{name(Opts{}), room(Opts{NaturalKey: true}), mode(Opts{}), comment(Opts{})}, `record field "room": a natural key must be a required field, not a channel`},
		{"two natural keys", []Field[optRecord]{name(Opts{NaturalKey: true}), room(Opts{}), mode(Opts{NaturalKey: true}), comment(Opts{})}, "2 natural keys, want at most one"},
		{"int field", []Field[optRecord]{
			name(Opts{}), room(Opts{}), mode(Opts{}), comment(Opts{}), Int("wait", func(*optRecord) *int { return new(int) }, Opts{Label: "Wait"}),
		}, `record field "wait": kind int: want enum, duration, string or channel`},
		{"bool field", []Field[optRecord]{
			name(Opts{}), room(Opts{}), mode(Opts{}), comment(Opts{}), Bool("flag", func(*optRecord) *bool { return new(bool) }, Opts{Label: "Flag"}),
		}, `record field "flag": kind bool: want enum, duration, string or channel`},
		{"roles field", []Field[optRecord]{
			name(Opts{}), room(Opts{}), mode(Opts{}), comment(Opts{}), Roles("roles", func(*optRecord) *[]snowflake.ID { return new([]snowflake.ID) }, Opts{Label: "Roles"}),
		}, `record field "roles": kind roles: want enum, duration, string or channel`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := CheckSpec(spec(tt.fields...))
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("CheckSpec = %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("CheckSpec = %v, want %q", err, tt.want)
			}
		})
	}
	// NaturalKey is for record fields only.
	s := sampleSpec()
	s.Fields[2] = Int("count", func(s *sample) *int { return &s.Count }, Opts{Section: "Main", Label: "Count", NaturalKey: true})
	if err := CheckSpec(s); err == nil || !strings.Contains(err.Error(), `key "count": NaturalKey is for record fields`) {
		t.Errorf("CheckSpec = %v, want NaturalKey refused", err)
	}
}

// TestRecordsStringsWriteAndHistory: records with quoted strings and channels are written,
// refused by item field, and read back from history in the text form.
func TestRecordsStringsWriteAndHistory(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	reg := NewRegistry(pool, guild+9, slog.New(slog.DiscardHandler))
	if _, rep, err := Register(t.Context(), reg, feedsSpec(), nil); err != nil || len(rep.Problems) != 0 {
		t.Fatalf("Register = %+v, %v", rep, err)
	}
	g, _ := reg.Group("feeds")
	f := sourcesInfo()
	text := `'https://example.org/?a=b;c' channel=7 link=apk note='it\'s \\ here'; 'https://example.net/x y' link=none`
	raw, err := ParseText(f, text)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := g.Write(t.Context(), Actor{Via: ViaCLI}, Patch{BaseVersion: 1, Values: map[string]json.RawMessage{
		"sources": raw, "channel": json.RawMessage(`"9"`),
	}})
	if err != nil || doc.Version != 2 {
		t.Fatalf("Write = %+v, %v", doc, err)
	}
	var stored []map[string]any // JSONB orders keys its own way
	want := []map[string]any{
		{"url": "https://example.org/?a=b;c", "channel": "7", "link": "apk", "note": `it's \ here`},
		{"url": "https://example.net/x y", "channel": nil, "link": "none", "note": ""},
	}
	if jerr := json.Unmarshal(doc.Values["sources"], &stored); jerr != nil || !reflect.DeepEqual(stored, want) {
		t.Errorf("stored %s (%v)", doc.Values["sources"], jerr)
	}
	// Without the group's channel, the second source has none: refused by item field.
	_, err = g.Write(t.Context(), Actor{Via: ViaCLI}, Patch{BaseVersion: 2, Values: map[string]json.RawMessage{
		"channel": json.RawMessage(`null`),
	}})
	var ve ValidationError
	if !errors.As(err, &ve) || len(ve.Fields) != 1 || ve.Fields[0].Field() != "sources.2.channel" {
		t.Errorf("Write = %v, want sources.2.channel", err)
	}
	h, err := g.History(t.Context(), 0, 10)
	if err != nil || len(h) != 2 {
		t.Fatalf("history = %+v, %v", h, err)
	}
	before, _ := FormatText(f, h[0].Before["sources"])
	after, _ := FormatText(f, h[0].After["sources"])
	wantAfter := `'https://example.org/?a=b;c' channel=7 link=apk note='it\'s \\ here'; 'https://example.net/x y' channel='' link=none note=''`
	if before != "" || after != wantAfter {
		t.Errorf("history: %q -> %q, want %q", before, after, wantAfter)
	}
}
