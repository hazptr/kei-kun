package webapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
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
var ErrTooBroad = &Error{Status: http.StatusUnprocessableEntity, Code: CodeTooBroad, Msg: "Too broad. Narrow the search."}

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
	bad := &Error{Status: http.StatusBadRequest, Code: CodeBadCursor, Msg: "Invalid cursor."}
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
	bad := &Error{Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: "Limit must be 1 to " + strconv.Itoa(MaxLimit) + "."}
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

// Params refuses a query parameter that isn't one of allowed: 400 bad_request naming it.
func Params(r *http.Request, allowed ...string) error {
	for name := range r.URL.Query() {
		if !slices.Contains(allowed, name) {
			return &Error{Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: "Unknown parameter: " + name + "."}
		}
	}
	return nil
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
			Status: http.StatusBadRequest, Code: CodeBadRequest, Msg: "Search must be 1 to " + strconv.Itoa(MaxText) + " characters.",
		}
	}
	return s, true, nil
}
