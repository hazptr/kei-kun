package settings

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
)

func TestParseText(t *testing.T) {
	t.Parallel()
	info := func(key string) FieldInfo {
		for _, f := range sampleSpec().Fields {
			if f.Info().Key == key {
				return f.Info()
			}
		}
		t.Fatalf("no field %s", key)
		return FieldInfo{}
	}
	tests := []struct {
		name, key, in string
		want          string // the document value; "" means an error
		msg           string // the error's message
	}{
		{"bool", "on", "true", "true", ""},
		{"bool short", "on", "0", "false", ""},
		{"bool trimmed", "on", " T ", "true", ""},
		{"bool bad", "on", "yes", "", "must be true or false"},
		{"bool empty", "on", "", "", "must be true or false"},
		{"int", "count", "-7", "-7", ""},
		{"int fraction", "count", "1.5", "", "must be a whole number"},
		{"int empty", "count", "", "", "must be a whole number"},
		{"duration", "wait", "90s", `"1m30s"`, ""},
		{"duration in minutes", "wait", "90m", `"1h30m"`, ""},
		{"duration in hours", "wait", "24h", `"1d"`, ""},
		{"duration in days", "wait", "1d", `"1d"`, ""},
		{"duration in weeks", "wait", "1w", `"1w"`, ""},
		{"duration weeks and days", "wait", "1w2d", `"9d"`, ""},
		{"duration days and hours", "wait", "1d12h", `"1d12h"`, ""},
		{"duration seven days", "wait", "7d", `"1w"`, ""},
		{"duration Go form", "wait", "1h0m0s", `"1h"`, ""},
		{"duration bad unit", "wait", "7y", "", "must be a duration (30s, 1h30m, 7d)"},
		{"duration no unit", "wait", "7", "", "must be a duration (30s, 1h30m, 7d)"},
		{"string trimmed", "name", " a b \n", `"a b"`, ""},
		{"string keeps inner newline", "name", "a\nb", `"a\nb"`, ""},
		{"string with NUL", "name", "a\x00b", "", "contains a control character other than newline or tab"},
		{"required string empty", "name", "", "", "must be set"},
		{"required string blank", "name", " \t ", "", "must be set"},
		{"optional string blank", "note", "  ", `""`, ""},
		{"optional string unset", "note", "", `""`, ""},
		{"string too long", "note", "abcd", "", "must be at most 3 characters"},
		{"enum", "mode", "b", `"b"`, ""},
		{"enum bad", "mode", "c", "", "must be one of a, b"},
		{"enum empty", "mode", "", "", "must be one of a, b"},
		{"channel", "room", "123", `"123"`, ""},
		{"channel trimmed", "room", " 123\n", `"123"`, ""},
		{"channel unset", "room", "", `null`, ""},
		{"channel above BIGINT", "room", "9223372036854775808", "", `must be an ID, not "9223372036854775808"`},
		{"channel zero", "room", "0", "", `must be an ID, not "0"`},
		{"channel mention", "room", "<#123>", "", `must be an ID, not "<#123>"`},
		{"role unset", "role", "", `null`, ""},
		{"role", "role", "9", `"9"`, ""},
		{"list by commas", "rooms", "1,2", `["1","2"]`, ""},
		{"list by spaces", "rooms", "1 2\t3", `["1","2","3"]`, ""},
		{"list mixed, extra separators", "roles", " 1, ,2 ,", `["1","2"]`, ""},
		{"list one", "roles", "5", `["5"]`, ""},
		{"list unset", "roles", "", `[]`, ""},
		{"list given only separators", "rooms", " , ", `[]`, ""},
		{"list bad entry", "roles", "1,x", "", `contains "x", not an ID`},
		{"list zero", "roles", "1 0", "", `contains "0", not an ID`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			raw, err := ParseText(info(tt.key), tt.in)
			if tt.want != "" {
				if err != nil || string(raw) != tt.want {
					t.Errorf("ParseText(%q) = %s, %v; want %s", tt.in, raw, err, tt.want)
				}
				return
			}
			var fe core.FieldError
			if !errors.As(err, &fe) || fe.Field() != tt.key || fe.Error() != tt.key+": "+tt.msg || raw != nil {
				t.Errorf("ParseText(%q) = %s, %v; want a FieldError for %s: %s", tt.in, raw, err, tt.key, tt.msg)
			}
		})
	}
}

// TestParseTextDecodes checks that every value ParseText produces decodes to what it says.
// TestWords: a string of words (Opts.Words) comes out clean from a document and from text alike, and
// its uncleaned form is the same value.
func TestWords(t *testing.T) {
	t.Parallel()
	f := String("note", func(s *sample) *string { return &s.Note }, Opts{Section: "main", Optional: true, MaxLen: 5, Words: true})
	for _, tt := range []struct{ name, in, want, msg string }{
		{"clean", "a b", "a b", ""},
		{"white space", " \t a \n  b\u00a0", "a b", ""},
		{"repeats", "b a b a a", "b a", ""},
		{"case kept", "a A", "a A", ""},
		{"blank", "  ", "", ""},
		{"too long once clean", "ab  cd ef", "", "note: must be at most 5 characters"},
	} {
		raw, err := json.Marshal(tt.in)
		if err != nil {
			t.Fatal(err)
		}
		var v sample
		_, err = f.decode(&v, raw)
		text, textErr := ParseText(f.Info(), tt.in)
		if tt.msg != "" {
			if err == nil || fieldError("note", err).Error() != tt.msg || textErr == nil || textErr.Error() != tt.msg {
				t.Errorf("%s: errors %v and %v, want %s", tt.name, err, textErr, tt.msg)
			}
			continue
		}
		if err != nil || v.Note != tt.want {
			t.Errorf("%s: decoded %q, %v; want %q", tt.name, v.Note, err, tt.want)
		}
		if textErr != nil || !sameJSON(t, text, json.RawMessage(strconv.Quote(tt.want))) {
			t.Errorf("%s: parsed %s, %v; want %q", tt.name, text, textErr, tt.want)
		}
		if !SameValue(f.Info(), raw, text) {
			t.Errorf("%s: %s and %s aren't the same value", tt.name, raw, text)
		}
	}
}

func TestParseTextDecodes(t *testing.T) {
	t.Parallel()
	s := sampleSpec()
	in := map[string]string{
		"on": "true", "count": "4", "wait": "2m", "name": "n", "note": "", "mode": "b",
		"room": "11", "rooms": "1,2", "role": "", "roles": "3", "limit": "5", "shadow": "false",
	}
	doc := map[string]json.RawMessage{}
	for _, f := range s.Fields {
		raw, err := ParseText(f.Info(), in[f.Info().Key])
		if err != nil {
			t.Fatal(err)
		}
		doc[f.Info().Key] = raw
	}
	got, _, _, problems := load(s, doc)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if !got.On || got.Count != 4 || got.Wait.String() != "2m0s" || got.Mode != "b" || got.Room != 11 ||
		len(got.Rooms) != 2 || got.Role != 0 || len(got.Roles) != 1 || got.Inner.Limit != 5 || got.Shadow {
		t.Errorf("decoded %+v", got)
	}
}

func TestParseTextUnknownKind(t *testing.T) {
	t.Parallel()
	if _, err := ParseText(FieldInfo{Key: "k", Kind: "colour"}, "red"); err == nil {
		t.Error("want an error for an unknown kind")
	}
}

func TestFormatText(t *testing.T) {
	t.Parallel()
	info := map[string]FieldInfo{}
	for _, f := range sampleSpec().Fields {
		info[f.Info().Key] = f.Info()
	}
	tests := []struct {
		name, key, raw string
		want           string
		msg            string // the error's message; "" for none
	}{
		{"bool", "on", `true`, "true", ""},
		{"int", "count", `-7`, "-7", ""},
		{"duration", "wait", `"90m"`, "1h30m", ""},
		{"duration Go form", "wait", `"168h0m0s"`, "1w", ""},
		{"duration in days", "wait", `"36h"`, "1d12h", ""},
		{"string", "name", `"a b"`, "a b", ""},
		{"optional string empty", "note", `""`, "", ""},
		{"enum", "mode", `"b"`, "b", ""},
		{"channel", "room", `"123"`, "123", ""},
		{"channel unset", "room", `null`, "", ""},
		{"list", "rooms", `["1","2"]`, "1,2", ""},
		{"list empty", "roles", `[]`, "", ""},
		{"list null", "roles", `null`, "", ""},
		{"bool bad", "on", `"yes"`, "", "must be true or false"},
		{"enum not a choice", "mode", `"c"`, "", "must be one of a, b"},
		{"list bad entry", "roles", `["1","x"]`, "", `contains "x", not an ID`},
		{"string too long", "note", `"abcd"`, "", "must be at most 3 characters"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := FormatText(info[tt.key], json.RawMessage(tt.raw))
			if tt.msg == "" {
				if err != nil || got != tt.want {
					t.Errorf("FormatText(%s) = %q, %v; want %q", tt.raw, got, err, tt.want)
				}
				return
			}
			var fe core.FieldError
			if !errors.As(err, &fe) || fe.Field() != tt.key || fe.Error() != tt.key+": "+tt.msg || got != "" {
				t.Errorf("FormatText(%s) = %q, %v; want a FieldError for %s: %s", tt.raw, got, err, tt.key, tt.msg)
			}
		})
	}
	if _, err := FormatText(FieldInfo{Key: "k", Kind: "colour"}, json.RawMessage(`"red"`)); err == nil {
		t.Error("want an error for an unknown kind")
	}
}

// TestFormatTextRoundTrip: ParseText reads FormatText's text of a stored value back to the same
// value, for every kind; strings keep quotes, backslashes, inner newlines and tabs. A string
// with whitespace at either end can't be stored (ParseText would trim it), so it has no text.
func TestFormatTextRoundTrip(t *testing.T) {
	t.Parallel()
	info := map[string]FieldInfo{}
	for _, f := range sampleSpec().Fields {
		info[f.Info().Key] = f.Info()
	}
	stored := []struct{ key, raw string }{
		{"on", `true`},
		{"shadow", `false`},
		{"count", `-4`},
		{"limit", `5`},
		{"wait", `"2m"`},
		{"wait", `"1d12h"`},
		{"wait", `"2w"`},
		{"wait", `"17d"`},
		{"wait", `"27d23h59m"`},
		{"wait", `"0"`},
		{"name", `"plain"`},
		{"name", `"say \"hi\" it's"`},
		{"name", `"back\\slash \\n"`},
		{"name", `"line\nbreak\tand tab"`},
		{"name", `"$HOME * ; ` + "`x`" + ` | &"`},
		{"name", `"ünï ✓"`},
		{"note", `""`},
		{"mode", `"b"`},
		{"room", `"11"`},
		{"room", `null`},
		{"rooms", `["1","2"]`},
		{"rooms", `[]`},
		{"role", `null`},
		{"roles", `["3"]`},
	}
	for _, sv := range stored {
		fi := info[sv.key]
		text, err := FormatText(fi, json.RawMessage(sv.raw))
		if err != nil {
			t.Errorf("%s %s: %v", sv.key, sv.raw, err)
			continue
		}
		again, err := ParseText(fi, text)
		if err != nil || !sameJSON(t, again, json.RawMessage(sv.raw)) {
			t.Errorf("%s: %s -> %q -> %s, %v", sv.key, sv.raw, text, again, err)
		}
	}
	// Go's form, as documents written before d and w hold it, reads back as the same duration.
	for _, raw := range []string{`"1h0m0s"`, `"168h0m0s"`, `"671h59m0s"`, `"1.5h"`, `"1.5ms"`} {
		want, err := decodeDuration(info["wait"], json.RawMessage(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		text, err := FormatText(info["wait"], json.RawMessage(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		again, err := ParseText(info["wait"], text)
		if err != nil {
			t.Fatalf("%s -> %q: %v", raw, text, err)
		}
		if got, err := decodeDuration(info["wait"], again); err != nil || got != want {
			t.Errorf("%s -> %q -> %s = %v, want %v", raw, text, again, got, want)
		}
	}
	for _, raw := range []string{`" padded"`, `"padded "`, `"\npadded"`} {
		if text, err := FormatText(info["name"], json.RawMessage(raw)); err == nil {
			t.Errorf("FormatText(%s) = %q, want an error", raw, text)
		}
	}
}

// sameJSON reports whether a and b are the same JSON value, however escaped.
func sameJSON(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(va, vb)
}

func TestSameValue(t *testing.T) {
	t.Parallel()
	info := map[string]FieldInfo{}
	for _, f := range sampleSpec().Fields {
		info[f.Info().Key] = f.Info()
	}
	tests := []struct {
		key, a, b string
		want      bool
	}{
		{"wait", `"36h0m0s"`, `"1d12h"`, true},
		{"wait", `"60m"`, `"1h"`, true},
		{"wait", `"1h"`, `"2h"`, false},
		{"rooms", `["1", "2"]`, `["1","2"]`, true},
		{"rooms", `["1","2"]`, `["2","1"]`, false},
		{"rooms", `[]`, `null`, true},
		{"room", `null`, `"1"`, false},
		{"count", `"x"`, `"x"`, true}, // neither decodes: same JSON
		{"count", `"x"`, `3`, false},
		{"name", `"a"`, ` "a" `, true},
	}
	for _, tt := range tests {
		if got := SameValue(info[tt.key], json.RawMessage(tt.a), json.RawMessage(tt.b)); got != tt.want {
			t.Errorf("SameValue(%s, %s, %s) = %v", tt.key, tt.a, tt.b, got)
		}
	}
}
