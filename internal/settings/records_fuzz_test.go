package settings

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"testing"
)

// fuzzRecords are records in several field orders: a string first, an optional string first, a
// channel first, an enum first.
func fuzzRecords() []FieldInfo {
	url := FieldInfo{Key: "url", Label: "URL", Kind: KindString, MaxLen: 60}
	note := FieldInfo{Key: "note", Label: "Note", Kind: KindString, Optional: true}
	room := FieldInfo{Key: "room", Label: "Room", Kind: KindChannel, Optional: true}
	link := FieldInfo{Key: "link", Label: "Link", Kind: KindEnum, Choices: []Choice{{Value: "apk", Label: "APK"}, {Value: "none", Label: "None"}}}
	wait := FieldInfo{Key: "wait", Label: "Wait", Kind: KindDuration}
	records := func(items ...FieldInfo) FieldInfo {
		return FieldInfo{Key: "r", Label: "R", Kind: KindRecords, Optional: true, MaxItems: 3, Items: items}
	}
	return []FieldInfo{records(url, room, link, note), records(note, url, link), records(room, url, note), records(link, note, room, wait)}
}

// fuzzValue is two records of f, its strings a and b, its channel id (0 unset).
func fuzzValue(tb testing.TB, f FieldInfo, a, b string, id uint64) json.RawMessage {
	tb.Helper()
	recs := make([]map[string]any, 2)
	for n := range recs {
		recs[n] = map[string]any{}
		strs := []string{a, b}
		if n == 1 {
			strs = []string{b, a}
		}
		for i := range f.Items {
			item := &f.Items[i]
			switch item.Kind {
			case KindString:
				recs[n][item.Key], strs = strs[0], append(strs[1:], strs[0])
			case KindChannel:
				recs[n][item.Key] = nil
				if id%math.MaxInt64 != 0 {
					recs[n][item.Key] = strconv.FormatUint(id%math.MaxInt64, 10)
				}
			case KindEnum:
				recs[n][item.Key] = item.Choices[n].Value
			default:
				recs[n][item.Key] = "0"
			}
		}
	}
	raw, err := json.Marshal(recs)
	if err != nil {
		tb.Fatal(err)
	}
	return raw
}

// FuzzRecordsText: a value's text reads back as the value, and text that parses formats to text
// that parses to the same value and formats the same again.
func FuzzRecordsText(f *testing.F) {
	for _, seed := range []string{
		`'https://example.org/?a=b;c' room=5 link=apk note='it\'s \\ x'`, `apk note='' room='' wait=1h`,
		`x; 'y' url=z`, `'a\nb' link=none`, `'a;b' link=apk; url='c d' link=none`, `''`, `'\\\'' url=\'`,
		`'a' 'b'`, `link=apk url="x"`, `5 url=x link=apk`, `'a'b`,
	} {
		f.Add(seed, "https://example.org/a b", `it's \ "x" ;=`, uint64(42))
	}
	f.Add("", "", " padded ", uint64(0))
	f.Add("x", "a\nb\tc", " x", uint64(math.MaxUint64))
	infos := fuzzRecords()
	f.Fuzz(func(t *testing.T, text, a, b string, id uint64) {
		for i := range infos {
			info := infos[i]
			fixedPoint(t, info, text)
			value := fuzzValue(t, info, a, b, id)
			out, err := FormatText(info, value)
			if err != nil {
				continue // a value that doesn't decode: a or b blank, too long, padded
			}
			back, err := ParseText(info, out)
			if err != nil || !SameValue(info, back, value) {
				t.Errorf("%s: FormatText(%s) = %q; ParseText = %s, %v", info.Items[0].Key, value, out, back, err)
			}
		}
	})
}

// fixedPoint checks that text, if it parses for f, formats to text that parses the same.
func fixedPoint(t *testing.T, f FieldInfo, text string) {
	t.Helper()
	raw, err := ParseText(f, text)
	if err != nil {
		return
	}
	out, err := FormatText(f, raw)
	if err != nil {
		t.Fatalf("%s: ParseText(%q) = %s, which FormatText refuses: %v", f.Items[0].Key, text, raw, err)
	}
	again, err := ParseText(f, out)
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("%s: %q parses as %s, formats as %q, parses as %s, %v", f.Items[0].Key, text, raw, out, again, err)
	}
	if twice, err := FormatText(f, again); err != nil || twice != out {
		t.Fatalf("%s: formats as %q, then %q, %v", f.Items[0].Key, out, twice, err)
	}
}
