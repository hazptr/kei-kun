package reply

import (
	"cmp"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// MaxName is the length in characters of a name typed after a prefix: a tag's, a saved timeout's.
const MaxName = 32

// Prefixes are the prefixes of one value of the prefix setting ("! ?"), split once per value: a
// chain step reads them for every message. The zero value is ready. Safe for concurrent use.
type Prefixes struct{ cur atomic.Pointer[prefixSplit] }

// prefixSplit is a value of the prefix setting and its prefixes, the longest first, so of two that
// both start a message ("!" and "!!") the longer is tried first.
type prefixSplit struct {
	setting string
	list    []string
}

// Of returns setting's prefixes, the longest first; none for "" (the prefix form off).
func (p *Prefixes) Of(setting string) []string {
	if cur := p.cur.Load(); cur != nil && cur.setting == setting {
		return cur.list
	}
	next := &prefixSplit{setting: setting, list: strings.Fields(setting)}
	slices.SortStableFunc(next.list, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	p.cur.Store(next)
	return next.list
}

// Call is a call by name parsed from a message: the name as typed (NFC-normalised) and the text
// after it.
type Call struct {
	Name, Args string
}

// ParseCall reads a call from a message's content: the prefix, then at once the name up to the
// first white space, then the arguments, trimmed. ok is false for a message that isn't one.
func ParseCall(content, prefix string) (Call, bool) {
	if !strings.HasPrefix(content, prefix) {
		return Call{}, false
	}
	rest := content[len(prefix):]
	end := strings.IndexFunc(rest, unicode.IsSpace)
	if end == 0 || rest == "" {
		return Call{}, false
	}
	name, args := rest, ""
	if end > 0 {
		name, args = rest[:end], strings.TrimSpace(rest[end:])
	}
	name = norm.NFC.String(name)
	if utf8.RuneCountInString(name) > MaxName {
		return Call{}, false
	}
	return Call{Name: name, Args: args}, true
}

// CutWord is s's first word and what follows it, trimmed; s starts with no white space.
func CutWord(s string) (word, rest string) {
	end := strings.IndexFunc(s, unicode.IsSpace)
	if end < 0 {
		return s, ""
	}
	return s[:end], strings.TrimSpace(s[end:])
}

// FoldName is the form two names are compared in: NFC-normalised, in lower case.
func FoldName(name string) string { return strings.ToLower(norm.NFC.String(name)) }

// NameChars reports whether name holds only what a name typed as one word of a message may:
// UTF-8 without white space, controls (NUL included, which Postgres refuses) or format characters.
func NameChars(name string) bool {
	return utf8.ValidString(name) && !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.In(r, unicode.Cc, unicode.Cf)
	})
}
