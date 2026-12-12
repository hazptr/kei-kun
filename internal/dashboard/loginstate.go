package dashboard

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
)

// loginState is what the kei_login cookie carries between /auth/login and /auth/callback
// (ADR 0006 §6), sealed: the state Discord must echo, the PKCE verifier, where to land, and
// when the flow expires.
type loginState struct {
	State    string `json:"s"` // base64url of stateBytes random bytes
	Verifier string `json:"v"`
	Next     string `json:"n"` // safeNext's result
	Expires  int64  `json:"e"` // Unix seconds
}

// sealer seals and opens login state with AES-256-GCM under a key drawn when the process
// starts and never stored: a cookie sealed by another process (or before a restart) doesn't
// open. The seal gives integrity and confidentiality.
type sealer struct {
	aead cipher.AEAD
}

// sealAAD binds a sealed value to its use, so it can't be replayed as another cookie's.
const sealAAD = "kei-kun dashboard login state v1"

func newSealer() (*sealer, error) {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // crypto/rand.Read never fails
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("login seal: %w", err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("login seal: %w", err)
	}
	return &sealer{aead: aead}, nil
}

// seal returns ls sealed, base64url, for the cookie.
func (s *sealer) seal(ls loginState) (string, error) {
	plain, err := json.Marshal(ls)
	if err != nil {
		return "", fmt.Errorf("encode login state: %w", err)
	}
	// NewGCMWithRandomNonce draws a fresh nonce per Seal and prepends it; nil asks for that.
	sealed := s.aead.Seal(nil, nil, plain, []byte(sealAAD)) //nolint:gosec // G407 misreads the nil nonce of NewGCMWithRandomNonce
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// open returns the login state sealed in v if it opens (sealed by this process, unchanged)
// and hasn't expired at now.
func (s *sealer) open(v string, now time.Time) (loginState, bool) {
	sealed, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return loginState{}, false
	}
	plain, err := s.aead.Open(nil, nil, sealed, []byte(sealAAD))
	if err != nil {
		return loginState{}, false
	}
	var ls loginState
	if err := json.Unmarshal(plain, &ls); err != nil {
		return loginState{}, false
	}
	if !now.Before(time.Unix(ls.Expires, 0)) {
		return loginState{}, false
	}
	return ls, true
}

// hasUnsafe reports whether s holds an ASCII control character or a backslash.
func hasUnsafe(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\\' })
}

// maxNext is the longest next path kept.
const maxNext = 2048

// safeNext is where a sign-in may land (ADR 0006 §6): next if it is a path on this origin
// outside /api and /auth, re-encoded and without its fragment; else "/". It is at most 2048
// bytes with no ASCII control character and no backslash, starts with exactly one "/", parses
// with no scheme, host, user info or opaque part, and its cleaned, decoded path is neither
// /api nor /auth nor under them. The control and backslash rule holds for the decoded path and
// query too ("/%0d%0a…" is refused); the decoded path must already be clean (no "." or ".."
// segments, no repeated slash); the query loses any signin key; and the re-encoded result is
// held to 2048 bytes as well.
func safeNext(next string) string {
	u, ok := nextURL(next)
	if !ok {
		return "/"
	}
	if !isClean(u.Path) {
		return "/"
	}
	clean := path.Clean(u.Path)
	for _, reserved := range []string{"/api", "/auth"} {
		if clean == reserved || strings.HasPrefix(clean, reserved+"/") {
			return "/"
		}
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "/"
	}
	for k, vs := range q {
		if hasUnsafe(k) || slices.ContainsFunc(vs, hasUnsafe) {
			return "/"
		}
	}
	q.Del(signinParam) // the sign-in screen's outcome is the callback's to set
	out := (&url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: q.Encode()}).RequestURI()
	if len(out) > maxNext || !strings.HasPrefix(out, "/") || strings.HasPrefix(out, "//") {
		return "/"
	}
	return out
}

// nextURL parses next if it is a local path: at most maxNext bytes, no control character or
// backslash (also once decoded), exactly one leading "/", no scheme, host, user info or opaque
// part.
func nextURL(next string) (*url.URL, bool) {
	if len(next) > maxNext || hasUnsafe(next) || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		return nil, false
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" || hasUnsafe(u.Path) {
		return nil, false
	}
	return u, true
}
