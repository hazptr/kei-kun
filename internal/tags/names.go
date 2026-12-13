package tags

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// cleanName is name as stored and compared: trimmed and NFC-normalised (docs/architecture.md,
// tag names). Case is kept; comparisons go through SQL's lower().
func cleanName(name string) string {
	return norm.NFC.String(strings.TrimSpace(name))
}

// nameRefusal is why name (cleaned) can't be a tag's name or alias, the zero Msg if it can:
// empty, over MaxName characters, not UTF-8, holding white space, a control (NUL included) or
// a format character (a name is one word of a message, and Postgres refuses NUL), or only dots
// ("." and ".." can't be a dashboard URL's path segment).
func nameRefusal(name string) core.Msg {
	switch {
	case name == "":
		return msgNameEmpty()
	case utf8.RuneCountInString(name) > MaxName:
		return msgNameLong(MaxName)
	case !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.In(r, unicode.Cc, unicode.Cf)
	}):
		return msgNameChars()
	case strings.Trim(name, ".") == "":
		return msgNameDots()
	}
	return core.Msg{}
}

// contentRefusal is why content (as saved: trailing white space trimmed) can't be a tag's body,
// the zero Msg if it can: blank, or over MaxContent UTF-16 units.
func contentRefusal(content string) core.Msg {
	switch {
	case strings.TrimSpace(content) == "":
		return msgContentEmpty()
	case discordfmt.Units(content) > MaxContent:
		return msgContentLong(MaxContent)
	}
	return core.Msg{}
}

// cleanContent is a body as saved: invalid UTF-8 replaced, NUL removed (Postgres refuses it in
// text), trailing white space trimmed.
func cleanContent(content string) string {
	content = strings.ToValidUTF8(content, "�")
	return strings.TrimRightFunc(strings.ReplaceAll(content, "\x00", ""), unicode.IsSpace)
}

// call is a tag call parsed from a message: the name as typed (cleaned) and the text after it.
type call struct {
	name, args string
}

// parseCall reads a tag call from a message's content: the prefix, then at once the name up to
// the first white space, then the arguments, trimmed. ok is false for a message that isn't one,
// an empty prefix (the prefix form off) included.
func parseCall(content, prefix string) (call, bool) {
	if prefix == "" || !strings.HasPrefix(content, prefix) {
		return call{}, false
	}
	rest := content[len(prefix):]
	end := strings.IndexFunc(rest, unicode.IsSpace)
	if end == 0 || rest == "" {
		return call{}, false
	}
	name, args := rest, ""
	if end > 0 {
		name, args = rest[:end], strings.TrimSpace(rest[end:])
	}
	name = norm.NFC.String(name)
	if utf8.RuneCountInString(name) > MaxName {
		return call{}, false
	}
	return call{name: name, args: args}, true
}

// foldKey is name's index key, as the step compares a typed name with the stored ones. The
// index is keyed by SQL's lower() of each stored name; a typed name is folded with Go's
// strings.ToLower, which agrees with it but for rare characters (a name whose two lower cases
// differ is found by /tag, not by the prefix form).
func foldKey(name string) string { return strings.ToLower(name) }
