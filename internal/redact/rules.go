package redact

import (
	"regexp"
	"strings"
)

// A rule's pattern is tried only where its anchor occurs: from the start of the word holding
// the anchor (start), anchored there, up to windowAfter bytes past the anchor, so a match runs
// at most that far. A whole-payload regexp pass costs far more than a substring search on the
// megabytes disgo logs at debug.
const windowAfter = 512

// rule is a pattern anchored with ^, its replacement ($1 keeps the text that names the secret,
// $2 what follows it), and the literals at least one of which a match contains.
type rule struct {
	anchors []string
	fold    bool                          // anchors are lower case and match any case (ASCII)
	start   func(s string, i int) int     // where a match holding the anchor at i would start; nil: i
	quick   func(s string, i, n int) bool // optional: whether the anchor at i, n bytes long, can be in a match
	re      *regexp.Regexp
	repl    string
}

// keyNames are the endings of a key that names a secret, any case.
func keyNames() []string { return []string{"token", "secret", "password"} }

// rules are the backstop for secrets not passed in.
func rules() []rule {
	return []rule{
		// JSON members named for a secret, also escaped once or more inside another JSON string;
		// the value runs to its closing quote and the delimiter after it, escaped quotes included.
		{
			anchors: keyNames(), fold: true, start: keyStart, quick: keyEnd,
			re:   regexp.MustCompile(`^(?i)([a-z_.]*(?:token|secret|password)\\*"\s*:\s*\\*")(?:[^"\\]|\\.)+?(\\*"\s*[,}\]]|$)`),
			repl: "${1}" + Mask + "${2}",
		},
		// key:value and key=value (Go's %+v of structs and maps, query strings, header-like text).
		{
			anchors: keyNames(), fold: true, start: keyStart, quick: keyEnd,
			re:   regexp.MustCompile(`^(?i)([a-z_.]*(?:token|secret|password)\s*[:=]\s*)[^\s"',;&{}\[\]()]+`),
			repl: "${1}" + Mask,
		},
		// disgo's rate limit bucket hashes: interaction.token=<token>.
		{
			anchors: []string{".token="}, start: keyStart,
			re:   regexp.MustCompile(`^((?:interaction|webhook)\.token=)[A-Za-z0-9._-]+`),
			repl: "${1}" + Mask,
		},
		// Authorization header values.
		{
			anchors: []string{"Bot ", "Bearer "}, quick: wordStart,
			re:   regexp.MustCompile(`^((?:Bot|Bearer) )[A-Za-z0-9._~+=-]{20,}`),
			repl: "${1}" + Mask,
		},
		{
			anchors: []string{"Basic "}, quick: wordStart,
			re:   regexp.MustCompile(`^(Basic )[A-Za-z0-9+/]{8,}={0,2}`),
			repl: "${1}" + Mask,
		},
		// Interaction and webhook tokens in Discord API paths.
		{
			anchors: []string{"/interactions/", "/webhooks/"},
			re:      regexp.MustCompile(`^(/(?:interactions|webhooks)/\d+/)[A-Za-z0-9._-]+`),
			repl:    "${1}" + Mask,
		},
		// GitHub's tokens: fine-grained, classic, and the OAuth and app ones.
		{
			anchors: []string{"github_pat_", "ghp_", "gho_", "ghu_", "ghs_", "ghr_"}, quick: wordStart,
			re:   regexp.MustCompile(`^(?:github_pat|gh[pousr])_[A-Za-z0-9_.-]{16,}`),
			repl: Mask,
		},
		// Anything shaped like a bot token: id.timestamp.hmac in base64url.
		{
			anchors: []string{"."}, quick: tokenDot, start: tokenStart,
			re:   regexp.MustCompile(`^[A-Za-z0-9_-]{23,28}\.[A-Za-z0-9_-]{6,7}\.[A-Za-z0-9_-]{27,}`),
			repl: Mask,
		},
	}
}

func isKeyByte(c byte) bool {
	return c == '_' || c == '.' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

func isB64URL(c byte) bool {
	return c == '-' || c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// keyStart is the start of the key ending at or holding i: back over letters, '_' and '.'.
func keyStart(s string, i int) int {
	for i > 0 && isKeyByte(s[i-1]) {
		i--
	}
	return i
}

// wordStart reports whether i starts a word.
func wordStart(s string, i, _ int) bool { return i == 0 || !isB64URL(s[i-1]) }

// keyEnd reports whether the key name at i, n bytes long, ends the key: a quote (escaped or
// not), a space, ':' or '=' follows.
func keyEnd(s string, i, n int) bool {
	if i+n >= len(s) {
		return false
	}
	switch s[i+n] {
	case '"', '\\', ' ', '\t', ':', '=':
		return true
	}
	return false
}

// tokenStart is where a bot token whose first dot is at i starts: up to 28 base64url bytes back.
func tokenStart(s string, i int) int {
	j := i
	for j > 0 && i-j < 28 && isB64URL(s[j-1]) {
		j--
	}
	return j
}

// tokenDot reports whether the dot at i is followed by a bot token's middle segment (6 or 7
// base64url characters) and its second dot.
func tokenDot(s string, i, _ int) bool {
	n := 0
	for j := i + 1; j < len(s) && n <= 7; j++ {
		switch c := s[j]; {
		case c == '.':
			return n >= 6
		case isB64URL(c):
			n++
		default:
			return false
		}
	}
	return false
}

// apply replaces every match of the rule in s.
func (ru rule) apply(s string) string {
	hay := s
	if ru.fold {
		hay = asciiLower(s)
	}
	next := make([]int, len(ru.anchors)) // the next occurrence of each anchor at or after from; -1 none
	for k := range next {
		next[k] = -2 // not searched yet
	}
	var b strings.Builder
	done, changed := 0, false
	for from := 0; ; {
		i, n := firstAnchor(hay, from, ru.anchors, next)
		if i < 0 {
			break
		}
		from = i + 1
		if ru.quick != nil && !ru.quick(s, i, n) {
			continue
		}
		ws := i
		if ru.start != nil {
			ws = max(done, ru.start(s, i))
		}
		if ws < done {
			continue
		}
		we := min(len(s), i+windowAfter)
		m := ru.re.FindStringSubmatchIndex(s[ws:we])
		if m == nil {
			continue
		}
		if !changed {
			b.Grow(len(s))
			changed = true
		}
		b.WriteString(s[done : ws+m[0]])
		b.Write(ru.re.ExpandString(nil, ru.repl, s[ws:we], m))
		done = ws + m[1]
		from = max(from, done)
	}
	if !changed {
		return s
	}
	b.WriteString(s[done:])
	return b.String()
}

// firstAnchor returns the first index at or after from where one of anchors occurs in hay and
// that anchor's length, or -1; next caches each anchor's next occurrence between calls.
func firstAnchor(hay string, from int, anchors []string, next []int) (int, int) {
	first, n := -1, 0
	for k, a := range anchors {
		if next[k] == -2 || (next[k] >= 0 && next[k] < from) {
			next[k] = -1
			if j := strings.Index(hay[from:], a); j >= 0 {
				next[k] = from + j
			}
		}
		if next[k] >= 0 && (first < 0 || next[k] < first) {
			first, n = next[k], len(a)
		}
	}
	return first, n
}

// asciiLower lower-cases ASCII letters only, so indices stay those of s.
func asciiLower(s string) string {
	for i := range len(s) {
		if c := s[i]; 'A' <= c && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if 'A' <= b[j] && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}
