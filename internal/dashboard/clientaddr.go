package dashboard

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
)

// DefaultRealIPHeader is the header a trusted proxy names the client in, unless
// DASHBOARD_REAL_IP_HEADER says otherwise.
const DefaultRealIPHeader = "X-Forwarded-For"

// proxyKeyword is what a keyword of DASHBOARD_TRUSTED_PROXIES stands for: loopback, or private
// (RFC 1918, ULA and link-local).
func proxyKeyword(s string) ([]netip.Prefix, bool) {
	switch strings.ToLower(s) {
	case "loopback":
		return []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}, true
	case "private":
		return []netip.Prefix{
			netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
			netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("169.254.0.0/16"),
			netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
		}, true
	}
	return nil, false
}

// proxyTrust is who may name the client: the trusted proxies' prefixes and the header they
// name it in (canonical form). With no prefixes every header is ignored.
type proxyTrust struct {
	trusted []netip.Prefix
	header  string
}

// String describes t for Config.String.
func (t proxyTrust) String() string { return "[" + t.trustedList() + "] " + t.header }

// trustedList is the trusted prefixes, comma-separated; "none" when nobody is trusted.
func (t proxyTrust) trustedList() string {
	if len(t.trusted) == 0 {
		return "none"
	}
	parts := make([]string, len(t.trusted))
	for i, p := range t.trusted {
		parts[i] = p.String()
	}
	return strings.Join(parts, ",")
}

// parseTrustedProxies reads DASHBOARD_TRUSTED_PROXIES: comma-separated addresses, CIDRs and
// the keywords loopback and private; "" trusts nobody. A CIDR's host bits are dropped; one
// wider than /8 (IPv4) or /16 (IPv6) is refused.
func parseTrustedProxies(s string) ([]netip.Prefix, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var out []netip.Prefix
	for entry := range strings.SplitSeq(s, ",") {
		entry = strings.TrimSpace(entry)
		if kw, ok := proxyKeyword(entry); ok {
			out = append(out, kw...)
			continue
		}
		if entry == "" {
			return nil, errors.New("empty entry")
		}
		p, err := parseProxyEntry(entry)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// parseProxyEntry parses one address or CIDR of DASHBOARD_TRUSTED_PROXIES.
func parseProxyEntry(entry string) (netip.Prefix, error) {
	if !strings.Contains(entry, "/") {
		a, err := netip.ParseAddr(entry)
		if err != nil || a.Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("%q: not an IP, a CIDR, loopback or private", entry)
		}
		a = normalizeAddr(a)
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, err := netip.ParsePrefix(entry)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q: not a CIDR", entry)
	}
	if p.Addr().Is4In6() {
		return netip.Prefix{}, fmt.Errorf("%q: IPv4-mapped CIDR; give the IPv4 CIDR", entry)
	}
	minBits := 8
	if p.Addr().Is6() {
		minBits = 16
	}
	if p.Bits() < minBits {
		return netip.Prefix{}, fmt.Errorf("%q: wider than /%d", entry, minBits)
	}
	return p.Masked(), nil
}

// parseRealIPHeader reads DASHBOARD_REAL_IP_HEADER, case-insensitive: unset is
// X-Forwarded-For; a value that is set must be a header name (an RFC 9110 token).
func parseRealIPHeader(s string) (string, error) {
	if s == "" {
		return DefaultRealIPHeader, nil
	}
	if strings.TrimSpace(s) == "" {
		return "", errors.New("empty")
	}
	s = strings.TrimSpace(s)
	for _, c := range []byte(s) {
		if !isTokenChar(c) {
			return "", fmt.Errorf("%q: not a header name", s)
		}
	}
	return http.CanonicalHeaderKey(s), nil
}

// isTokenChar reports whether c may appear in an RFC 9110 token.
func isTokenChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0
}

// isTrusted reports whether a is a trusted proxy.
func (t proxyTrust) isTrusted(a netip.Addr) bool {
	for _, p := range t.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// resolve finds r's client: the peer, unless the peer is a trusted proxy and the header names
// the client. X-Forwarded-For (its lines joined in order) is walked from the right past
// trusted addresses, the first untrusted one being the client and the leftmost when all are
// trusted; any other header holds one address. Entries may carry a port. viaHeader reports
// that the header named the client; bad, that a trusted peer sent it missing or malformed (the
// peer is kept). A peer that isn't an address (never from net/http's server) gives the zero
// Addr.
func (t proxyTrust) resolve(r *http.Request) (client netip.Addr, viaHeader, bad bool) {
	peer, ok := peerAddr(r.RemoteAddr)
	if !ok {
		return netip.Addr{}, false, false
	}
	if !t.isTrusted(peer) {
		return peer, false, false
	}
	values := r.Header.Values(t.header)
	if len(values) == 0 {
		return peer, false, true
	}
	if t.header != DefaultRealIPHeader {
		if len(values) != 1 {
			return peer, false, true
		}
		a, ok := parseHop(values[0])
		if !ok {
			return peer, false, true
		}
		return a, true, false
	}
	hops := strings.Split(strings.Join(values, ","), ",")
	var leftmost netip.Addr
	for i := len(hops) - 1; i >= 0; i-- {
		a, ok := parseHop(hops[i])
		if !ok {
			return peer, false, true
		}
		if !t.isTrusted(a) {
			return a, true, false
		}
		leftmost = a
	}
	return leftmost, true, false
}

// peerAddr parses a RemoteAddr, host:port or a bare address, dropping a zone.
func peerAddr(s string) (netip.Addr, bool) {
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return normalizeAddr(ap.Addr().WithZone("")), true
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return normalizeAddr(a.WithZone("")), true
}

// parseHop parses one address as a header carries it: a bare address, ip:port or [v6]:port,
// without a zone.
func parseHop(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	a, err := netip.ParseAddr(s)
	if err != nil {
		ap, perr := netip.ParseAddrPort(s)
		if perr != nil {
			return netip.Addr{}, false
		}
		a = ap.Addr()
	}
	if a.Zone() != "" {
		return netip.Addr{}, false
	}
	return normalizeAddr(a), true
}

// nat64 is the well-known NAT64 prefix (RFC 6052), whose last 32 bits are an IPv4 address.
func nat64() netip.Prefix { return netip.MustParsePrefix("64:ff9b::/96") }

// normalizeAddr gives an IPv6 address that stands for an IPv4 one as that IPv4 address:
// IPv4-mapped (::ffff:a.b.c.d), IPv4-compatible (::a.b.c.d, but not :: or ::1) and NAT64
// (64:ff9b::a.b.c.d).
func normalizeAddr(a netip.Addr) netip.Addr {
	a = a.Unmap()
	if !a.Is6() {
		return a
	}
	b := a.As16()
	compatible := [12]byte(b[:12]) == [12]byte{} && a != netip.IPv6Unspecified() && a != netip.IPv6Loopback()
	if compatible || nat64().Contains(a) {
		return netip.AddrFrom4([4]byte(b[12:]))
	}
	return a
}

// isLocal reports whether a is loopback or private (what the keywords loopback and private
// cover): a peer that is a proxy or a container more likely than a client.
func isLocal(a netip.Addr) bool {
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast()
}

// addrKey is the key a client is limited by: an IPv4 address, or an IPv6 address's /64 (one
// subscriber usually holds a whole /64).
func addrKey(a netip.Addr) string {
	if a.Is6() {
		return netip.PrefixFrom(a, 64).Masked().String()
	}
	return a.String()
}

// client is who a request comes from, for the per-address limits (the sign-in start limit and
// the failure backoff).
type client struct {
	key string // addrKey of the address, or the RemoteAddr as it is when it doesn't parse
	// counts reports whether the backoff may count this request's failure: the backoff is on,
	// the address parsed, no trusted peer's header was unusable, the address isn't a loopback
	// or private peer standing for whoever is behind it, and the request is a page load
	// (Sec-Fetch-Dest absent or document), not an image or script a page embedded.
	counts bool
	// verified is set once the callback's login cookie opened and held the query's state: only
	// such a callback's failure counts.
	verified bool
}

// countsFailure reports whether a failure of this request counts against its address.
func (c *client) countsFailure() bool { return c.counts && c.verified }

// clientOf is r's client: the peer, or the client a trusted proxy names (proxyTrust.resolve),
// keyed by addrKey. A header a trusted peer sent malformed or not at all keeps the peer and is
// noted (headerUnusable).
func (d *Dashboard) clientOf(r *http.Request) *client {
	a, viaHeader, bad := d.cfg.proxies.resolve(r)
	if !a.IsValid() {
		return &client{key: r.RemoteAddr}
	}
	if bad {
		d.headerUnusable(r)
	}
	dest := r.Header.Get("Sec-Fetch-Dest")
	return &client{
		key:    addrKey(a),
		counts: d.cfg.backoffOn() && !bad && (viaHeader || !isLocal(a)) && (dest == "" || dest == "document"),
	}
}

// headerUnusable notes a trusted peer's missing or malformed header: the health row Degraded
// for problemWindow, a warning at most once per problemWindow (debug otherwise), never the
// header's value.
func (d *Dashboard) headerUnusable(r *http.Request) {
	d.mu.Lock()
	now := d.now()
	d.headerFailedAt = now
	warn := d.headerWarnedAt.IsZero() || now.Sub(d.headerWarnedAt) >= problemWindow || now.Before(d.headerWarnedAt)
	if warn {
		d.headerWarnedAt = now
	}
	d.mu.Unlock()
	level := slog.LevelDebug
	if warn {
		level = slog.LevelWarn
	}
	d.log.LogAttrs(r.Context(), level, "client address header unusable", slog.String("request_id", stateOf(r).id),
		slog.String("header", d.cfg.proxies.header))
}

// logProxies logs, once at start, whom the dashboard trusts to name the client (info) and, with
// an https base URL and nobody trusted, that the failure backoff is off (warn).
func (d *Dashboard) logProxies() {
	d.log.Info("client address", slog.String("trusted_proxies", d.cfg.proxies.trustedList()),
		slog.String("header", d.cfg.proxies.header))
	if !d.cfg.backoffOn() {
		d.log.Warn("sign-in backoff off: trusted proxies not set")
	}
}
