package settings

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hazptr/kei-kun/internal/core"
)

// formatRecordsText is a records value as text: records joined by "; ", each its first field
// bare and every other as field=value, in f.Items' order; no records is "". A value is quoted
// (quoteText) when it needs to be, and the first field's always when it is a string, so it can't
// read as field=value.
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
			if i == 0 && item.Kind == KindString || needsQuotes(text) {
				text = quoteText(text)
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

// needsQuotes reports whether a value must be quoted to read back: empty, or holding whitespace
// or a character the text form gives a meaning (";", "=", "'", "\") or may later ('"').
func needsQuotes(s string) bool {
	return s == "" || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`;='"\`, r) })
}

// quoteText is s single-quoted, its quotes and backslashes escaped.
func quoteText(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// parseRecordsText reads formatRecordsText's form: records separated by ";" (empty ones
// skipped), words by whitespace, both outside quotes only (lexRecord); a word starting with a
// quote, or the first word when it isn't field=value, is the first field's value, every other
// word is field=value; a field not given takes its zero value. The first problem is returned.
func parseRecordsText(f FieldInfo, s string) (json.RawMessage, error) {
	objs := []map[string]json.RawMessage{}
	for rest := s; rest != ""; {
		n := len(objs) + 1
		words, next, err := lexRecord(core.Item(f.Key, n), rest)
		if err != nil {
			return nil, err
		}
		rest = next
		if len(words) == 0 {
			continue
		}
		obj, err := parseRecordText(f, n, words)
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

// parseRecordText reads record n's words: a quoted first-field word, or a bare first word, is the
// first field's value; every other is field=value.
func parseRecordText(f FieldInfo, n int, words []recordWord) (map[string]json.RawMessage, error) {
	obj := make(map[string]json.RawMessage, len(words))
	for w, word := range words {
		name := word.name
		switch {
		case len(f.Items) > 0 && (word.quoted && !word.assignment || !word.assignment && w == 0):
			name = f.Items[0].Key
		case !word.assignment || name == "":
			return nil, core.ErrNotAssignment(core.Item(f.Key, n), shorten(word.text))
		case !validName(name, '_'):
			return nil, core.ErrNeedsQuotes(core.Item(f.Key, n), shorten(word.text))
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
		raw, err := parseText(item, word.value)
		if err != nil {
			return nil, fieldError(item.Key, err)
		}
		obj[name] = raw
	}
	return obj, nil
}

// recordWord is one word of a record's text.
type recordWord struct {
	text       string // as written, for messages
	assignment bool   // field=value
	name       string // the field, when assignment
	value      string // unquoted
	quoted     bool   // the value was quoted
}

// lexRecord reads one record's words from s, up to a ";" outside quotes, and returns the text
// after it. Whitespace separates words outside quotes. A word starting with "'" is a quoted
// value; any other is field=value, split at its first "=", or a bare value; a value after "="
// may be quoted. Inside quotes "\'" is a quote and "\\" a backslash; any other backslash, and
// a quote or backslash outside quotes, is literal. A word or value starting with a double quote
// is core.ErrDoubleQuote: the text form keeps it free. A quote left open is
// core.ErrUnterminatedQuote, a word going on after its closing quote core.ErrAfterQuote, all
// named name (the record's core.Item).
func lexRecord(name, s string) (words []recordWord, rest string, err error) {
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == ';':
			return words, s[i+1:], nil
		case unicode.IsSpace(r):
			i += size
			continue
		}
		word, next, err := lexWord(name, s, i)
		if err != nil {
			return nil, "", err
		}
		words = append(words, word)
		i = next
	}
	return words, "", nil
}

// lexWord reads the word starting at s[start], as lexRecord describes, and returns where it ends.
func lexWord(name, s string, start int) (recordWord, int, error) {
	end := wordEnd(s, start)
	var w recordWord
	valueAt := start
	if s[start] != '\'' {
		eq := strings.IndexByte(s[start:end], '=')
		if eq >= 0 {
			w.assignment, w.name = true, s[start:start+eq]
			valueAt = start + eq + 1
		}
		if valueAt < end && s[valueAt] == '"' {
			return recordWord{}, 0, core.ErrDoubleQuote(name, shorten(s[start:end]))
		}
		if valueAt == end || s[valueAt] != '\'' {
			w.text, w.value = s[start:end], s[valueAt:end]
			return w, end, nil
		}
	}
	value, closed, ok := unquote(s, valueAt)
	if !ok {
		return recordWord{}, 0, core.ErrUnterminatedQuote(name)
	}
	if end = wordEnd(s, closed); end != closed {
		if runsOn(s, valueAt, closed) {
			return recordWord{}, 0, core.ErrUnterminatedQuote(name)
		}
		return recordWord{}, 0, core.ErrAfterQuote(name, shorten(s[start:end]))
	}
	w.text, w.value, w.quoted = s[start:end], value, true
	return w, end, nil
}

// runsOn reports whether the quoted span s[open:closed], followed by more text, is a quote left
// open that ran into a later one: the span crosses a ";", or its closing quote opens a word or
// a field's value ("x='").
func runsOn(s string, open, closed int) bool {
	inner := s[open+1 : closed-1]
	if strings.Contains(inner, ";") {
		return true
	}
	sp := strings.LastIndexFunc(inner, unicode.IsSpace)
	if sp < 0 {
		return false
	}
	_, size := utf8.DecodeRuneInString(inner[sp:])
	tail := inner[sp+size:]
	name, ok := strings.CutSuffix(tail, "=")
	return tail == "" || ok && validName(name, '_')
}

// maxEcho bounds the runes of input a message repeats.
const maxEcho = 40

// shorten is input for a message: at most maxEcho runes, its end kept (where a word goes wrong).
func shorten(input string) string {
	if utf8.RuneCountInString(input) <= maxEcho {
		return input
	}
	r := []rune(input)
	return "…" + string(r[len(r)-maxEcho+1:])
}

// wordEnd is the index of the first whitespace or ";" in s from i, or len(s).
func wordEnd(s string, i int) int {
	if j := strings.IndexFunc(s[i:], func(r rune) bool { return r == ';' || unicode.IsSpace(r) }); j >= 0 {
		return i + j
	}
	return len(s)
}

// unquote reads the quoted value whose opening quote is s[open]: the value, unescaped, and the
// index after its closing quote; false when the quote isn't closed.
func unquote(s string, open int) (value string, next int, ok bool) {
	var b strings.Builder
	for i := open + 1; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s) && (s[i+1] == '\'' || s[i+1] == '\\'):
			i++
			b.WriteByte(s[i])
		case s[i] == '\'':
			return b.String(), i + 1, true
		default:
			b.WriteByte(s[i])
		}
	}
	return "", 0, false
}
