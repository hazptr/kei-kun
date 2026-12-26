package apicli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// object is a request, or an object in it, whose values are Go values, objects and the answer's JSON as it
// came.
type object = map[string]any

// body is the command's request: for an edit what the bot answered, else the defaults, then what was given.
func (c *client) body(ctx context.Context, cmd *Command, l *line, before []byte) (object, error) {
	m := object{}
	if before != nil {
		var answer map[string]jsontext.Value
		if err := json.Unmarshal(before, &answer); err != nil {
			return nil, fmt.Errorf("read %s: %w", cmd.Read, err)
		}
		fillIn(cmd.Fields, m, answer)
	} else if err := defaults(cmd.Fields, m); err != nil {
		return nil, err
	}
	for i := range cmd.Fields { // a version that may be left out goes with its field alone
		if f := &cmd.Fields[i]; f.Base && f.Optional && !slices.ContainsFunc(l.set, func(g given) bool { return g.path[0] == baseOf(f.Name) }) {
			delete(m, f.Name)
		}
	}
	// An object before the fields in it, whichever was written first.
	slices.SortStableFunc(l.set, func(a, b given) int { return len(a.path) - len(b.path) })
	stdin := cmd.Upload > 0 // it is the file
	for _, g := range l.set {
		if g.value == "-" && stdin {
			return nil, usagef("- reads standard input, once a command")
		}
		stdin = stdin || g.value == "-"
		v, err := c.given(ctx, cmd, g)
		if err == nil {
			err = put(m, g.path, v, l.set)
		}
		if err != nil {
			return nil, fmt.Errorf("--%s: %w", g.names()[0], err)
		}
	}
	if names := missing(cmd.Fields, m); names != nil {
		return nil, usagef("missing --%s", strings.Join(names, ", --"))
	}
	return m, nil
}

// fillIn copies an edit's fields from the answer.
func fillIn(fields []Field, m object, answer map[string]jsontext.Value) {
	for i := range fields {
		f := &fields[i]
		if v, ok := answer[f.From]; ok && f.From != "" {
			m[f.Name] = v
		} else if f.Kind == KindGroup {
			sub := object{}
			fillIn(f.Fields, sub, answer)
			m[f.Name] = sub
		}
	}
}

// defaults sets the fields that have one.
func defaults(fields []Field, m object) error {
	for i := range fields {
		f := &fields[i]
		switch {
		case f.Default == Random:
			var b [16]byte
			_, _ = rand.Read(b[:]) // it never fails
			m[f.Name] = hex.EncodeToString(b[:])
		case f.Default != "":
			v, err := plainValue(f, f.Default)
			if err != nil {
				return fmt.Errorf("default of %s: %w", f.Name, err)
			}
			m[f.Name] = v
		case f.Kind == KindGroup:
			sub := object{}
			if err := defaults(f.Fields, sub); err != nil {
				return err
			}
			m[f.Name] = sub
		}
	}
	return nil
}

// given is g's JSON value.
func (c *client) given(ctx context.Context, cmd *Command, g given) (any, error) {
	switch {
	case g.value == "" && cmd.Read == "" && g.field.Kind == KindText && !g.field.List && (g.field.Default == "" || g.field.Default == Random):
		// Also what a variable that isn't set gives, and none may mean more: no end, every message.
		return nil, usagef("it is empty: leave it out for none")
	case g.value == "-":
		text, err := c.stdin()
		if err != nil {
			return nil, err
		}
		g.value = text
	case g.value == "null" && !g.inline && g.field.Kind == KindText && !g.field.Null && !g.field.List:
		return nil, usagef("write '' to clear it, or --%s=null for the word", g.names()[0])
	}
	v, err := c.value(ctx, g.field, g.value)
	if err == nil {
		err = wholeRows(g.field, v)
	}
	return v, err
}

// wholeRows refuses a list of objects one of which lacks something: the object replaces the one there is.
func wholeRows(f *Field, v any) error {
	raw, ok := v.(jsontext.Value)
	if !ok || len(f.Rows) == 0 {
		return nil
	}
	var list []map[string]jsontext.Value
	if json.Unmarshal(raw, &list) != nil {
		return usagef("not a list of objects")
	}
	for i, row := range list {
		for _, name := range f.Rows {
			if _, there := row[name]; !there {
				return usagef("%s: missing in object %d, which replaces the whole one; write [] for none", name, i+1)
			}
		}
	}
	return nil
}

// put sets the value at path, making the objects on the way. One of them that was given too (set) has to
// be an object without that field: nothing that was typed is lost.
func put(m object, path []string, v any, set []given) error {
	last, whole := len(path)-1, false
	for i, name := range path[:last] {
		whole = whole || slices.ContainsFunc(set, func(g given) bool { return slices.Equal(g.path, path[:i+1]) })
		next, ok := asObject(m[name])
		if !ok {
			raw, isRaw := m[name].(jsontext.Value)
			if isRaw && (whole || raw.Kind() != 'n') {
				return usagef("%s is given as null or no object", kebab(name))
			}
			next = object{}
		}
		m[name] = next
		m = next
	}
	if _, there := m[path[last]]; whole && there {
		return usagef("given in the object too")
	}
	m[path[last]] = v
	return nil
}

// asObject is v as an object to set fields in; false for anything else.
func asObject(v any) (object, bool) {
	if m, ok := v.(object); ok {
		return m, true
	}
	raw, _ := v.(jsontext.Value)
	var fields map[string]jsontext.Value
	if raw.Kind() != '{' || json.Unmarshal(raw, &fields) != nil {
		return nil, false
	}
	m := object{}
	for k, field := range fields {
		m[k] = field
	}
	return m, true
}

// missing are the numbers, IDs and times m lacks and the API would read as 0.
func missing(fields []Field, m object) []string {
	var out []string
	for i := range fields {
		f := &fields[i]
		v, ok := m[f.Name]
		if f.needed() && !ok {
			out = append(out, kebab(f.Name))
		}
		if sub, isObject := asObject(v); isObject {
			out = append(out, missing(f.Fields, sub)...)
		}
	}
	return out
}

// maxInput is the most that is read from standard input, far over what the API takes as JSON.
const maxInput = 1 << 20

// stdin is the text on standard input, without the line end a file ends with.
func (c *client) stdin() (string, error) {
	b, err := c.input(maxInput)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r"), nil
}

// input is all of standard input, at most limit bytes; none is an error.
func (c *client) input(limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(c.in, limit+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("read standard input: %w", err)
	case int64(len(b)) > limit:
		return nil, fmt.Errorf("standard input over %s", sizeOf(limit))
	case len(bytes.TrimSpace(b)) == 0:
		return nil, usagef("nothing on standard input (docker exec needs -i); for an empty text give ''")
	}
	return b, nil
}

// sizeOf is limit in words.
func sizeOf(limit int64) string {
	if limit < 1<<20 {
		return fmt.Sprintf("%d KiB", limit>>10)
	}
	return fmt.Sprintf("%d MiB", limit>>20)
}

// idKind is what an ID called name is of: a channel, a role or a member; "" for something else.
func idKind(name string) string {
	name = strings.ToLower(name)
	switch {
	case strings.Contains(name, "role"):
		return kindRole
	case strings.Contains(name, "member"), strings.Contains(name, "user"):
		return kindMember
	case strings.Contains(name, "channel"):
		return kindChannel
	}
	return ""
}

// value is s as f's JSON value, names of channels and roles looked up.
func (c *client) value(ctx context.Context, f *Field, s string) (any, error) {
	if f.Kind != KindID || s == "" {
		return plainValue(f, s)
	}
	words := []string{s}
	if f.List {
		words = strings.Split(s, ",")
	}
	kind := idKind(f.Name)
	if kind == "" && !strings.HasPrefix(f.Name, "id") { // "onlyIn"
		kind = kindChannel
	}
	for i, item := range words {
		id, err := c.id(ctx, kind, strings.TrimSpace(item))
		if err != nil {
			return nil, err
		}
		words[i] = id
	}
	return plainValue(f, strings.Join(words, ","))
}

// plainValue is s as f's JSON value; null is no items for a list. An empty value clears only a text: it is
// also what a variable that isn't set gives, and a list without items often means everyone.
func plainValue(f *Field, s string) (any, error) {
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) { // the API would drop it
		return nil, usagef("not UTF-8 text")
	}
	switch {
	case s == "" && f.Kind != KindText && (f.List || f.Null || f.Kind == KindJSON):
		return nil, usagef("it is empty: write null to clear it")
	case f.List && s == "null":
		return []any{}, nil
	case f.List:
		return items(f.Kind, s)
	case f.Null && s == "null":
		return jsontext.Value("null"), nil
	}
	return scalar(f.Kind, s)
}

// items are the values of kind k that s has, separated by commas.
func items(k Kind, s string) (any, error) {
	var out []any
	for item := range strings.SplitSeq(s, ",") {
		v, err := scalar(k, strings.TrimSpace(item))
		if err == nil && v == "" {
			err = usagef("an empty item in %q", s)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func scalar(k Kind, s string) (any, error) {
	switch k {
	case KindNumber:
		base, digits := 10, s
		if colour, ok := strings.CutPrefix(s, "0x"); ok {
			base, digits = 16, colour
		}
		n, err := strconv.ParseInt(digits, base, 64)
		if err != nil {
			return nil, usagef("%q is no number", s)
		}
		return n, nil
	case KindID:
		if n, err := strconv.ParseUint(s, 10, 63); err != nil || n == 0 {
			return nil, usagef("%q is no ID", s)
		}
	case KindSwitch:
		if !slices.Contains([]string{"true", "false"}, s) {
			return nil, usagef("%q is neither true nor false", s)
		}
		return s == "true", nil
	case KindJSON:
		if v := jsontext.Value(s); v.IsValid() {
			return v, nil
		}
		return nil, usagef("not JSON")
	case KindText, KindTime, KindSecret, KindGroup: // the API reads a time; a group is never given
	}
	return s, nil
}
