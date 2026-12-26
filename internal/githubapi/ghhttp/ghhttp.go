// Package ghhttp is what the bot's two GitHub clients share (ADR 0039 §1, ADR 0026 §1): the
// API's host and version, the transport, the common headers, what a repository's name may be and
// how GitHub asks a client to wait. The clients share no state: each has its own transport, queue and limits.
package ghhttp

import (
	"crypto/tls"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// Host is the only host the clients talk to.
	Host = "api.github.com"
	// Version pins the REST API's version header.
	Version = "2022-11-28"
	// MaxWait caps a wait GitHub asks for, by retry-after or a reset.
	MaxWait = time.Hour
	// MinWait floors the wait for a limit with no requests remaining, as a reset already past (clock
	// skew, a stale header) must not turn into a request per run; and it is the first wait after a
	// refusal that names no time (NextWait).
	MinWait = time.Minute
	// maxETag drops longer ETags: they are stored and sent back.
	maxETag = 1 << 10
	// drainBody is how much of a body that isn't read is drained, so the connection is reused.
	drainBody = 4 << 10
	// Web is GitHub's site, the prefix of every page's link.
	Web = "https://github.com/"
)

// repoPattern is a repository as owner/name in lower case: GitHub's login characters, not starting
// with a hyphen, and its repository name characters.
var repoPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}/[a-z0-9._-]{1,100}$`)

// ValidRepo reports whether s is a GitHub repository as owner/name in lower case: its name isn't
// made of dots and hyphens alone and doesn't end in ".git". It needs no escaping in a path.
func ValidRepo(s string) bool {
	_, name, _ := strings.Cut(s, "/")
	return repoPattern.MatchString(s) && strings.Trim(name, ".-") != "" && !strings.HasSuffix(name, ".git")
}

// RepoURL is the page of the repository called name.
func RepoURL(name string) string { return Web + name }

// IssueURL is the page of issue number of the repository called name; GitHub sends one of a pull
// request on.
func IssueURL(name string, number int) string {
	return RepoURL(name) + "/issues/" + strconv.Itoa(number)
}

// PullURL is the page of pull request number of the repository called name; GitHub sends one of an
// issue on.
func PullURL(name string, number int) string {
	return RepoURL(name) + "/pull/" + strconv.Itoa(number)
}

// CommitURL is the page of the commit hash of the repository called name.
func CommitURL(name, hash string) string { return RepoURL(name) + "/commit/" + hash }

// CommitsURL is the list of the commits to path on the default branch of the repository called name. It
// works for a path that is gone, too.
func CommitsURL(name, path string) string { return RepoURL(name) + "/commits/HEAD/" + path }

// Doer is the HTTP client requests go through: NewClient's in production.
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// NewClient returns the transport for a fixed host: no address filter (there is nothing
// staff-chosen to check), no proxy, no cookies, no redirects followed (the callers decide) and no
// decompression, so a cap counts decompressed bytes. tlsConf is nil for the system roots.
func NewClient(tlsConf *tls.Config) *http.Client {
	if tlsConf == nil {
		tlsConf = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               nil,
			TLSClientConfig:     tlsConf,
			ForceAttemptHTTP2:   true,
			DisableCompression:  true,
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConns:        2,
			IdleConnTimeout:     90 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// SetHeaders sets the headers every request carries but its credential.
func SetHeaders(h http.Header, userAgent string) {
	h.Set("Accept", "application/vnd.github+json")
	h.Set("X-GitHub-Api-Version", Version)
	h.Set("User-Agent", userAgent)
	h.Set("Accept-Encoding", "gzip")
}

// ETag is h's ETag as stored and sent back: "" when longer than maxETag or not all printable ASCII.
func ETag(h http.Header) string {
	tag := h.Get("ETag")
	if len(tag) > maxETag || strings.ContainsFunc(tag, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
		return ""
	}
	return tag
}

// Drain reads what is left of a short body, so the connection is reused.
func Drain(body io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, drainBody)) // best effort: only for reuse
}

// Limited reads a 403 or 429: GitHub's rate limit when it carries retry-after, or no requests
// remaining with a reset (at least MinWait away). until is when to try again, at most MaxWait
// away. false is a refusal whose headers name no time: a limit all the same if it is a 429 or its
// message says so (NamesLimit).
func Limited(h http.Header, now time.Time) (until time.Time, ok bool) {
	if wait := RetryAfter(h.Get("Retry-After"), now); wait > 0 {
		return now.Add(min(wait, MaxWait)), true
	}
	if h.Get("X-RateLimit-Remaining") != "0" {
		return time.Time{}, false
	}
	reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return now.Add(min(max(time.Unix(reset, 0).Sub(now), MinWait), MaxWait)), true
}

// NamesLimit reports whether message, of an answer that refuses, is about a rate limit: a secondary
// one may be named only there.
func NamesLimit(message string) bool {
	return strings.Contains(strings.ToLower(message), "rate limit")
}

// NextWait is the wait after a refusal for a limit that names no time, last being the one before it in a
// row, zero for none: twice as long each time, as GitHub asks, from MinWait to MaxWait.
func NextWait(last time.Duration) time.Duration {
	return min(max(MinWait, 2*last), MaxWait)
}

// RetryAfter reads a Retry-After value, seconds or an HTTP date, as a wait from now; a missing,
// invalid or past value is zero, seconds too large to parse mean MaxWait.
func RetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if strings.Trim(v, "0123456789") == "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n > int64(MaxWait/time.Second) {
			return MaxWait
		}
		return time.Duration(n) * time.Second
	}
	t, err := http.ParseTime(v)
	if err != nil {
		return 0
	}
	return max(t.Sub(now), 0)
}
