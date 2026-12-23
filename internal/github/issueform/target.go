package issueform

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/hazptr/kei-kun/internal/discordfmt"
)

// target is where a link leads.
type target int

const (
	unsafe    target = iota // not plainly a web page: written as text
	elsewhere               // a web page GitHub makes no reference of: kept as typed
	reference               // an issue, pull request, discussion or commit on GitHub: written anew
)

var (
	// webAddress is an address as a browser takes it: any number of slashes. Groups: authority, path,
	// query, fragment.
	webAddress = regexp.MustCompile(`(?is)^https?:/*([^/?#]*)([^?#]*)(\?[^#]*)?(#.*)?$`)
	// plainAddress starts an address whose host GitHub links whole and nothing hides in.
	plainAddress = regexp.MustCompile(`(?i)^(?:https?://|www\.)(?:[a-z0-9-]+\.)+[a-z]{2,}(?::[0-9]+)?(?:[/?#]|$)`)
	// embedding is an address in which GitHub may find that of an issue: its own, or one that starts
	// like it, with an issue's in it.
	embedding   = regexp.MustCompile(`(?i)https?://(?:www\.)?github\.com.*https?://.*/(?:issues|pull|discussions)/`)
	port        = regexp.MustCompile(`:\d*$`)
	entity      = regexp.MustCompile(`&#?\w+;`)
	backslashed = regexp.MustCompile(`\\([[:punct:]])`)
)

// lookUp resolves address, as typed, and says where it leads; anew is a reference's address as it is
// written instead. escapes says that backslashes escape in it, as in a Markdown link.
func lookUp(address string, escapes bool) (where target, anew string) {
	u := entity.ReplaceAllStringFunc(address, html.UnescapeString)
	if escapes {
		u = backslashed.ReplaceAllString(u, "$1")
	}
	u = strings.Map(func(r rune) rune {
		if r <= ' ' || discordfmt.Invisible(r) {
			return -1
		}
		return r
	}, strings.ReplaceAll(u, `\`, "/"))
	if len(u) >= 4 && strings.EqualFold(u[:4], "www.") {
		u = "http://" + u
	}
	if m := webAddress.FindStringSubmatch(u); len(m) > 0 && hostOf(m[1]) == "github.com" {
		if path, ok := referencePath(m[2]); ok {
			return reference, "https://github.com" + path + encode(m[3], "?&=/%") + encode(m[4], "#&=/%")
		}
	}
	if plainAddress.MatchString(address) && !embedding.MatchString(u) {
		return elsewhere, ""
	}
	return unsafe, ""
}

// hostOf is the host of an address's authority as a browser resolves it, without "www.".
func hostOf(authority string) string {
	host := authority[strings.LastIndexByte(authority, '@')+1:]
	if h, err := url.PathUnescape(host); err == nil {
		host = h
	}
	host = strings.Map(func(r rune) rune {
		if discordfmt.Invisible(r) {
			return -1
		}
		return r
	}, norm.NFKC.String(host))
	host = strings.TrimRight(port.ReplaceAllString(host, ""), ".")
	return strings.TrimPrefix(strings.ToLower(host), "www.")
}

// referencePath is path, of github.com, with a letter of each word that makes it a reference
// percent-encoded: GitHub opens it, but its search for references doesn't know it. That search doesn't
// resolve "..", so it stays. ok is false for any other path.
func referencePath(path string) (anew string, ok bool) {
	if p, err := url.PathUnescape(path); err == nil {
		path = p
	}
	var parts []string
	for p := range strings.SplitSeq(strings.ReplaceAll(path, `\`, "/"), "/") {
		switch p {
		case "", ".":
		default:
			parts = append(parts, p)
		}
	}
	var b strings.Builder
	for i, p := range parts {
		b.WriteByte('/')
		if i >= 2 && i+1 < len(parts) && refers(p) {
			ok = true
			half := len(p) / 2
			fmt.Fprintf(&b, "%s%%%02X%s", p[:half], p[half], p[half+1:])
			continue
		}
		b.WriteString(encode(p, ""))
	}
	if strings.HasSuffix(path, "/") {
		b.WriteByte('/')
	}
	return b.String(), ok
}

// refers reports whether word, after a repository's name, starts the address of something GitHub links
// as a reference. It names files, comparisons and lists, but refers to nothing by them.
func refers(word string) bool {
	switch strings.ToLower(word) {
	case "issues", "pull", "discussions", "commit":
		return true
	default:
		return false
	}
}

// encode percent-encodes what of s isn't a letter, digit, one of "-._~" or in keep: what is left ends
// no link and starts no markup.
func encode(s, keep string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if isAlnum(c) || strings.IndexByte("-._~", c) >= 0 || strings.IndexByte(keep, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func isAlnum(c byte) bool { return isDigit(c) || isLetter(c) }

func isHex(c byte) bool { return isDigit(c) || (c|0x20 >= 'a' && c|0x20 <= 'f') }
