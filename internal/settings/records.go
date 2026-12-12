package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hazptr/kei-kun/internal/core"
)

// maxRecords is the most a Records field's Opts.MaxItems may allow (CheckSpec).
const maxRecords = 25

// Records is a list of at most o.MaxItems records of R, read and written as one value (ADR
// 0008 §4): a bounded list with no identity per record. fields describe R; each is Enum or
// Duration (CheckSpec). A record decodes from R's zero value: a record field it doesn't hold
// takes the zero value, so a record without an enum's value is a problem.
//
// The document holds a JSON array of objects, each with every record field, canonical. A key
// no record field knows is dropped (the list is always written whole) and reported, so the
// registry logs it; a key given twice is a problem. A stored null decodes as empty (nil); a
// change setting null is refused. A problem with a record field is named
// core.ItemField(key, n, field), n from 1, one with an item as a whole core.Item(key, n); more
// than o.MaxItems records is core.ErrAtMostItems on key. The text form (ParseText, FormatText) is records separated by ";", each its first
// field bare and the others field=value: "warn duration=0; timeout duration=10m".
func Records[T, R any](key string, f func(*T) *[]R, fields []Field[R], o Opts) Field[T] {
	info := newField(key, KindRecords, f, nullable(o), codec[[]R]{}).info
	info.Items = make([]FieldInfo, len(fields))
	for i, rf := range fields {
		info.Items[i] = rf.Info()
	}
	return recordsField[T, R]{info: info, ptr: f, fields: slices.Clone(fields)}
}

type recordsField[T, R any] struct {
	info   FieldInfo
	ptr    func(*T) *[]R
	fields []Field[R]
}

func (f recordsField[T, R]) Info() FieldInfo { return f.info.clone() }

func (f recordsField[T, R]) target(v *T) any { return f.ptr(v) }

func (f recordsField[T, R]) encode(v *T) (json.RawMessage, error) {
	recs := make([][]json.RawMessage, len(*f.ptr(v)))
	for n := range *f.ptr(v) {
		r := &(*f.ptr(v))[n]
		recs[n] = make([]json.RawMessage, len(f.fields))
		for i, rf := range f.fields {
			raw, err := rf.encode(r)
			if err != nil {
				return nil, fmt.Errorf("record %d: %w", n+1, err)
			}
			recs[n][i] = raw
		}
	}
	return encodeRecords(f.info, recs), nil
}

func (f recordsField[T, R]) decode(v *T, raw json.RawMessage) ([]string, error) {
	recs, dropped, err := readRecords(f.info, raw)
	if err != nil {
		return dropped, err
	}
	var out []R
	if len(recs) > 0 {
		out = make([]R, len(recs))
	}
	for n, rec := range recs {
		for i, rf := range f.fields {
			if _, err := rf.decode(&out[n], rec[i]); err != nil {
				return dropped, fieldError(core.ItemField(f.info.Key, n+1, f.info.Items[i].Key), err)
			}
		}
	}
	*f.ptr(v) = out
	return dropped, nil
}

// count is how many items v holds, for naming problems by item.
func (f recordsField[T, R]) count(v *T) int { return len(*f.ptr(v)) }

// checkRecord checks what CheckSpec can only see typed: every leaf of R reached by one field.
func (f recordsField[T, R]) checkRecord() []error { return checkLeaves(f.fields) }

// readRecords reads a records value for f: each item's values by f.Items, canonical, a missing
// one as its kind's zero value; dropped lists the keys no item field knows (core.ItemField names,
// sorted per item). Problems are joined FieldErrors: an item field's named by core.ItemField, an
// item's by core.Item (a key given twice), the value's as a whole by f.Key.
func readRecords(f FieldInfo, raw json.RawMessage) (recs [][]json.RawMessage, dropped []string, err error) {
	if isNull(raw) {
		return nil, nil, nil
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil, nil, core.ErrNotRecords(f.Key)
	}
	if len(items) > f.MaxItems {
		return nil, nil, core.ErrAtMostItems(f.Key, f.MaxItems)
	}
	var errs []error
	recs = make([][]json.RawMessage, len(items))
	for n, item := range items {
		obj, twice, ok := decodeObject(item)
		if !ok {
			return nil, nil, core.ErrNotRecords(f.Key)
		}
		if twice != "" {
			errs = append(errs, core.ErrSetTwice(core.Item(f.Key, n+1), twice))
			continue
		}
		var rerr error
		recs[n], rerr = readRecord(f, n+1, obj)
		if rerr != nil {
			errs = append(errs, rerr)
		}
		var unknown []string
		for key := range obj {
			if !slices.ContainsFunc(f.Items, func(i FieldInfo) bool { return i.Key == key }) {
				unknown = append(unknown, core.ItemField(f.Key, n+1, key))
			}
		}
		slices.Sort(unknown)
		dropped = append(dropped, unknown...)
	}
	if len(errs) > 0 {
		return nil, dropped, errors.Join(errs...)
	}
	return recs, dropped, nil
}

// readRecord reads item n's values by f.Items, canonical, a missing one as its kind's zero value.
func readRecord(f FieldInfo, n int, obj map[string]json.RawMessage) ([]json.RawMessage, error) {
	rec := make([]json.RawMessage, len(f.Items))
	var errs []error
	for i := range f.Items {
		item := f.Items[i]
		v, ok := obj[item.Key]
		if !ok {
			v = zeroValue(item.Kind)
		}
		item.Key = core.ItemField(f.Key, n, item.Key)
		var err error
		if rec[i], err = canonical(item, v); err != nil {
			errs = append(errs, err)
		}
	}
	return rec, errors.Join(errs...)
}

// decodeObject reads a JSON object's members; twice is the first key it holds more than once
// (which encoding/json would take silently); false when raw isn't an object.
func decodeObject(raw json.RawMessage) (obj map[string]json.RawMessage, twice string, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, "", false
	}
	obj = make(map[string]json.RawMessage)
	for dec.More() {
		tok, err := dec.Token()
		key, isKey := tok.(string)
		var v json.RawMessage
		if err != nil || !isKey || dec.Decode(&v) != nil {
			return nil, "", false
		}
		if _, seen := obj[key]; seen && twice == "" {
			twice = key
		}
		obj[key] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, "", false
	}
	return obj, twice, true
}

// sameRecords reports whether a and b hold the same items with the same keys, each item field's
// value compared decoded and any other key's as JSON: a value that would lose keys on its next
// write isn't the same as the value without them.
func sameRecords(f FieldInfo, a, b json.RawMessage) bool {
	var as, bs []map[string]json.RawMessage
	if json.Unmarshal(a, &as) != nil || json.Unmarshal(b, &bs) != nil {
		return bytes.Equal(compact(a), compact(b))
	}
	if len(as) != len(bs) {
		return false
	}
	for n := range as {
		if len(as[n]) != len(bs[n]) {
			return false
		}
		for key, av := range as[n] {
			bv, ok := bs[n][key]
			if !ok {
				return false
			}
			i := slices.IndexFunc(f.Items, func(i FieldInfo) bool { return i.Key == key })
			if i >= 0 && !SameValue(f.Items[i], av, bv) || i < 0 && !bytes.Equal(compact(av), compact(bv)) {
				return false
			}
		}
	}
	return true
}

// zeroValue is the document value of a record field kind's zero value.
func zeroValue(k Kind) json.RawMessage {
	switch k {
	case KindDuration:
		return json.RawMessage(`"0"`)
	case KindEnum:
		return json.RawMessage(`""`)
	default:
		return json.RawMessage(`null`)
	}
}

// canonical is a record field's value in canonical form, or its FieldError named f.Key.
func canonical(f FieldInfo, raw json.RawMessage) (json.RawMessage, error) {
	text, err := formatText(f, raw)
	if err != nil {
		return nil, fieldError(f.Key, err)
	}
	out, err := parseText(f, text)
	if err != nil {
		return nil, fieldError(f.Key, err)
	}
	return out, nil
}

// encodeRecords writes records as a JSON array of objects, keys in f.Items' order; no records
// is [].
func encodeRecords(f FieldInfo, recs [][]json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('[')
	for n, rec := range recs {
		if n > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('{')
		for i, v := range rec {
			if i > 0 {
				b.WriteByte(',')
			}
			key, _ := json.Marshal(f.Items[i].Key) // a string always marshals
			b.Write(key)
			b.WriteByte(':')
			b.Write(v)
		}
		b.WriteByte('}')
	}
	b.WriteByte(']')
	return b.Bytes()
}

// formatRecordsText is a records value as text: records joined by "; ", each its first field
// bare and every other as field=value, in f.Items' order; no records is "".
func formatRecordsText(f FieldInfo, raw json.RawMessage) (string, error) {
	recs, _, err := readRecords(f, raw)
	if err != nil {
		return "", firstProblem(err)
	}
	parts := make([]string, len(recs))
	for n, rec := range recs {
		words := make([]string, len(rec))
		for i, v := range rec {
			item := f.Items[i]
			text, err := formatText(item, v)
			if err != nil {
				return "", fieldError(core.ItemField(f.Key, n+1, item.Key), err)
			}
			words[i] = text
			if i > 0 {
				words[i] = item.Key + "=" + text
			}
		}
		parts[n] = strings.Join(words, " ")
	}
	return strings.Join(parts, "; "), nil
}

// parseRecordsText reads formatRecordsText's form: records separated by ";" (empty ones
// skipped), words by whitespace; the first word may be the first field's value bare, every
// other is field=value; a field not given takes its zero value. The first problem is returned.
func parseRecordsText(f FieldInfo, s string) (json.RawMessage, error) {
	objs := []map[string]json.RawMessage{}
	for part := range strings.SplitSeq(s, ";") {
		words := strings.Fields(part)
		if len(words) == 0 {
			continue
		}
		obj, err := parseRecordText(f, len(objs)+1, words)
		if err != nil {
			return nil, err
		}
		objs = append(objs, obj)
	}
	raw, err := json.Marshal(objs)
	if err != nil {
		return nil, fmt.Errorf("encode records: %w", err)
	}
	recs, _, err := readRecords(f, raw)
	if err != nil {
		return nil, firstProblem(err)
	}
	return encodeRecords(f, recs), nil
}

// parseRecordText reads record n's words: the first may be the first field's value bare,
// every other is field=value.
func parseRecordText(f FieldInfo, n int, words []string) (map[string]json.RawMessage, error) {
	obj := make(map[string]json.RawMessage, len(words))
	for w, word := range words {
		name, value, ok := strings.Cut(word, "=")
		switch {
		case !ok && w == 0 && len(f.Items) > 0:
			name, value = f.Items[0].Key, word
		case !ok || name == "":
			return nil, core.ErrNotAssignment(core.Item(f.Key, n), word)
		}
		i := slices.IndexFunc(f.Items, func(i FieldInfo) bool { return i.Key == name })
		if i < 0 {
			return nil, core.ErrNoSuchField(core.Item(f.Key, n), name)
		}
		if _, set := obj[name]; set {
			return nil, core.ErrSetTwice(core.Item(f.Key, n), name)
		}
		item := f.Items[i]
		item.Key = core.ItemField(f.Key, n, name)
		raw, err := parseText(item, value)
		if err != nil {
			return nil, fieldError(item.Key, err)
		}
		obj[name] = raw
	}
	return obj, nil
}

// firstProblem is the first of joined errors, or err itself.
func firstProblem(err error) error {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) && len(joined.Unwrap()) > 0 {
		return joined.Unwrap()[0]
	}
	return err
}
