package tags

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/reply"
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

// cleanContent is a body as saved (reply.CleanText).
func cleanContent(content string) string { return reply.CleanText(content) }

// foldKey is name's index key, as the step compares a typed name with the stored ones. The
// index is keyed by SQL's lower() of each stored name; a typed name is folded with Go's
// strings.ToLower, which agrees with it but for rare characters (a name whose two lower cases
// differ is found by /tag, not by the prefix form).
func foldKey(name string) string { return strings.ToLower(name) }
