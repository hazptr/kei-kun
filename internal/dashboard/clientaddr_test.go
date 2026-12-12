package dashboard

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestClientAddr: the header counts only from a trusted peer; X-Forwarded-For is walked from
// the right past trusted hops; malformed or missing values keep the peer (logged at warn, the
// health problem noted); IPv6 is keyed by its /64; v4-mapped, v4-compatible and NAT64 addresses
// as IPv4.
func TestClientAddr(t *testing.T) {
	t.Parallel()
	xff := func(vs ...string) http.Header { return http.Header{"X-Forwarded-For": vs} }
	cf := func(vs ...string) http.Header { return http.Header{"Cf-Connecting-Ip": vs} }
	tests := []struct {
		name    string
		proxies string
		header  string // "": X-Forwarded-For
		peer    string
		hdr     http.Header
		want    string
		badLog  bool // the unusable-header warning
	}{
		{name: "no proxies: peer", peer: "192.0.2.1:1234", want: "192.0.2.1"},
		{name: "no proxies: XFF ignored", peer: "192.0.2.1:1234", hdr: xff("198.51.100.7"), want: "192.0.2.1"},
		{name: "no proxies: CF ignored", header: "CF-Connecting-IP", peer: "127.0.0.1:1", hdr: cf("198.51.100.7"), want: "127.0.0.1"},
		{name: "spoofed XFF from an untrusted peer", proxies: "10.0.0.0/8", peer: "192.0.2.1:1234", hdr: xff("198.51.100.7"), want: "192.0.2.1"},
		{name: "trusted peer, one hop", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("198.51.100.7"), want: "198.51.100.7"},
		{
			name: "trusted hops skipped from the right", proxies: "10.0.0.0/8,172.16.0.0/12", peer: "10.0.0.1:80",
			hdr: xff("203.0.113.5, 198.51.100.7, 172.16.0.3, 10.0.0.2"), want: "198.51.100.7",
		},
		{name: "client-supplied left entries ignored", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("1.2.3.4, 198.51.100.7"), want: "198.51.100.7"},
		{name: "all trusted: leftmost", proxies: "private", peer: "10.0.0.1:80", hdr: xff("192.168.1.5, 10.0.0.2"), want: "192.168.1.5"},
		{name: "multiple XFF headers joined in order", proxies: "10.0.0.0/8", peer: "10.0.0.1:80", hdr: xff("198.51.100.7, 10.0.0.3", "10.0.0.2"), want: "198.51.100.7"},
		{name: "multiple XFF headers, client in the second", proxies: "10.0.0.0/8", peer: "10.0.0.1:80", hdr: xff("1.2.3.4", "198.51.100.7"), want: "198.51.100.7"},
		{name: "XFF missing from a trusted peer", proxies: "10.0.0.1", peer: "10.0.0.1:80", want: "10.0.0.1", badLog: true},
		{name: "XFF malformed entry", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("198.51.100.7, nope"), want: "10.0.0.1", badLog: true},
		{name: "XFF empty entry", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("198.51.100.7,,"), want: "10.0.0.1", badLog: true},
		{name: "XFF with a port", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("198.51.100.7:443"), want: "198.51.100.7"},
		{name: "XFF v6 with a port", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("[2001:db8:5:6::1]:443"), want: "2001:db8:5:6::/64"},
		{name: "XFF trusted hop with a port", proxies: "10.0.0.0/8", peer: "10.0.0.1:80", hdr: xff("198.51.100.7, 10.0.0.2:8080"), want: "198.51.100.7"},
		{name: "XFF bad port", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("198.51.100.7:99999"), want: "10.0.0.1", badLog: true},
		{name: "v4-compatible peer is IPv4", peer: "[::192.0.2.1]:1234", want: "192.0.2.1"},
		{name: "NAT64 peer is IPv4", peer: "[64:ff9b::192.0.2.1]:1234", want: "192.0.2.1"},
		{name: "NAT64 in XFF", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("64:ff9b::c633:6407"), want: "198.51.100.7"},
		{name: "::1 stays IPv6 loopback", peer: "[::1]:1234", want: "::/64"},
		{name: "XFF zone", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("fe80::1%eth0"), want: "10.0.0.1", badLog: true},
		{name: "XFF malformed left of the client is never read", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("junk, 198.51.100.7"), want: "198.51.100.7"},
		{name: "CF header", proxies: "loopback", header: "cf-connecting-ip", peer: "127.0.0.1:41000", hdr: cf("198.51.100.7"), want: "198.51.100.7"},
		{name: "CF header, IPv6 /64", proxies: "loopback", header: "CF-Connecting-IP", peer: "[::1]:41000", hdr: cf("2001:db8:1:2:aa::7"), want: "2001:db8:1:2::/64"},
		{name: "CF header with spaces", proxies: "loopback", header: "CF-Connecting-IP", peer: "127.0.0.1:1", hdr: cf(" 198.51.100.7 "), want: "198.51.100.7"},
		{name: "CF header malformed", proxies: "loopback", header: "CF-Connecting-IP", peer: "127.0.0.1:1", hdr: cf("198.51.100.7, 1.2.3.4"), want: "127.0.0.1", badLog: true},
		{name: "CF header twice", proxies: "loopback", header: "CF-Connecting-IP", peer: "127.0.0.1:1", hdr: cf("198.51.100.7", "1.2.3.4"), want: "127.0.0.1", badLog: true},
		{name: "CF header missing", proxies: "loopback", header: "CF-Connecting-IP", peer: "127.0.0.1:1", want: "127.0.0.1", badLog: true},
		{name: "XFF ignored when another header is set", proxies: "loopback", header: "CF-Connecting-IP", peer: "127.0.0.1:1", hdr: xff("198.51.100.7"), want: "127.0.0.1", badLog: true},
		{name: "spoofed CF from an untrusted peer", proxies: "loopback", header: "CF-Connecting-IP", peer: "192.0.2.1:1", hdr: cf("198.51.100.7"), want: "192.0.2.1"},
		{name: "IPv6 peer keyed by /64", peer: "[2001:db8:1:2:3:4:5:6]:1234", want: "2001:db8:1:2::/64"},
		{name: "IPv6 peer with a zone", peer: "[fe80::1%eth0]:1234", want: "fe80::/64"},
		{name: "v4-mapped peer is IPv4", peer: "[::ffff:192.0.2.1]:1234", want: "192.0.2.1"},
		{name: "v4-mapped peer trusted by its IPv4 range", proxies: "private", peer: "[::ffff:10.0.0.1]:1", hdr: xff("198.51.100.7"), want: "198.51.100.7"},
		{name: "v4-mapped in XFF", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("::ffff:198.51.100.7"), want: "198.51.100.7"},
		{name: "IPv6 in XFF keyed by /64", proxies: "10.0.0.1", peer: "10.0.0.1:80", hdr: xff("2001:db8:5:6::1"), want: "2001:db8:5:6::/64"},
		{name: "IPv6 trusted proxy", proxies: "fd00::/16", peer: "[fd00::5]:80", hdr: xff("198.51.100.7, fd00::9"), want: "198.51.100.7"},
		{name: "loopback keyword v6", proxies: "loopback", peer: "[::1]:80", hdr: xff("198.51.100.7"), want: "198.51.100.7"},
		{name: "private keyword: docker network", proxies: "private", peer: "172.18.0.4:80", hdr: xff("198.51.100.7"), want: "198.51.100.7"},
		{name: "private keyword: ULA", proxies: "private", peer: "[fd12::4]:80", hdr: xff("198.51.100.7"), want: "198.51.100.7"},
		{name: "private keyword: link-local", proxies: "private", peer: "169.254.1.1:80", hdr: xff("198.51.100.7"), want: "198.51.100.7"},
		{name: "private keyword doesn't cover public", proxies: "private", peer: "192.0.2.1:80", hdr: xff("198.51.100.7"), want: "192.0.2.1"},
		{name: "loopback keyword doesn't cover private", proxies: "loopback", peer: "10.0.0.1:80", hdr: xff("198.51.100.7"), want: "10.0.0.1"},
		{name: "unparsable peer kept as it is", peer: "pipe", want: "pipe"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := ParseConfig(Vars{BaseURL: "https://dash.example", ClientSecret: testSecret, TrustedProxies: tt.proxies, RealIPHeader: tt.header})
			if err != nil {
				t.Fatal(err)
			}
			l := &testLogs{}
			d := &Dashboard{cfg: c, log: slog.New(l), now: time.Now}
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/login", http.NoBody)
			r.RemoteAddr = tt.peer
			r.Header = tt.hdr
			if r.Header == nil {
				r.Header = http.Header{}
			}
			if got := d.clientOf(r).key; got != tt.want {
				t.Errorf("key = %q, want %q", got, tt.want)
			}
			if got := l.has("client address header unusable", slog.LevelWarn); got != tt.badLog {
				t.Errorf("unusable-header warning %t, want %t", got, tt.badLog)
			}
			if got := !d.headerFailedAt.IsZero(); got != tt.badLog {
				t.Errorf("health problem noted %t, want %t", got, tt.badLog)
			}
			for _, line := range l.lines() {
				if strings.Contains(line, "198.51.100.7") {
					t.Errorf("log %q holds the header's address", line)
				}
			}
		})
	}
}

func TestParseProxyConfig(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, proxies, header string
		err                   string // in the error; "": none
		wantHeader            string
		wantPrefixes          int
	}{
		{name: "unset", wantHeader: "X-Forwarded-For"},
		{name: "keywords", proxies: "loopback, private", wantHeader: "X-Forwarded-For", wantPrefixes: 8},
		{name: "keywords any case", proxies: "Loopback,PRIVATE", wantHeader: "X-Forwarded-For", wantPrefixes: 8},
		{name: "addresses and CIDRs", proxies: "10.0.0.1, 172.18.0.0/16,fd00::/16,::1", header: "x-real-ip", wantHeader: "X-Real-Ip", wantPrefixes: 4},
		{name: "host bits dropped", proxies: "10.1.2.3/8", wantHeader: "X-Forwarded-For", wantPrefixes: 1},
		{name: "header case-insensitive", header: "cf-connecting-ip", wantHeader: "Cf-Connecting-Ip"},
		{name: "true-client-ip", header: "True-Client-IP", wantHeader: "True-Client-Ip"},
		{name: "XFF any case", header: "x-forwarded-for", wantHeader: "X-Forwarded-For"},
		{name: "bad CIDR", proxies: "10.0.0.0/33", err: `DASHBOARD_TRUSTED_PROXIES: "10.0.0.0/33": not a CIDR`},
		{name: "bad address", proxies: "proxy.example", err: `DASHBOARD_TRUSTED_PROXIES: "proxy.example": not an IP, a CIDR, loopback or private`},
		{name: "zone", proxies: "fe80::1%eth0", err: "DASHBOARD_TRUSTED_PROXIES"},
		{name: "empty entry", proxies: "10.0.0.1,,10.0.0.2", err: "DASHBOARD_TRUSTED_PROXIES: empty entry"},
		{name: "trailing comma", proxies: "10.0.0.1,", err: "DASHBOARD_TRUSTED_PROXIES: empty entry"},
		{name: "v4-mapped CIDR", proxies: "::ffff:10.0.0.0/104", err: "DASHBOARD_TRUSTED_PROXIES"},
		{name: "all of IPv4", proxies: "0.0.0.0/0", err: `DASHBOARD_TRUSTED_PROXIES: "0.0.0.0/0": wider than /8`},
		{name: "IPv4 /7", proxies: "10.0.0.0/7", err: "wider than /8"},
		{name: "IPv4 /8", proxies: "10.0.0.0/8", wantHeader: "X-Forwarded-For", wantPrefixes: 1},
		{name: "all of IPv6", proxies: "::/0", err: `DASHBOARD_TRUSTED_PROXIES: "::/0": wider than /16`},
		{name: "IPv6 /15", proxies: "2001:db8::/15", err: "wider than /16"},
		{name: "IPv6 /16", proxies: "2001::/16", wantHeader: "X-Forwarded-For", wantPrefixes: 1},
		{name: "blank header", header: "  ", err: "DASHBOARD_REAL_IP_HEADER: empty"},
		{name: "header with a space", header: "X Real IP", err: `DASHBOARD_REAL_IP_HEADER: "X Real IP": not a header name`},
		{name: "header with a colon", header: "X-Real-IP:", err: "DASHBOARD_REAL_IP_HEADER"},
		{name: "header with a newline", header: "X-Real-IP\nX: y", err: "DASHBOARD_REAL_IP_HEADER"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := ParseConfig(Vars{BaseURL: "https://dash.example", ClientSecret: testSecret, TrustedProxies: tt.proxies, RealIPHeader: tt.header})
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.proxies.header != tt.wantHeader || len(c.proxies.trusted) != tt.wantPrefixes {
				t.Errorf("header %q, %d prefixes; want %q, %d", c.proxies.header, len(c.proxies.trusted), tt.wantHeader, tt.wantPrefixes)
			}
		})
	}
}

// testLogs captures records for the internal tests.
type testLogs struct {
	recs []slog.Record
}

func (l *testLogs) Enabled(context.Context, slog.Level) bool { return true }

func (l *testLogs) Handle(_ context.Context, r slog.Record) error {
	l.recs = append(l.recs, r)
	return nil
}

func (l *testLogs) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *testLogs) WithGroup(string) slog.Handler      { return l }

func (l *testLogs) has(msg string, level slog.Level) bool {
	for i := range l.recs {
		r := &l.recs[i]
		if r.Message == msg && r.Level == level {
			return true
		}
	}
	return false
}

// lines are the records as text, attributes included.
func (l *testLogs) lines() []string {
	out := make([]string, 0, len(l.recs))
	for i := range l.recs {
		r := &l.recs[i]
		var b strings.Builder
		b.WriteString(r.Message)
		r.Attrs(func(a slog.Attr) bool {
			b.WriteString(" " + a.String())
			return true
		})
		out = append(out, b.String())
	}
	return out
}

// TestClientCounts: a failure counts only with the backoff on (not https without trusted
// proxies), a usable header from a trusted peer or a public peer of its own, and a page load.
func TestClientCounts(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, base, proxies, header, peer string
		hdr                               http.Header
		want                              bool
	}{
		{name: "https, nobody trusted: backoff off", base: "https://dash.example", peer: "192.0.2.1:1", want: false},
		{name: "http on loopback, public peer", base: "http://localhost:8080", peer: "192.0.2.1:1", want: true},
		{name: "loopback peer", base: "http://localhost:8080", peer: "127.0.0.1:1", want: false},
		{name: "IPv6 loopback peer", base: "http://localhost:8080", peer: "[::1]:1", want: false},
		{name: "private peer", base: "http://localhost:8080", peer: "172.18.0.4:1", want: false},
		{name: "ULA peer", base: "http://localhost:8080", peer: "[fd12::4]:1", want: false},
		{name: "link-local peer", base: "http://localhost:8080", peer: "169.254.3.3:1", want: false},
		{name: "private peer, untrusted", base: "https://dash.example", proxies: "10.0.0.1", peer: "172.18.0.9:1", want: false},
		{name: "public peer, untrusted", base: "https://dash.example", proxies: "10.0.0.1", peer: "192.0.2.1:1", want: true},
		{
			name: "trusted proxy names a public client", base: "https://dash.example", proxies: "loopback", header: "CF-Connecting-IP",
			peer: "127.0.0.1:1", hdr: http.Header{"Cf-Connecting-Ip": {"198.51.100.7"}}, want: true,
		},
		{
			name: "trusted proxy names a private client", base: "https://dash.example", proxies: "10.0.0.1",
			peer: "10.0.0.1:1", hdr: http.Header{"X-Forwarded-For": {"192.168.1.5"}}, want: true,
		},
		{name: "trusted proxy, header missing", base: "https://dash.example", proxies: "loopback", peer: "127.0.0.1:1", want: false},
		{
			name: "trusted proxy, header malformed", base: "https://dash.example", proxies: "10.0.0.1",
			peer: "10.0.0.1:1", hdr: http.Header{"X-Forwarded-For": {"nope"}}, want: false,
		},
		{
			name: "trusted public proxy, header missing", base: "https://dash.example", proxies: "203.0.113.5",
			peer: "203.0.113.5:1", want: false,
		},
		{name: "page load", base: "http://localhost:8080", peer: "192.0.2.1:1", hdr: http.Header{"Sec-Fetch-Dest": {"document"}}, want: true},
		{name: "image", base: "http://localhost:8080", peer: "192.0.2.1:1", hdr: http.Header{"Sec-Fetch-Dest": {"image"}}, want: false},
		{name: "iframe", base: "http://localhost:8080", peer: "192.0.2.1:1", hdr: http.Header{"Sec-Fetch-Dest": {"iframe"}}, want: false},
		{name: "script", base: "http://localhost:8080", peer: "192.0.2.1:1", hdr: http.Header{"Sec-Fetch-Dest": {"script"}}, want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := ParseConfig(Vars{BaseURL: tt.base, ClientSecret: testSecret, TrustedProxies: tt.proxies, RealIPHeader: tt.header})
			if err != nil {
				t.Fatal(err)
			}
			d := &Dashboard{cfg: c, log: slog.New(&testLogs{}), now: time.Now}
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/callback", http.NoBody)
			r.RemoteAddr = tt.peer
			if tt.hdr != nil {
				r.Header = tt.hdr
			}
			cl := d.clientOf(r)
			if cl.counts != tt.want {
				t.Errorf("counts = %t, want %t", cl.counts, tt.want)
			}
			if cl.countsFailure() {
				t.Error("counts before the cookie is verified")
			}
			cl.verified = true
			if cl.countsFailure() != tt.want {
				t.Errorf("verified: countsFailure = %t, want %t", cl.countsFailure(), tt.want)
			}
		})
	}
}

// TestHeaderWarningRateLimited: an unusable header is a warning at most once per 5 minutes,
// debug in between.
func TestHeaderWarningRateLimited(t *testing.T) {
	t.Parallel()
	c, err := ParseConfig(Vars{BaseURL: "https://dash.example", ClientSecret: testSecret, TrustedProxies: "loopback"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	l := &testLogs{}
	d := &Dashboard{cfg: c, log: slog.New(l), now: func() time.Time { return now }}
	send := func() {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/login", http.NoBody)
		r.RemoteAddr = "127.0.0.1:1"
		d.clientOf(r)
	}
	for range 3 {
		send()
		now = now.Add(time.Minute)
	}
	now = now.Add(problemWindow)
	send()
	var warns, debugs int
	for i := range l.recs {
		switch l.recs[i].Level {
		case slog.LevelWarn:
			warns++
		case slog.LevelDebug:
			debugs++
		default:
		}
	}
	if warns != 2 || debugs != 2 {
		t.Errorf("%d warnings and %d debug lines, want 2 and 2", warns, debugs)
	}
}
