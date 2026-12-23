package extmatch

import (
	"regexp"
	"strings"
)

// Skipped text (ADR 0011 §6): Discord renders these as something other than plain words, or they hold
// links Discord unfurls already.
var (
	fencePattern   = regexp.MustCompile("(?s)```.*?```")
	inlinePattern  = regexp.MustCompile("(?s)``[^`].*?``|`[^`]+`")
	spoilerPattern = regexp.MustCompile(`(?s)\|\|.*?\|\|`)
	maskedPattern  = regexp.MustCompile(`\[[^\[\]]*\]\(\s*<?[a-zA-Z][a-zA-Z0-9+.-]*://[^)\s]*>?(?:\s+"[^"]*"|\s+'[^']*')?\s*\)`)
	urlPattern     = regexp.MustCompile(`<?(?i:[a-z][a-z0-9+.-]*)://[^\s<>]*>?`)
	// anglePattern is a user, role or channel mention, a slash-command mention, a custom emoji
	// or a timestamp.
	anglePattern = regexp.MustCompile(`<(?:@[!&]?\d+|#\d+|/[^<>:]+:\d+|a?:\w+:\d+|t:-?\d+(?::[tTdDfFR])?)>`)
)

// SkipText is content without the text names and references aren't read in: code blocks and
// inline code, block quotes (`> ` lines, `>>> ` to the end), spoilers, masked links and URLs,
// mentions, custom emoji and timestamps. Each removed span becomes a space, so text on either
// side of it doesn't join. Code comes out first: what is inside it is literal. Pure.
func SkipText(content string) string {
	s := SkipLiteral(content)
	s = maskedPattern.ReplaceAllString(s, " ")
	s = urlPattern.ReplaceAllString(s, " ")
	return anglePattern.ReplaceAllString(s, " ")
}

// SkipLiteral is content without what its author doesn't say in the open: code blocks and inline code,
// block quotes and spoilers; links and mentions stay. Pure.
func SkipLiteral(content string) string {
	s := fencePattern.ReplaceAllString(content, " ")
	s = inlinePattern.ReplaceAllString(s, " ")
	s = spoilerPattern.ReplaceAllString(s, " ")
	return skipQuotes(s)
}

// skipQuotes drops block quotes: a line starting `> ` (leading spaces allowed), and everything
// from a line starting `>>> `.
func skipQuotes(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		t := strings.TrimLeft(l, " ")
		switch {
		case strings.HasPrefix(t, ">>> "):
			return strings.Join(lines[:i], "\n")
		case strings.HasPrefix(t, "> "):
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}
