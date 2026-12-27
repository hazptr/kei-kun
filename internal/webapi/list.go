package webapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/disgoorg/snowflake/v2"
)

// The list conventions of ADR 0013 §3: keyset pages (Page) continued by an opaque cursor, a
// bounded page size, and the answer to a query that ran past db.ReadTimeout.

// Page sizes: what ?limit= may ask for, and what a list returns without it.
const (
	DefaultLimit = 50
	MaxLimit     = 100
)

// MaxText is the longest text filter (q) a list takes, in characters.
const MaxText = 100

// maxCursor bounds a cursor's length: Cursor refuses to write a longer one and DecodeCursor to
// read it. A key is a few numbers, a short string or a time: well under this.
const maxCursor = 512

// ErrTooBroad is 422 too_broad: a query ran past db.ReadTimeout. The dashboard answers a
// db.ErrReadTimeout with it; a handler may return it for the same reason.
var ErrTooBroad = &Error{Status: http.StatusUnprocessableEntity, Code: CodeTooBroad}

// Cursor encodes a position, the last row's sort key (a struct of numbers, strings and times),
// as base64url JSON of at most 512 characters. A cursor is a position only: every filter is
// applied again, so an edited one shows another page of the same rows, never more.
//
// A key that doesn't encode (a string that isn't valid UTF-8, a time outside years 0 to 9999, a
// type JSON can't hold) or encodes too long is a bug in the endpoint: Cursor panics, and the
// dashboard's recover answers 500.
func Cursor(key any) string {
	b, err := json.Marshal(key, json.Deterministic(true))
	if err != nil {
		panic(fmt.Sprintf("webapi: cursor key %T doesn't encode: %v", key, err)) //nolint:forbidigo // an endpoint bug, see above
	}
	c := base64.RawURLEncoding.EncodeToString(b)
	if len(c) > maxCursor {
		panic(fmt.Sprintf("webapi: cursor key %T encodes to %d characters, over %d", key, len(c), maxCursor)) //nolint:forbidigo // an endpoint bug, see above
	}
	return c
}

// DecodeCursor reads a cursor made by Cursor into key, a non-nil pointer to the key type (anything
// else is an endpoint bug, and panics). Anything Cursor wouldn't have written for that type
// (empty, too long, not base64url, not JSON, another shape, a member missing, unknown or out of
// order) is 400 bad_cursor; key's contents are then unspecified.
func DecodeCursor(s string, key any) error {
	if v := reflect.ValueOf(key); v.Kind() != reflect.Pointer || v.IsNil() {
		panic(fmt.Sprintf("webapi: cursor key %T is not a non-nil pointer", key)) //nolint:forbidigo // an endpoint bug, see above
	}
	bad := &Error{Status: http.StatusBadRequest, Code: CodeBadCursor}
	if s == "" || len(s) > maxCursor {
		return bad
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return bad
	}
	if json.Unmarshal(b, key, json.RejectUnknownMembers(true)) != nil {
		return bad
	}
	// Only Cursor's own encoding is accepted: re-encoding catches missing members, nulls,
	// spacing and order, which decoding alone lets through.
	again, err := json.Marshal(key, json.Deterministic(true))
	if err != nil || !bytes.Equal(again, b) {
		return bad
	}
	return nil
}

// Limit reads ?limit=, the page size: DefaultLimit when absent, else 1 to MaxLimit written in
// plain digits, given once. Anything else is 400 bad_request.
func Limit(r *http.Request) (int, error) {
	vals, ok := r.URL.Query()["limit"]
	if !ok {
		return DefaultLimit, nil
	}
	bad := &Error{Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: MsgBadLimit(MaxLimit)}
	if len(vals) != 1 || !digits(vals[0]) || len(vals[0]) > len(strconv.Itoa(MaxLimit)) {
		return 0, bad
	}
	n, err := strconv.Atoi(vals[0])
	if err != nil || n < 1 || n > MaxLimit {
		return 0, bad
	}
	return n, nil
}

// digits reports whether s is one or more ASCII digits: no sign, no space.
func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// maxParamName bounds an unknown parameter's name echoed back in the error: the rest is cut.
const maxParamName = 64

// Params refuses a query that doesn't parse, whose broken part the other readers here would take as absent,
// and a parameter that isn't one of allowed: 400 bad_request, naming the parameter.
func Params(r *http.Request, allowed ...string) error {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return &Error{Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: MsgBadQuery()}
	}
	for _, name := range slices.Sorted(maps.Keys(q)) {
		if !slices.Contains(allowed, name) {
			return &Error{Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: MsgUnknownParam(capName(name))}
		}
	}
	return nil
}

// capName is name cut to maxParamName characters, with "…" if anything was cut.
func capName(name string) string {
	if utf8.RuneCountInString(name) <= maxParamName {
		return name
	}
	return string([]rune(name)[:maxParamName]) + "…"
}

// Text reads the text filter name (q): trimmed, valid UTF-8, 1 to MaxText characters, no
// control characters (NUL included, which Postgres refuses in text), given once. Absent, it is "" and false; anything else is 400 bad_request. Escaping for ILIKE is the
// query's.
func Text(r *http.Request, name string) (string, bool, error) {
	vals, ok := r.URL.Query()[name]
	if !ok {
		return "", false, nil
	}
	var s string
	if len(vals) == 1 {
		s = strings.TrimSpace(vals[0])
	}
	if len(vals) != 1 || s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > MaxText ||
		strings.ContainsFunc(s, unicode.IsControl) {
		return "", false, &Error{
			Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: MsgBadText(MaxText),
		}
	}
	return s, true, nil
}

// Once refuses each of names given more than once: 400 bad_request naming it.
func Once(r *http.Request, names ...string) error {
	q := r.URL.Query()
	for _, name := range names {
		if len(q[name]) > 1 {
			return BadParam(name)
		}
	}
	return nil
}

// Range reads ?from= and ?to=, RFC 3339 times, from before to; nil for one that is absent.
func Range(r *http.Request) (from, to *time.Time, err error) {
	q := r.URL.Query()
	for _, p := range []struct {
		name string
		to   **time.Time
	}{{"from", &from}, {"to", &to}} {
		if !q.Has(p.name) {
			continue
		}
		t, err := time.Parse(time.RFC3339, q.Get(p.name))
		if err != nil {
			return nil, nil, BadParam(p.name)
		}
		*p.to = &t
	}
	if from != nil && to != nil && !from.Before(*to) {
		return nil, nil, &Error{Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: MsgBadRange()}
	}
	return from, to, nil
}

// ID reads the ID parameter name, given once; 0 when absent.
func ID(r *http.Request, name string) (snowflake.ID, error) {
	vals, ok := r.URL.Query()[name]
	if !ok {
		return 0, nil
	}
	id, ok := parseID(vals[0])
	if len(vals) != 1 || !ok {
		return 0, BadParam(name)
	}
	return id, nil
}

// maxIDValues bounds how many values of an ID parameter are read at all, repeats included.
const maxIDValues = 100

// IDs reads the repeatable ID parameter name: repeats dropped, at most most of them; nil when absent.
func IDs(r *http.Request, name string, most int) ([]snowflake.ID, error) {
	tooMany := &Error{Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: MsgTooManyIDs(most, name)}
	vals := r.URL.Query()[name]
	if len(vals) > maxIDValues {
		return nil, tooMany
	}
	var out []snowflake.ID
	for _, v := range vals {
		id, ok := parseID(v)
		if !ok {
			return nil, BadParam(name)
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if len(out) > most {
		return nil, tooMany
	}
	return out, nil
}

// PathID reads the path's ID name ("user" for {user}); 404 not_found for anything else.
func PathID(r *http.Request, name string) (snowflake.ID, error) {
	id, ok := parseID(r.PathValue(name))
	if !ok {
		return 0, NotFound()
	}
	return id, nil
}

// PathNumber reads the path's row number name, plain digits above 0; 404 not_found for anything else.
func PathNumber(r *http.Request, name string) (int64, error) {
	id, err := PathID(r, name)
	return int64(id), err //nolint:gosec // parseID keeps it within an int64
}

// parseID reads a snowflake in decimal: not 0, and within the BIGINT it is stored as (db.ID64).
func parseID(v string) (snowflake.ID, bool) {
	n, err := strconv.ParseUint(v, 10, 63)
	return snowflake.ID(n), err == nil && n != 0
}
