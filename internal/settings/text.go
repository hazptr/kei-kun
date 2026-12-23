package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
)

// ParseText turns a text value (a CLI argument, form input) into a document value by kind: IDs
// decimal, lists comma- or space-separated, durations as duration.Parse reads them ("90s",
// "1h30m", "1w2d"), bools as strconv.ParseBool reads them, enums one of the values, strings as
// they are, records as Records describes ("warn duration=0; timeout duration=10m", values
// possibly single-quoted, a record field not given taking its zero value). The text is trimmed first, strings included (a
// stored string never starts or ends with whitespace), and a string of words cleaned (Opts.Words). "" unsets an ID, a list, a records value
// or an Optional string, and is an error for any other kind. Errors are core.FieldErrors naming
// f.Key, or a record field of it (core.ItemField); records report their first problem.
func ParseText(f FieldInfo, s string) (json.RawMessage, error) {
	raw, err := parseText(f, s)
	if err != nil {
		return nil, fieldError(f.Key, err)
	}
	return raw, nil
}

func parseText(f FieldInfo, s string) (json.RawMessage, error) {
	s = strings.TrimSpace(s)
	switch f.Kind {
	case KindBool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return nil, core.ErrNotBool("")
		}
		return encodeJSON(b)
	case KindInt:
		n, err := strconv.Atoi(s)
		if err != nil {
			return nil, core.ErrNotInt("")
		}
		return encodeJSON(n)
	case KindDuration:
		d, err := duration.Parse(s)
		if err != nil {
			return nil, core.ErrNotDuration("")
		}
		return encodeDuration(d)
	case KindString:
		return parseStringText(f, s)
	case KindEnum:
		if err := checkEnum(f, s); err != nil {
			return nil, err
		}
		return encodeJSON(s)
	case KindChannel, KindRole:
		return parseIDText(s)
	case KindChannels, KindRoles:
		return parseIDsText(s)
	case KindNames:
		return parseNamesText(s)
	case KindRecords:
		return parseRecordsText(f, s)
	default:
		return nil, fmt.Errorf("unknown kind %q", f.Kind)
	}
}

func parseStringText(f FieldInfo, s string) (json.RawMessage, error) {
	s, err := cleanString(f, s)
	if err != nil {
		return nil, err
	}
	return encodeJSON(s)
}

func parseIDText(s string) (json.RawMessage, error) {
	if s == "" {
		return encodeID(0)
	}
	id, err := parseID(s, false)
	if err != nil {
		return nil, err
	}
	return encodeID(id)
}

func parseIDsText(s string) (json.RawMessage, error) {
	parts := strings.FieldsFunc(s, func(c rune) bool { return c == ',' || unicode.IsSpace(c) })
	ids := make([]snowflake.ID, len(parts))
	for i, p := range parts {
		id, err := parseID(p, true)
		if err != nil {
			return nil, err
		}
		ids[i] = id
	}
	return encodeIDs(ids)
}

func parseNamesText(s string) (json.RawMessage, error) {
	parts := strings.FieldsFunc(s, func(c rune) bool { return c == ',' || unicode.IsSpace(c) })
	for _, p := range parts {
		if err := checkName(p); err != nil {
			return nil, err
		}
	}
	return encodeNames(parts)
}

// FormatText is ParseText's inverse: a document value as the text ParseText reads back to the
// same value. IDs are decimal, lists comma-separated without spaces, durations as
// duration.Format writes them ("1d", "1h30m"), bools "true" or "false", strings as they are
// (quotes, backslashes, newlines and tabs included), records with every record field in
// declared order, values quoted where needed ("warn duration=0; timeout duration=10m",
// "'https://example.org/index.json' link=apk"); an unset ID or list, no records and
// an empty string are "". Quoting the text for a shell is the caller's. A value that doesn't decode for f is a
// core.FieldError naming f.Key, as decoding the document reports it.
func FormatText(f FieldInfo, raw json.RawMessage) (string, error) {
	s, err := formatText(f, raw)
	if err != nil {
		return "", fieldError(f.Key, err)
	}
	return s, nil
}

func formatText(f FieldInfo, raw json.RawMessage) (string, error) {
	switch f.Kind {
	case KindBool:
		b, err := decodeBool(f, raw)
		return strconv.FormatBool(b), err
	case KindInt:
		n, err := decodeInt(f, raw)
		return strconv.Itoa(n), err
	case KindDuration:
		d, err := decodeDuration(f, raw)
		return duration.Format(d), err
	case KindString:
		return decodeString(f, raw)
	case KindEnum:
		s, err := decodeEnum[string](f, raw)
		return s, err
	case KindChannel, KindRole:
		id, err := decodeID(f, raw)
		if err != nil || id == 0 {
			return "", err
		}
		return id.String(), nil
	case KindChannels, KindRoles:
		ids, err := decodeIDs(f, raw)
		parts := make([]string, len(ids))
		for i, id := range ids {
			parts[i] = id.String()
		}
		return strings.Join(parts, ","), err
	case KindNames:
		names, err := decodeNames(f, raw)
		return strings.Join(names, ","), err
	case KindRecords:
		return formatRecordsText(f, raw)
	default:
		return "", fmt.Errorf("unknown kind %q", f.Kind)
	}
}

// SameValue reports whether a and b are the same value of f: equal once decoded, however
// written ("36h0m0s" and "1d12h", "60m" and "1h"; records record by record, in order, keys no
// record field knows aside), or, when either doesn't decode for f, the
// same JSON. Writes and editors compare stored values with it, so a value written in an older
// form is never a change by itself.
func SameValue(f FieldInfo, a, b json.RawMessage) bool {
	ta, errA := formatText(f, a)
	tb, errB := formatText(f, b)
	if errA == nil && errB == nil {
		return ta == tb
	}
	return bytes.Equal(compact(a), compact(b))
}
