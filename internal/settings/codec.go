package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
)

// fieldError is err as a FieldError about key: a FieldError (decode errors are built with
// key "") keeps its message, and its name when that is a record field of key (core.ItemField);
// any other error's text is an ErrText.
func fieldError(key string, err error) core.FieldError {
	var fe core.FieldError
	if !errors.As(err, &fe) {
		return core.ErrText(key, err.Error())
	}
	if core.SettingKey(fe.Field()) == key {
		return fe
	}
	return fe.WithField(key)
}

// fieldProblems is a field's decode error as FieldErrors about key, joined ones each.
func fieldProblems(key string, err error) []core.FieldError {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		out := make([]core.FieldError, 0, len(joined.Unwrap()))
		for _, e := range joined.Unwrap() {
			out = append(out, fieldProblems(key, e)...)
		}
		return out
	}
	return []core.FieldError{fieldError(key, err)}
}

// encode writes every field of v into a document.
func encode[T core.Settings](s Spec[T], v T) (map[string]json.RawMessage, error) {
	doc := make(map[string]json.RawMessage, len(s.Fields))
	for _, f := range s.Fields {
		raw, err := f.encode(&v)
		if err != nil {
			return nil, fmt.Errorf("encode %s.%s: %w", s.Name, f.Info().Key, err)
		}
		doc[f.Info().Key] = raw
	}
	return doc, nil
}

// decode overlays doc on the defaults: an absent key keeps its default. It returns the keys no
// field knows (sorted), which writes keep; the records' keys no record field knows
// (core.ItemField names), which the value loses; and a FieldError per value that doesn't decode
// (a records value's problems each, named by item); those fields keep their defaults. A stale
// value (Opts.StaleAsDefault) is a problem too: decodeAs is the reading that forgives it.
func decode[T core.Settings](s Spec[T], doc map[string]json.RawMessage) (v T, unknown, dropped []string, problems []core.FieldError) {
	v, unknown, dropped, _, problems = decodeAs(s, doc, false)
	return v, unknown, dropped, problems
}

// decodeAs is decode; when lenient, a stale value (a field with Opts.StaleAsDefault holding a
// value that is no longer a choice) keeps the default and its problem is in stale instead.
func decodeAs[T core.Settings](s Spec[T], doc map[string]json.RawMessage, lenient bool) (
	v T, unknown, dropped []string, stale, problems []core.FieldError,
) {
	v = s.Default()
	known := make(map[string]bool, len(s.Fields))
	for _, f := range s.Fields {
		key := f.Info().Key
		known[key] = true
		raw, ok := doc[key]
		if !ok {
			continue
		}
		lost, err := f.decode(&v, raw)
		dropped = append(dropped, lost...)
		var sv staleValue
		switch {
		case err == nil:
		case lenient && errors.As(err, &sv):
			stale = append(stale, fieldError(key, sv.err))
		default:
			problems = append(problems, fieldProblems(key, err)...)
		}
	}
	for key := range doc {
		if !known[key] {
			unknown = append(unknown, key)
		}
	}
	slices.Sort(unknown)
	return v, unknown, dropped, stale, problems
}

// staleValue is the decode error of a stale value (Opts.StaleAsDefault): err is the problem a
// write naming it gets.
type staleValue struct{ err error }

func (e staleValue) Error() string { return e.err.Error() }
func (e staleValue) Unwrap() error { return e.err }

// load decodes doc and validates the result, so one look shows everything to repair. Fields
// that don't decode keep their defaults for Validate, and its problems about those settings are
// dropped: the decode problem stands for them. Settings compare by core.SettingKey, so a
// records value that fails in one item suppresses Validate's problems about any of it, and the
// decode problem keeps its item's name. v is usable only when problems is empty. A stale value
// is a problem, as in decode: loadAs is the reading that forgives it.
func load[T core.Settings](s Spec[T], doc map[string]json.RawMessage) (v T, unknown, dropped []string, problems []core.FieldError) {
	v, unknown, dropped, _, problems = loadAs(s, doc, false)
	return v, unknown, dropped, problems
}

// loadAs is load, lenient as decodeAs is: a stale value reads as the default, its problem in
// stale.
func loadAs[T core.Settings](s Spec[T], doc map[string]json.RawMessage, lenient bool) (
	v T, unknown, dropped []string, stale, problems []core.FieldError,
) {
	v, unknown, dropped, stale, problems = decodeAs(s, doc, lenient)
	failed := make(map[string]bool, len(problems))
	for _, p := range problems {
		failed[core.SettingKey(p.Field())] = true
	}
	for _, p := range fieldErrors(s, v, v.Validate()) {
		if p.Field() == "" || !failed[core.SettingKey(p.Field())] {
			problems = append(problems, p)
		}
	}
	return v, unknown, dropped, stale, problems
}

// fieldErrors flattens v's Validate error into FieldErrors. A FieldError naming a key the spec
// doesn't have (or an item or item field its records setting doesn't, by field or by position
// in v), and any other error, become group-level errors (Field "").
func fieldErrors[T core.Settings](s Spec[T], v T, err error) []core.FieldError {
	infos := make([]FieldInfo, len(s.Fields))
	counts := make(map[string]int)
	for i, f := range s.Fields {
		infos[i] = f.Info()
		if c, ok := f.(interface{ count(v *T) int }); ok {
			counts[infos[i].Key] = c.count(&v)
		}
	}
	known := func(name string) bool {
		if _, ok := lookup(infos, name); !ok {
			return false
		}
		key, n, _, isItem := core.SplitItemField(name)
		return !isItem || n <= counts[key]
	}
	var out []core.FieldError
	var walk func(err error)
	walk = func(err error) {
		var joined interface{ Unwrap() []error }
		var fe core.FieldError
		switch {
		case err == nil:
		case errors.As(err, &joined):
			for _, e := range joined.Unwrap() {
				walk(e)
			}
		case errors.As(err, &fe) && known(fe.Field()):
			out = append(out, fe)
		default:
			out = append(out, core.TextError(err.Error()))
		}
	}
	walk(err)
	return out
}

// patch returns doc with the keys of values replaced; every other key, unknown ones included,
// is kept.
func patch(doc, values map[string]json.RawMessage) map[string]json.RawMessage {
	out := maps.Clone(doc)
	if out == nil {
		out = make(map[string]json.RawMessage, len(values))
	}
	maps.Copy(out, values)
	return out
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

func encodeJSON[V any](v V) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode %T: %w", v, err)
	}
	return b, nil
}

// unmarshal reads raw into a V, refusing null (which json.Unmarshal accepts as "no change").
func unmarshal[V any](raw json.RawMessage, bad error) (V, error) {
	var v V
	if isNull(raw) || json.Unmarshal(raw, &v) != nil {
		var zero V
		return zero, bad
	}
	return v, nil
}

func decodeBool(_ FieldInfo, raw json.RawMessage) (bool, error) {
	return unmarshal[bool](raw, core.ErrNotBool(""))
}

func decodeInt(_ FieldInfo, raw json.RawMessage) (int, error) {
	return unmarshal[int](raw, core.ErrNotInt(""))
}

// encodeDuration writes duration.Format's text ("1d", "1h30m").
func encodeDuration(d time.Duration) (json.RawMessage, error) {
	return encodeJSON(duration.Format(d))
}

// decodeDuration reads duration.Parse's syntax, so Go's form ("1h0m0s"), which documents
// written before the d and w units hold, reads too.
func decodeDuration(_ FieldInfo, raw json.RawMessage) (time.Duration, error) {
	s, err := unmarshal[string](raw, core.ErrNotDuration(""))
	if err != nil {
		return 0, err
	}
	d, err := duration.Parse(s)
	if err != nil {
		return 0, core.ErrNotDuration("")
	}
	return d, nil
}

func decodeString(info FieldInfo, raw json.RawMessage) (string, error) {
	s, err := unmarshal[string](raw, core.ErrNotString(""))
	if err != nil {
		return "", err
	}
	return cleanString(info, s)
}

// cleanString is s as the string field info keeps it, or why it can't.
func cleanString(info FieldInfo, s string) (string, error) {
	if info.words {
		s = cleanWords(s)
	}
	if err := checkString(info, s); err != nil {
		return "", err
	}
	return s, nil
}

// cleanWords is s's words, each once in the order they first come, one space between them
// (Opts.Words).
func cleanWords(s string) string {
	words := strings.Fields(s)
	seen := make(map[string]bool, len(words))
	return strings.Join(slices.DeleteFunc(words, func(w string) bool {
		again := seen[w]
		seen[w] = true
		return again
	}), " ")
}

// checkString applies a string field's Optional and MaxLen, and refuses control characters
// (JSONB can't store NUL) except newline and tab, which a message text may need, and whitespace
// at either end, which ParseText trims: every stored string reads back from its text unchanged.
func checkString(info FieldInfo, s string) error {
	switch {
	case s == "" && info.Optional:
		return nil
	case s == "":
		return core.ErrUnset("")
	case strings.TrimSpace(s) == "":
		return core.ErrBlank("")
	}
	if info.MaxLen > 0 && utf8.RuneCountInString(s) > info.MaxLen {
		return core.ErrTooLong("", info.MaxLen)
	}
	if strings.ContainsFunc(s, func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\t' }) {
		return core.ErrControl("")
	}
	if strings.TrimSpace(s) != s {
		return core.ErrPadded("")
	}
	return nil
}

func encodeEnum[E ~string](v E) (json.RawMessage, error) { return encodeJSON(string(v)) }

func decodeEnum[E ~string](info FieldInfo, raw json.RawMessage) (E, error) {
	s, err := unmarshal[string](raw, core.ErrNotString(""))
	if err != nil {
		return "", err
	}
	if err := checkEnum(info, s); err != nil {
		if info.staleAsDefault {
			return "", staleValue{err}
		}
		return "", err
	}
	return E(s), nil
}

// checkEnum accepts one of the field's choices; the error lists them as a ValueRef, so the
// dashboard shows their labels.
func checkEnum(info FieldInfo, s string) error {
	values := make([]string, len(info.Choices))
	for i, c := range info.Choices {
		values[i] = c.Value
	}
	if slices.Contains(values, s) {
		return nil
	}
	return core.ErrNotChoice(info.Key, values...)
}

func encodeID(id snowflake.ID) (json.RawMessage, error) {
	if id == 0 {
		return json.RawMessage("null"), nil
	}
	return encodeJSON(id.String())
}

func decodeID(_ FieldInfo, raw json.RawMessage) (snowflake.ID, error) {
	if isNull(raw) {
		return 0, nil
	}
	s, err := unmarshal[string](raw, core.ErrNotIDOrNull(""))
	if err != nil {
		return 0, err
	}
	return parseID(s, false)
}

func encodeIDs(ids []snowflake.ID) (json.RawMessage, error) {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return encodeJSON(out)
}

// decodeIDs reads a list; an empty one or null is nil (unset), so snapshots compare equal to
// defaults and null clears a list as it clears an ID.
func decodeIDs(_ FieldInfo, raw json.RawMessage) ([]snowflake.ID, error) {
	if isNull(raw) {
		return nil, nil
	}
	ss, err := unmarshal[[]string](raw, core.ErrNotIDList(""))
	if err != nil || len(ss) == 0 {
		return nil, err
	}
	ids := make([]snowflake.ID, len(ss))
	for i, s := range ss {
		if ids[i], err = parseID(s, true); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// maxName bounds one name of a Names list.
const maxName = 64

func encodeNames(names []string) (json.RawMessage, error) {
	if names == nil {
		names = []string{}
	}
	return encodeJSON(names)
}

// decodeNames reads a list of names; an empty one or null is nil (unset), as for IDs.
func decodeNames(_ FieldInfo, raw json.RawMessage) ([]string, error) {
	if isNull(raw) {
		return nil, nil
	}
	ss, err := unmarshal[[]string](raw, core.ErrNotNameList(""))
	if err != nil || len(ss) == 0 {
		return nil, err
	}
	for _, s := range ss {
		if err := checkName(s); err != nil {
			return nil, err
		}
	}
	return ss, nil
}

// checkName accepts a name of a Names list: [a-z0-9_.-], 1 to maxName characters.
func checkName(s string) error {
	if s == "" || len(s) > maxName || strings.ContainsFunc(s, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' && c != '.'
	}) {
		return core.ErrListNotName("", s)
	}
	return nil
}

// parseID reads a decimal ID, one of a list when inList. 0 isn't one (unset is null, or a
// shorter list), nor is anything above math.MaxInt64, which the database's BIGINT can't hold.
func parseID(s string, inList bool) (snowflake.ID, error) {
	n, err := strconv.ParseUint(s, 10, 64)
	if err == nil && n > 0 && n <= math.MaxInt64 {
		return snowflake.ID(n), nil
	}
	if inList {
		return 0, core.ErrListNotID("", s)
	}
	return 0, core.ErrNotID("", s)
}
