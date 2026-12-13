// Package addrfilter decides which IP addresses an outgoing connection may dial: public unicast
// only, judged on the address actually dialled, so a DNS answer that changes between lookups can't
// get past it. extrepos and modlog's attachment fetch both use it.
package addrfilter

import (
	"errors"
	"fmt"
	"net/netip"
	"syscall"
)

// ErrRefused is a dial to an address the filter refuses.
var ErrRefused = errors.New("address not allowed")

// Options adjust the filter.
type Options struct {
	// AllowPrivate admits the private IPv4 ranges, CGNAT (100.64.0.0/10) and IPv6 unique local
	// addresses (fc00::/7), for a server on a private network.
	AllowPrivate bool
	// RefuseMapped refuses IPv4-mapped IPv6 addresses outright instead of judging the IPv4
	// address they carry.
	RefuseMapped bool
}

// Filter is the address check. The zero value is not usable; build one with New.
type Filter struct {
	opts        Options
	v4Refused   []netip.Prefix
	v6Global    netip.Prefix
	v6Refused   []netip.Prefix
	cgnat       netip.Prefix
	uniqueLocal netip.Prefix
}

// New returns the filter for o. Refused whatever o says: loopback, unspecified, link-local,
// multicast, broadcast, the documentation, benchmarking and reserved ranges, and in IPv6
// everything outside 2000::/3 (the NAT64 prefixes 64:ff9b::/96 and 64:ff9b:1::/48 among it) plus
// Teredo (2001::/32, inside the IETF block 2001::/23), 6to4 (2002::/16) and documentation.
func New(o Options) Filter {
	return Filter{
		opts: o,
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

// Control is a net.Dialer's Control hook: address is the resolved "ip:port" about to be dialled.
func (f Filter) Control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrRefused, address)
	}
	return f.Check(ap.Addr())
}

// Check returns an error matching ErrRefused unless ip may be dialled.
func (f Filter) Check(ip netip.Addr) error {
	ip = ip.WithZone("")
	if ip.Is4In6() {
		if f.opts.RefuseMapped {
			return fmt.Errorf("%w: %s", ErrRefused, ip)
		}
		ip = ip.Unmap()
	}
	if !f.allowed(ip) {
		return fmt.Errorf("%w: %s", ErrRefused, ip)
	}
	return nil
}

func (f Filter) allowed(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	if ip.Is4() {
		if f.opts.AllowPrivate && (ip.IsPrivate() || f.cgnat.Contains(ip)) {
			return true
		}
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && !containedIn(f.v4Refused, ip)
	}
	if f.opts.AllowPrivate && f.uniqueLocal.Contains(ip) {
		return true
	}
	return f.v6Global.Contains(ip) && !containedIn(f.v6Refused, ip)
}

func containedIn(ps []netip.Prefix, ip netip.Addr) bool {
	for _, p := range ps {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}
