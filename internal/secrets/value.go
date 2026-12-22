package secrets

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
)

// mask is what a Value shows of itself.
const mask = "[redacted]"

// Value is a secret's text. It prints, logs and marshals as "[redacted]"; only Reveal gives the
// text. The zero Value is empty. The text sits behind a pointer, so printing a struct that holds a
// Value shows an address where fmt can't call its methods.
type Value struct {
	text *string
}

// NewValue wraps s.
func NewValue(s string) Value { return Value{text: &s} }

// Reveal is the secret's text. Only the client that sends it calls this (a test checks who does).
func (v Value) Reveal() string {
	if v.text == nil {
		return ""
	}
	return *v.text
}

// Empty reports whether v holds no text.
func (v Value) Empty() bool { return v.text == nil || *v.text == "" }

// Equal reports whether v and o hold the same text, in time that doesn't depend on where they
// differ.
func (v Value) Equal(o Value) bool {
	return subtle.ConstantTimeCompare([]byte(v.Reveal()), []byte(o.Reveal())) == 1
}

// String implements fmt.Stringer.
func (Value) String() string { return mask }

// GoString implements fmt.GoStringer (%#v).
func (Value) GoString() string { return mask }

// Format implements fmt.Formatter, so no verb reaches the text.
func (Value) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(mask)) // fmt has nowhere to report it
}

// LogValue implements slog.LogValuer.
func (Value) LogValue() slog.Value { return slog.StringValue(mask) }

// MarshalJSON implements json.Marshaler.
func (Value) MarshalJSON() ([]byte, error) { return []byte(`"` + mask + `"`), nil }

// MarshalText implements encoding.TextMarshaler.
func (Value) MarshalText() ([]byte, error) { return []byte(mask), nil }

// errNotString is a JSON value that isn't a string; it never quotes the input.
var errNotString = errors.New("not a string")

// UnmarshalJSON implements json.Unmarshaler: a request that carries a secret decodes straight into
// a Value.
func (v *Value) UnmarshalJSON(b []byte) error {
	var s *string
	if err := json.Unmarshal(b, &s); err != nil || s == nil {
		return errNotString
	}
	v.text = s
	return nil
}

// Len is the text's length in bytes.
func (v Value) Len() int { return len(v.Reveal()) }

// Match reports whether re matches the text.
func (v Value) Match(re *regexp.Regexp) bool { return re.MatchString(v.Reveal()) }
