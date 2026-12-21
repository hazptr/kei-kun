package outbound

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/hazptr/kei-kun/internal/addrfilter"
)

func allowAll(string, string, syscall.RawConn) error { return nil }

// tlsServer starts an https test server for h and returns a trusting TLS configuration.
func tlsServer(tb testing.TB, h http.HandlerFunc) (*httptest.Server, *tls.Config) {
	tb.Helper()
	srv := httptest.NewTLSServer(h)
	tb.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

func get(t *testing.T, c *http.Client, raw string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, raw, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	return c.Do(req)
}

func TestClientTransport(t *testing.T) {
	t.Parallel()
	c := NewClient(Options{Filter: addrfilter.New(addrfilter.Options{})})
	g, ok := c.Transport.(*guard)
	if !ok {
		t.Fatalf("transport %T", c.Transport)
	}
	tr := g.next
	if tr.Proxy != nil || !tr.DisableCompression || tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.RootCAs != nil ||
		tr.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Errorf("transport: proxy %v, compression off %v, tls %+v", tr.Proxy != nil, tr.DisableCompression, tr.TLSClientConfig)
	}
	if c.Jar != nil {
		t.Error("cookie jar set")
	}
	if c.CheckRedirect == nil || !errors.Is(c.CheckRedirect(nil, nil), ErrRedirect) {
		t.Error("redirects not refused by default")
	}
}

// TestURLRefused: a URL the options don't allow is refused before any dial.
func TestURLRefused(t *testing.T) {
	t.Parallel()
	var dials atomic.Int32
	c := NewClient(Options{
		Hosts: []string{"cdn.example.org"}, Port443: true, Filter: addrfilter.New(addrfilter.Options{}),
		Hooks: Hooks{Control: func(string, string, syscall.RawConn) error { dials.Add(1); return nil }},
	})
	for _, raw := range []string{
		"https://other.example.org/a.png",    // a host outside the list
		"https://cdn.example.org.evil/a.png", // a suffix of it
		"http://cdn.example.org/a.png",       // not https
		"https://u:p@cdn.example.org/a.png",  // user info
		"https://cdn.example.org:8443/a.png", // another port
		"https://127.0.0.1/a.png",            // an address, not a listed host
		"https://cdn.example.org@evil/a.png", // user info hiding the host
		"https://[::1]:443/a.png",            // an IPv6 literal
	} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			resp, err := get(t, c, raw)
			if err == nil {
				_ = resp.Body.Close()
			}
			if !errors.Is(err, ErrURL) {
				t.Errorf("error = %v, want ErrURL", err)
			}
		})
	}
	if n := dials.Load(); n != 0 {
		t.Errorf("%d dials", n)
	}
}

// TestHostCaseInsensitive: Hosts are lower case; a URL's host in another case is the same host.
func TestHostCaseInsensitive(t *testing.T) {
	t.Parallel()
	g := &guard{hosts: []string{"cdn.example.org"}}
	req := &http.Request{URL: &url.URL{Scheme: "https", Host: "CDN.Example.org"}}
	if err := g.check(req); err != nil {
		t.Errorf("check = %v", err)
	}
}

// TestRedirectRefused: without CheckRedirect a redirect isn't followed, even to an allowed host.
func TestRedirectRefused(t *testing.T) {
	t.Parallel()
	var followed atomic.Bool
	srv, tlsConf := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			followed.Store(true)
		}
		http.Redirect(w, r, "/next", http.StatusFound)
	})
	c := NewClient(Options{Filter: addrfilter.New(addrfilter.Options{}), Hooks: Hooks{TLS: tlsConf, Control: allowAll}})
	resp, err := get(t, c, srv.URL+"/a")
	if err == nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrRedirect) || followed.Load() {
		t.Errorf("error = %v, followed %v; want ErrRedirect, not followed", err, followed.Load())
	}
}

// TestRedirectToRefusedHost: a redirect a caller's CheckRedirect allows is still checked against
// Hosts.
func TestRedirectToRefusedHost(t *testing.T) {
	t.Parallel()
	srv, tlsConf := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example.org/x", http.StatusFound)
	})
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(Options{
		Hosts: []string{u.Hostname()}, Filter: addrfilter.New(addrfilter.Options{}),
		CheckRedirect: func(*http.Request, []*http.Request) error { return nil },
		Hooks:         Hooks{TLS: tlsConf, Control: allowAll},
	})
	resp, err := get(t, c, srv.URL+"/a")
	if err == nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrURL) {
		t.Errorf("error = %v, want ErrURL", err)
	}
}

// TestPrivateAddressRefused runs the default filter against a loopback server, with and without
// ResolveFirst: refused at the dial.
func TestPrivateAddressRefused(t *testing.T) {
	t.Parallel()
	srv, tlsConf := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("x")) })
	for _, first := range []bool{false, true} {
		c := NewClient(Options{Filter: addrfilter.New(addrfilter.Options{}), ResolveFirst: first, Hooks: Hooks{TLS: tlsConf}})
		resp, err := get(t, c, srv.URL)
		if err == nil {
			_ = resp.Body.Close()
		}
		if !errors.Is(err, addrfilter.ErrRefused) {
			t.Errorf("ResolveFirst %v: error = %v, want ErrRefused", first, err)
		}
	}
}

// TestSocketControl checks the socket-level hook, on a real connect to a loopback listener:
// refused before the connection is made.
func TestSocketControl(t *testing.T) {
	t.Parallel()
	ctl := socketControl(addrfilter.New(addrfilter.Options{RefuseMapped: true}), true)
	for _, tt := range []struct {
		addr string
		ok   bool
	}{
		{"162.159.130.233:443", true},
		{"[2606:4700::6810:1]:443", true},
		{"162.159.130.233:8443", false},
		{"127.0.0.1:443", false},
		{"[::ffff:162.159.130.233]:443", false},
		{"[64:ff9b::a29f:82e9]:443", false},
	} {
		if err := ctl("tcp", tt.addr, nil); (err == nil) != tt.ok || (!tt.ok && !errors.Is(err, addrfilter.ErrRefused)) {
			t.Errorf("%s: error = %v, want ok=%v", tt.addr, err, tt.ok)
		}
	}
	if err := socketControl(addrfilter.New(addrfilter.Options{}), false)("tcp", "162.159.130.233:8443", nil); err != nil {
		t.Errorf("any port: error = %v", err)
	}
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		if c, err := l.Accept(); err == nil {
			_ = c.Close()
		}
	}()
	d := &net.Dialer{Control: socketControl(addrfilter.New(addrfilter.Options{}), false)}
	if c, err := d.DialContext(t.Context(), "tcp", l.Addr().String()); err == nil {
		_ = c.Close()
		t.Error("dialled a loopback listener")
	} else if !errors.Is(err, addrfilter.ErrRefused) {
		t.Errorf("error = %v, want ErrRefused", err)
	}
}

// fakeNet resolves every host to addrs and records what it is asked to dial.
type fakeNet struct {
	addrs []netip.Addr
	conn  func() (net.Conn, error)

	mu     sync.Mutex
	dialed []string
}

func (f *fakeNet) dialer(port443 bool) dialer {
	return dialer{
		lookup:  func(context.Context, string) ([]netip.Addr, error) { return f.addrs, nil },
		filter:  addrfilter.New(addrfilter.Options{RefuseMapped: true}),
		port443: port443,
		dial: func(_ context.Context, _, address string) (net.Conn, error) {
			f.mu.Lock()
			f.dialed = append(f.dialed, address)
			f.mu.Unlock()
			if f.conn == nil {
				return nil, errors.New("no network in this test")
			}
			return f.conn()
		},
	}
}

func (f *fakeNet) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dialed...)
}

func addrs(s ...string) []netip.Addr {
	out := make([]netip.Addr, len(s))
	for i, a := range s {
		out[i] = netip.MustParseAddr(a)
	}
	return out
}

func TestResolvingDialer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		addrs   []netip.Addr
		address string
		port443 bool
		want    []string
		refused bool
	}{
		{"refused only", addrs("10.0.0.1", "::1"), "h:443", true, nil, true},
		{"skips refused", addrs("10.0.0.1", "162.159.130.233"), "h:443", true, []string{"162.159.130.233:443"}, false},
		{"unmaps", addrs("::ffff:162.159.130.233"), "h:443", true, []string{"162.159.130.233:443"}, false},
		{
			"ipv4 first", addrs("2606:4700::6810:1", "162.159.130.233"), "h:443", true,
			[]string{"162.159.130.233:443", "[2606:4700::6810:1]:443"},
			false,
		},
		{"port 80 with Port443", addrs("162.159.130.233"), "h:80", true, nil, true},
		{"any port", addrs("162.159.130.233"), "h:8443", false, []string{"162.159.130.233:8443"}, false},
		{"no address", nil, "h:443", true, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := &fakeNet{addrs: tt.addrs}
			_, err := f.dialer(tt.port443).DialContext(t.Context(), "tcp", tt.address)
			if err == nil || errors.Is(err, addrfilter.ErrRefused) != tt.refused {
				t.Errorf("error = %v, want refused=%v", err, tt.refused)
			}
			if c := f.calls(); strings.Join(c, " ") != strings.Join(tt.want, " ") {
				t.Errorf("dialled %v, want %v", c, tt.want)
			}
		})
	}
}

// TestResolvingDialerRefusalDoesntMask: with one address refused and one failing to connect, the
// connect failure is the error.
func TestResolvingDialerRefusalDoesntMask(t *testing.T) {
	t.Parallel()
	f := &fakeNet{
		addrs: addrs("64:ff9b::808:808", "162.159.130.233"),
		conn:  func() (net.Conn, error) { return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNRESET} },
	}
	_, err := f.dialer(true).DialContext(t.Context(), "tcp", "h:443")
	if !errors.Is(err, syscall.ECONNRESET) || errors.Is(err, addrfilter.ErrRefused) {
		t.Errorf("error = %v, want the reset alone", err)
	}
}

func gzipped(tb testing.TB, b []byte) []byte {
	tb.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		tb.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

// body is a response's body, headers and Content-Length (-1 unknown).
type body struct {
	b      []byte
	header http.Header
	length int64
}

func (b body) response() *http.Response {
	h := b.header
	if h == nil {
		h = http.Header{}
	}
	return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(bytes.NewReader(b.b)), ContentLength: b.length}
}

func TestRead(t *testing.T) {
	t.Parallel()
	json := []byte(`{"a":"` + strings.Repeat("x", 100) + `"}`)
	gz := http.Header{"Content-Encoding": {"gzip"}}
	tests := []struct {
		name   string
		body   body
		limit  int64
		gzipOK bool
		want   error
	}{
		{"plain at the cap", body{json, nil, int64(len(json))}, int64(len(json)), false, nil},
		{"plain one over", body{json, nil, -1}, int64(len(json)) - 1, false, ErrTooLarge},
		{"length over", body{json[:1], nil, 1 << 20}, 64, false, ErrTooLarge},
		{"gzipped JSON", body{gzipped(t, json), gz, -1}, 1 << 10, true, nil},
		// 106 bytes of JSON compress to far less than the cap: the cap counts what comes out.
		{"gzipped JSON over the cap decompressed", body{gzipped(t, json), gz, -1}, 64, true, ErrTooLarge},
		{"encoded image", body{gzipped(t, json), gz, -1}, 1 << 10, false, ErrEncoding},
		{"identity image", body{json, http.Header{"Content-Encoding": {"identity"}}, -1}, 1 << 10, false, nil},
		{"brotli JSON", body{json, http.Header{"Content-Encoding": {"br"}}, -1}, 1 << 10, true, ErrEncoding},
		{"gzip twice", body{json, http.Header{"Content-Encoding": {"gzip, gzip"}}, -1}, 1 << 10, true, ErrEncoding},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resp := tt.body.response()
			defer func() { _ = resp.Body.Close() }()
			b, err := Read(resp, tt.limit, tt.gzipOK)
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if tt.want == nil && !bytes.Equal(b, json) {
				t.Errorf("body %q", b)
			}
		})
	}
}

// TestReadOverTheWire fetches a gzipped JSON body over the cap and an encoded image through a
// client: both refused after the transport handed them over untouched.
func TestReadOverTheWire(t *testing.T) {
	t.Parallel()
	big := gzipped(t, bytes.Repeat([]byte("a"), 1<<16))
	srv, tlsConf := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(big)
	})
	c := NewClient(Options{Filter: addrfilter.New(addrfilter.Options{}), Hooks: Hooks{TLS: tlsConf, Control: allowAll}})
	t.Cleanup(c.CloseIdleConnections)
	for _, gzipOK := range []bool{true, false} {
		resp, err := get(t, c, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Read(resp, 1<<10, gzipOK)
		_ = resp.Body.Close()
		want := ErrTooLarge
		if !gzipOK {
			want = ErrEncoding
		}
		if !errors.Is(err, want) {
			t.Errorf("gzip ok %v: error = %v, want %v", gzipOK, err, want)
		}
	}
}
