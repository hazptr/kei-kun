package addrfilter

import (
	"errors"
	"net/netip"
	"testing"
)

func TestControl(t *testing.T) {
	t.Parallel()
	tests := []struct {
		address string
		allowed bool // by default
		private bool // with AllowPrivate
		strict  bool // with RefuseMapped
	}{
		// IPv4: each listed range, the private ranges, and what isn't global unicast.
		{"0.1.2.3:443", false, false, false},
		{"10.0.0.1:443", false, true, false},
		{"100.64.0.1:443", false, true, false},
		{"100.127.255.254:443", false, true, false},
		{"127.0.0.1:443", false, false, false},
		{"169.254.169.254:443", false, false, false},
		{"172.16.0.1:443", false, true, false},
		{"172.31.255.1:443", false, true, false},
		{"192.0.0.8:443", false, false, false},
		{"192.0.2.1:443", false, false, false},
		{"192.88.99.1:443", false, false, false},
		{"192.168.1.1:443", false, true, false},
		{"198.18.0.1:443", false, false, false},
		{"198.19.255.1:443", false, false, false},
		{"198.51.100.1:443", false, false, false},
		{"203.0.113.1:443", false, false, false},
		{"224.0.0.1:443", false, false, false},
		{"240.0.0.1:443", false, false, false},
		{"255.255.255.255:443", false, false, false},
		{"8.8.8.8:443", true, true, true},
		{"185.199.108.133:443", true, true, true},
		{"100.128.0.1:443", true, true, true},
		// IPv6: outside 2000::/3, each excluded range, and the 2000::/3 remainder.
		{"[::]:443", false, false, false},
		{"[::1]:443", false, false, false},
		{"[::7f00:1]:443", false, false, false}, // IPv4-compatible (deprecated)
		{"[64:ff9b::808:808]:443", false, false, false},
		{"[64:ff9b::7f00:1]:443", false, false, false},
		{"[64:ff9b:1::808:808]:443", false, false, false},
		{"[100::1]:443", false, false, false},
		{"[4000::1]:443", false, false, false},
		{"[ff02::1]:443", false, false, false},
		{"[fc00::1]:443", false, true, false},
		{"[fd12:3456::1]:443", false, true, false},
		{"[fe80::1%eth0]:443", false, false, false},
		{"[2001::1]:443", false, false, false},
		{"[2001:0:4136:e378:8000:63bf:3fff:fdd2]:443", false, false, false}, // Teredo
		{"[2001:2::1]:443", false, false, false},                            // benchmarking
		{"[2001:1ff:ffff::1]:443", false, false, false},
		{"[2001:db8::1]:443", false, false, false},
		{"[2002:c000:204::1]:443", false, false, false},
		{"[2002:808:808::1]:443", false, false, false}, // 6to4 of a public address
		{"[3fff::1]:443", false, false, false},
		{"[2606:4700::1111]:443", true, true, true},
		{"[2001:4860:4860::8888]:443", true, true, true},
		{"[2a00:1450::1%eth0]:443", true, true, true},
		// IPv4-mapped: unmapped, then checked as IPv4; refused outright with RefuseMapped.
		{"[::ffff:10.0.0.1]:443", false, true, false},
		{"[::ffff:127.0.0.1]:443", false, false, false},
		{"[::ffff:8.8.8.8]:443", true, true, false},
		// Not an address.
		{"example.org:443", false, false, false},
		{"", false, false, false},
	}
	def := New(Options{})
	private := New(Options{AllowPrivate: true})
	strict := New(Options{RefuseMapped: true})
	for _, tt := range tests {
		t.Run(tt.address, func(t *testing.T) {
			t.Parallel()
			for _, c := range []struct {
				name string
				f    Filter
				want bool
			}{{"default", def, tt.allowed}, {"private", private, tt.private}, {"strict", strict, tt.strict}} {
				err := c.f.Control("tcp", tt.address, nil)
				if c.want && err != nil {
					t.Errorf("%s: refused: %v", c.name, err)
				}
				if !c.want && !errors.Is(err, ErrRefused) {
					t.Errorf("%s: error = %v, want ErrRefused", c.name, err)
				}
			}
		})
	}
}

func TestCheckInvalid(t *testing.T) {
	t.Parallel()
	if err := New(Options{AllowPrivate: true}).Check(netip.Addr{}); !errors.Is(err, ErrRefused) {
		t.Errorf("Check(zero) = %v, want ErrRefused", err)
	}
}
