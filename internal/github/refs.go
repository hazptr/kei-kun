package github

import (
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// refKey is one reference: a configured repository's key (owner/name) and an item number.
type refKey struct {
	repo   string
	number int
}

// refRepos is what a message's references can name: each configured repository by key and by
// alias, the default (the first), and which of them have rows in use (ADR 0011 §5.1).
type refRepos struct {
	byName map[string]string // lower-case key or alias → key
	def    string            // the first repository's key; "" with none
	inUse  func(repo string) bool
}

// newRefRepos is confs as references name them; inUse reports whether a repository's rows are
// in use.
func newRefRepos(confs []Repository, inUse func(repo string) bool) refRepos {
	r := refRepos{byName: make(map[string]string, 2*len(confs)), inUse: inUse}
	for i, c := range confs {
		if i == 0 {
			r.def = c.Repo
		}
		r.byName[c.Repo] = c.Repo
		if c.Alias != "" {
			r.byName[c.Alias] = c.Repo
		}
	}
	return r
}

// findRefs returns the references in content (§6), distinct, in order of appearance, at most
// maxRefs: `owner/name#123`, `alias#123` and `#123` for the default repository, of configured
// repositories whose rows are in use; anything else is ignored. Skipped text (skipText) is
// removed first. The number is 1 to 2³¹−1 with no leading zero, not preceded by a letter,
// digit, mark, `_`, `/`, `\`, `&` or `#`, and not followed by a letter, digit, mark or `_`.
// Repository names and aliases match ignoring ASCII case only. Pure.
func findRefs(content string, repos refRepos) []refKey {
	if !strings.Contains(content, "#") {
		return nil
	}
	text := skipText(content)
	var out []refKey
	for i := 0; i < len(text) && len(out) < maxRefs; i++ {
		if text[i] != '#' {
			continue
		}
		number, ok := refNumber(text[i+1:])
		if !ok {
			continue
		}
		repo, ok := repos.prefixed(text[:i])
		if !ok || (repos.inUse != nil && !repos.inUse(repo)) {
			continue
		}
		key := refKey{repo: repo, number: number}
		if !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	return out
}

// prefixed is the repository a reference names whose `#` ends before: the run of letters,
// digits, marks and `_/-.` just before the `#` names a configured key (owner/name) or alias,
// ignoring ASCII case, unless a `&`, `#` or `\` (an escape) stands before it. A run that names
// nothing leaves a bare reference to the default when the character before the `#` is `-` or
// `.` (so `x.#1` and `-#1` are bare, `a#1`, `é#1` and `x/owner/name#1` nothing).
func (r refRepos) prefixed(before string) (string, bool) {
	start := len(before)
	for start > 0 {
		c, size := utf8.DecodeLastRuneInString(before[:start])
		if !nameRune(c) {
			break
		}
		start -= size
	}
	if c, _ := utf8.DecodeLastRuneInString(before[:start]); start > 0 && (c == '&' || c == '#' || c == '\\') {
		return "", false
	}
	if start < len(before) {
		if repo, ok := r.byName[asciiLower(before[start:])]; ok {
			return repo, true
		}
		c, _ := utf8.DecodeLastRuneInString(before)
		if c != '-' && c != '.' {
			return "", false
		}
	}
	return r.def, r.def != ""
}

// refNumber is the number at the start of s, after a reference's `#`: 1 to 2³¹−1 in ASCII
// digits, no leading zero, not followed by a letter, digit, mark or `_` (a keycap's variation
// selector and enclosing mark included).
func refNumber(s string) (int, bool) {
	n, end := 0, 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		if end == 10 { // more digits than 2³¹−1 has
			return 0, false
		}
		n = n*10 + int(s[end]-'0')
		end++
	}
	if end == 0 || s[0] == '0' || n > math.MaxInt32 {
		return 0, false
	}
	if end < len(s) {
		if c, _ := utf8.DecodeRuneInString(s[end:]); unicode.IsLetter(c) || unicode.IsDigit(c) || unicode.Is(unicode.M, c) || c == '_' {
			return 0, false
		}
	}
	return n, true
}

// nameRune reports whether c may be part of a reference's prefix: a letter, a digit, a mark (so
// a decomposed accent reads like its precomposed letter), or one of `_`, `/`, `-`, `.` (the
// characters of keys and aliases).
func nameRune(c rune) bool {
	return unicode.IsLetter(c) || unicode.IsDigit(c) || unicode.Is(unicode.M, c) || c == '_' || c == '/' || c == '-' ||
		c == '.'
}

// asciiLower is s with A-Z lowered, or "" when s holds anything but ASCII: keys and aliases are
// ASCII, and no Unicode case mapping (the Kelvin sign to k, say) may make text match one.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= utf8.RuneSelf:
			return ""
		case c >= 'A' && c <= 'Z':
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// Skipped text (§6): Discord renders these as something other than plain words, or they hold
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

// skipText is content without the text references and hints don't read (§6): code blocks and
// inline code, block quotes (`> ` lines, `>>> ` to the end), spoilers, masked links and URLs,
// mentions, custom emoji and timestamps. Each removed span becomes a space, so text on either
// side of it doesn't join. Code comes out first: what is inside it is literal. Pure.
func skipText(content string) string {
	s := fencePattern.ReplaceAllString(content, " ")
	s = inlinePattern.ReplaceAllString(s, " ")
	s = spoilerPattern.ReplaceAllString(s, " ")
	s = skipQuotes(s)
	s = maskedPattern.ReplaceAllString(s, " ")
	s = urlPattern.ReplaceAllString(s, " ")
	return anglePattern.ReplaceAllString(s, " ")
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
