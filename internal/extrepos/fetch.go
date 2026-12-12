// Package extrepos announces new versions in Mihon/Tachiyomi extension repositories
// (ADR 0010): it polls each repository's index, diffs it against the stored packages and posts
// one message per publish.
package extrepos

import (
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// maxBody caps the decompressed body (ADR 0010 §3).
	maxBody = 32 << 20
	// fetchTimeout covers the connection, the headers and the whole body read (§5).
	fetchTimeout = 30 * time.Second
	// maxRedirects is how many redirects one fetch follows (§5).
	maxRedirects = 3
	// maxRetryAfter caps a server's Retry-After (§4).
	maxRetryAfter = 6 * time.Hour
	// maxValidator drops longer ETag and Last-Modified values: they are stored and sent back.
	maxValidator = 1 << 10
	// maxRedirectHost cuts the host an ErrRedirect names.
	maxRedirectHost = 100
)

// The errors a fetch returns besides *StatusError and the caller's own context error. Their texts
// are fixed, since they reach last_error and the health row: a raw net error names the resolver
// and other local addresses.
var (
	// ErrURL is a URL that isn't https, has no host or carries user info.
	ErrURL = errors.New("not an https URL without user info")
	// ErrDNS is a failed name lookup.
	ErrDNS = errors.New("dns lookup failed")
	// ErrConnect is a failed connection, or one lost before the body was read.
	ErrConnect = errors.New("connection failed")
	// ErrTLS is a failed TLS handshake or certificate check.
	ErrTLS = errors.New("tls handshake failed")
	// ErrAddressRefused is a dial to an address the filter refuses (§5).
	ErrAddressRefused = errors.New("address not allowed")
	// ErrRedirect is a redirect that isn't followed: not https, with user info, or past the
	// limit. Its text names the target's scheme and host only.
	ErrRedirect = errors.New("redirect refused")
	// ErrTimeout is a fetch that ran past its own time limit.
	ErrTimeout = errors.New("fetch timed out")
	// ErrTruncated is a body shorter than announced, or a gzip stream cut short.
	ErrTruncated = errors.New("body cut short")
	// ErrEncoding is a Content-Encoding other than one gzip, or a corrupt gzip stream.
	ErrEncoding = errors.New("bad content encoding")
)

// fetchError has the fixed text of kind and keeps the cause for errors.As.
type fetchError struct {
	kind, cause error
}

func (e *fetchError) Error() string   { return e.kind.Error() }
func (e *fetchError) Unwrap() []error { return []error{e.kind, e.cause} }

// StatusError is a response other than 200, or a 304 to a request without validators.
// RetryAfter is the wait a 429 or 503 asked for, capped at 6 h; zero when there was none.
type StatusError struct {
	Code       int
	RetryAfter time.Duration
}

func (e *StatusError) Error() string { return "HTTP " + strconv.Itoa(e.Code) }

// Validators are a response's cache validators, sent back on the next request.
type Validators struct {
	ETag         string
	LastModified string
}

// Fetched is the outcome of a fetch that reached the server.
type Fetched struct {
	// NotModified is a 304: Body is nil and Hash zero.
	NotModified bool
	// Body is the decompressed body; nil when NotModified or TooLarge. It is read whole, not
	// handed over as a reader, so the time limit covers the read and the hash is known before
	// parsing (an equal hash counts as a 304).
	Body []byte
	// Hash is the SHA-256 of what was read: the whole body, or its first maxBody+1 bytes when
	// TooLarge, so the same oversized body hashes the same every time.
	Hash [sha256.Size]byte
	// TooLarge is a body over the 32 MiB cap: an invalid index (§10).
	TooLarge bool
	// Validators are the ones the response carried; a value over 1 KiB is dropped.
	Validators Validators
}

// httpDoer is the HTTP client a Fetcher sends through: NewHTTPClient's in production.
type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Fetcher fetches indexes with conditional requests and decodes their bodies.
type Fetcher struct {
	client    httpDoer
	userAgent string
	timeout   time.Duration
	now       func() time.Time
}

// NewFetcher returns a Fetcher sending through client (NewHTTPClient) as kei-kun/version. now
// reads a Retry-After given as a date.
func NewFetcher(client httpDoer, version string, now func() time.Time) *Fetcher {
	return &Fetcher{client: client, userAgent: "kei-kun/" + version, timeout: fetchTimeout, now: now}
}

// Fetch requests rawURL with v as its validators: If-None-Match with the ETag, else
// If-Modified-Since with the Last-Modified. A status other than 200 or 304 is a *StatusError;
// other failures match one of the Err… values with errors.Is, ErrTimeout when the fetch ran past
// its own limit. When ctx itself ends first, the error wraps ctx's (context.DeadlineExceeded or
// context.Canceled): that is the caller's budget running out, not the repository failing, and
// must not count against it.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string, v Validators) (Fetched, error) {
	fctx, cancel := context.WithTimeoutCause(ctx, f.timeout, ErrTimeout)
	defer cancel()
	out, err := f.fetch(fctx, rawURL, v)
	// The contexts are checked before a nil error: when the limit closes the connection, the
	// server can still finish a chunked body in the gap, so a cut body reads as a clean EOF.
	switch {
	case ctx.Err() != nil:
		return Fetched{}, fmt.Errorf("fetch: %w", ctx.Err())
	case errors.Is(context.Cause(fctx), ErrTimeout):
		return Fetched{}, ErrTimeout
	case err != nil:
		return Fetched{}, err
	}
	return out, nil
}

func (f *Fetcher) fetch(ctx context.Context, rawURL string, v Validators) (Fetched, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return Fetched{}, ErrURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return Fetched{}, ErrURL
	}
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept-Encoding", "gzip")
	switch {
	case v.ETag != "":
		req.Header.Set("If-None-Match", v.ETag)
	case v.LastModified != "":
		req.Header.Set("If-Modified-Since", v.LastModified)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return Fetched{}, classify(err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	got := Validators{
		ETag:         validator(resp.Header.Get("ETag")),
		LastModified: validator(resp.Header.Get("Last-Modified")),
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		if v == (Validators{}) {
			// Nothing to match: a server answering 304 anyway can't be trusted to be unchanged.
			return Fetched{}, &StatusError{Code: resp.StatusCode}
		}
		return Fetched{NotModified: true, Validators: got}, nil
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return Fetched{}, &StatusError{Code: resp.StatusCode, RetryAfter: retryAfter(resp.Header.Get("Retry-After"), f.now())}
	default:
		return Fetched{}, &StatusError{Code: resp.StatusCode}
	}
	out, err := readBody(resp)
	if err != nil {
		return Fetched{}, err
	}
	out.Validators = got
	return out, nil
}

// validator is an ETag or Last-Modified value as stored and sent back: "" when longer than
// maxValidator or not all printable ASCII (a byte outside it can't be stored as text, or
// isn't a validator the spec allows).
func validator(s string) string {
	if len(s) > maxValidator || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
		return ""
	}
	return s
}

// classify turns a client error into a fetch error with a fixed text.
func classify(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok && errors.Is(ue.Err, ErrRedirect) {
		return ue.Err // checkRedirect's own error, already fixed text
	}
	kind := ErrConnect
	switch {
	case errors.Is(err, ErrAddressRefused):
		kind = ErrAddressRefused
	case isDNS(err):
		kind = ErrDNS
	case isTLS(err):
		kind = ErrTLS
	}
	return &fetchError{kind: kind, cause: err}
}

func isDNS(err error) bool {
	_, ok := errors.AsType[*net.DNSError](err)
	return ok
}

func isTLS(err error) bool {
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return true
	}
	if _, ok := errors.AsType[tls.RecordHeaderError](err); ok {
		return true
	}
	if _, ok := errors.AsType[tls.AlertError](err); ok {
		return true
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return true
	}
	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return true
	}
	_, ok := errors.AsType[x509.CertificateInvalidError](err)
	return ok
}

// classifyRead turns a body read error into a fetch error with a fixed text.
func classifyRead(err error) error {
	kind := ErrConnect
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		kind = ErrTruncated
	case errors.Is(err, gzip.ErrHeader), errors.Is(err, gzip.ErrChecksum):
		kind = ErrEncoding
	default:
		if _, ok := errors.AsType[flate.CorruptInputError](err); ok {
			kind = ErrEncoding
		}
	}
	return &fetchError{kind: kind, cause: err}
}

// contentEncoding reads every Content-Encoding line; "identity" counts as none. More than one
// encoding, or one other than gzip, is refused.
func contentEncoding(h http.Header) (gzipped bool, err error) {
	var codings []string
	for _, line := range h.Values("Content-Encoding") {
		for c := range strings.SplitSeq(line, ",") {
			c = strings.ToLower(strings.TrimSpace(c))
			if c != "" && c != "identity" {
				codings = append(codings, c)
			}
		}
	}
	switch {
	case len(codings) == 0:
		return false, nil
	case len(codings) == 1 && (codings[0] == "gzip" || codings[0] == "x-gzip"):
		return true, nil
	}
	return false, ErrEncoding
}

// readBody reads resp's body, decompressing gzip itself (the transport's decompression is off)
// so the cap counts decompressed bytes. It reads at most maxBody+1 bytes, hashing as it goes;
// past maxBody the body is dropped and only the hash kept.
func readBody(resp *http.Response) (Fetched, error) {
	gz, err := contentEncoding(resp.Header)
	if err != nil {
		return Fetched{}, err
	}
	var r io.Reader = resp.Body
	if gz {
		zr, zerr := gzip.NewReader(resp.Body)
		if zerr != nil {
			return Fetched{}, classifyRead(zerr)
		}
		defer func() { _ = zr.Close() }() // read-only; Close only reports a read error already seen
		r = zr
	}
	h := sha256.New()
	// A plain body announced over the cap is hashed without being kept.
	buf := &capBuffer{discard: !gz && resp.ContentLength > maxBody}
	if _, err := io.Copy(io.MultiWriter(h, buf), io.LimitReader(r, maxBody+1)); err != nil {
		return Fetched{}, classifyRead(err)
	}
	out := Fetched{TooLarge: buf.n > maxBody}
	copy(out.Hash[:], h.Sum(nil))
	if !out.TooLarge {
		out.Body = buf.b
		if out.Body == nil {
			out.Body = []byte{}
		}
	}
	return out, nil
}

// capBuffer keeps what is written up to maxBody bytes and counts the rest; past the cap it drops
// what it held.
type capBuffer struct {
	b       []byte
	n       int
	discard bool
}

func (c *capBuffer) Write(p []byte) (int, error) {
	c.n += len(p)
	if c.n > maxBody {
		c.discard, c.b = true, nil
	}
	if !c.discard {
		c.b = append(c.b, p...)
	}
	return len(p), nil
}

// retryAfter reads a Retry-After value, seconds or an HTTP date, as a wait from now, capped at
// maxRetryAfter. Seconds too large to parse mean the cap; a missing, invalid or past value is
// zero.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if strings.Trim(v, "0123456789") == "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n > int64(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		return time.Duration(n) * time.Second
	}
	t, err := http.ParseTime(v)
	if err != nil {
		return 0
	}
	return min(max(t.Sub(now), 0), maxRetryAfter)
}

// NewHTTPClient returns the client a Fetcher sends through: no proxy, no cookies, https
// redirects only and at most three, its own gzip handling, and every dialled address checked
// by the filter (allowPrivate: EXTREPOS_ALLOW_PRIVATE_ADDRESSES).
func NewHTTPClient(allowPrivate bool) *http.Client {
	return newHTTPClient(newAddrFilter(allowPrivate).control, nil)
}

// newHTTPClient builds the client with control checking each dial and tlsConf, nil for the
// system roots; tests pass their own of both. The dialer has no timeout of its own: the fetch's
// context bounds it.
func newHTTPClient(control func(network, address string, c syscall.RawConn) error, tlsConf *tls.Config) *http.Client {
	if tlsConf == nil {
		tlsConf = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	dialer := &net.Dialer{Control: control}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         dialer.DialContext,
			TLSClientConfig:     tlsConf,
			ForceAttemptHTTP2:   true,
			DisableCompression:  true,
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConns:        10,
			IdleConnTimeout:     90 * time.Second,
		},
		CheckRedirect: checkRedirect,
	}
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" || req.URL.User != nil {
		return fmt.Errorf("%w: to %s", ErrRedirect, redirectTarget(req.URL))
	}
	if len(via) > maxRedirects {
		return fmt.Errorf("%w: more than %d", ErrRedirect, maxRedirects)
	}
	return nil
}

// redirectTarget is u's scheme and host only, the host cut to maxRedirectHost runes.
func redirectTarget(u *url.URL) string {
	host := []rune(u.Hostname())
	if len(host) > maxRedirectHost {
		host = append(host[:maxRedirectHost], '…')
	}
	return u.Scheme + "://" + string(host)
}

// addrFilter decides which addresses a fetch may dial (§5). It checks the address actually
// dialled, so a DNS answer that changes between requests can't get past it.
type addrFilter struct {
	allowPrivate bool
	v4Refused    []netip.Prefix
	v6Global     netip.Prefix
	v6Refused    []netip.Prefix
	cgnat        netip.Prefix
	uniqueLocal  netip.Prefix
}

func newAddrFilter(allowPrivate bool) addrFilter {
	return addrFilter{
		allowPrivate: allowPrivate,
		v4Refused: prefixes(
			"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24",
			"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		),
		v6Global:    netip.MustParsePrefix("2000::/3"),
		v6Refused:   prefixes("2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20"),
		cgnat:       netip.MustParsePrefix("100.64.0.0/10"),
		uniqueLocal: netip.MustParsePrefix("fc00::/7"),
	}
}

func prefixes(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(s))
	for i, p := range s {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}

// control is the dialer's Control hook: address is the resolved "ip:port" about to be dialled.
func (a addrFilter) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrAddressRefused, address)
	}
	return a.check(ap.Addr())
}

func (a addrFilter) check(ip netip.Addr) error {
	ip = ip.WithZone("").Unmap()
	if !a.allowed(ip) {
		return fmt.Errorf("%w: %s", ErrAddressRefused, ip)
	}
	return nil
}

func (a addrFilter) allowed(ip netip.Addr) bool {
	if ip.Is4() {
		if a.allowPrivate && (ip.IsPrivate() || a.cgnat.Contains(ip)) {
			return true
		}
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && !containedIn(a.v4Refused, ip)
	}
	if a.allowPrivate && a.uniqueLocal.Contains(ip) {
		return true
	}
	return a.v6Global.Contains(ip) && !containedIn(a.v6Refused, ip)
}

func containedIn(ps []netip.Prefix, ip netip.Addr) bool {
	for _, p := range ps {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}
