package cdnfetch

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazptr/kei-kun/internal/addrfilter"
	"github.com/hazptr/kei-kun/internal/outbound"
)

// testOptions are the attempt and retry of ADR 0013 §16.
func testOptions() Options { return Options{Timeout: 30 * time.Second, RetryWait: 5 * time.Second} }

func TestCheckURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		url string
		ok  bool
	}{
		{"https://cdn.discordapp.com/attachments/1/2/a.png?ex=1&is=2&hm=3", true},
		{"https://media.discordapp.net/attachments/1/2/a.png", true},
		{"http://cdn.discordapp.com/attachments/1/2/a.png", false},
		{"ftp://cdn.discordapp.com/a", false},
		{"https://CDN.discordapp.com/a", false},
		{"https://cdn.discordapp.com./a", false},
		{"https://cdn.discordapp.com:443/a", false},
		{"https://cdn.discordapp.com:8443/a", false},
		{"https://user@cdn.discordapp.com/a", false},
		{"https://user:pass@cdn.discordapp.com/a", false},
		{"https://cdn.discordapp.com@evil.example/a", false},
		{"https://cdn.discordapp.com.evil.example/a", false},
		{"https://evil.example/cdn.discordapp.com/a", false},
		{"https://discordapp.com/a", false},
		{"https://images-ext-1.discordapp.net/a", false},
		{"https://162.159.130.233/a", false},
		{"https://[::1]/a", false},
		{"https:cdn.discordapp.com/a", false},
		{"//cdn.discordapp.com/a", false},
		{"", false},
		{"https://cdn.discordapp.com/a\x00", false},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			t.Parallel()
			u, err := checkURL(tt.url)
			if tt.ok && (err != nil || u == nil) {
				t.Errorf("refused: %v", err)
			}
			if !tt.ok && !errors.Is(err, ErrURL) {
				t.Errorf("error = %v, want ErrURL", err)
			}
		})
	}
}

// fakeDialer resolves every host to addrs and records what it is asked to dial; conn, when set,
// connects (to a test server, whatever the address).
type fakeDialer struct {
	addrs []netip.Addr
	conn  func(ctx context.Context) (net.Conn, error)

	mu     sync.Mutex
	dialed []string
}

// hooks are the client's resolver and dial: the real filter runs between them.
func (f *fakeDialer) hooks() outbound.Hooks {
	return outbound.Hooks{
		Resolve: func(context.Context, string) ([]netip.Addr, error) { return f.addrs, nil },
		Dial: func(ctx context.Context, _, address string) (net.Conn, error) {
			f.mu.Lock()
			f.dialed = append(f.dialed, address)
			f.mu.Unlock()
			if f.conn == nil {
				return nil, errors.New("no network in this test")
			}
			return f.conn(ctx)
		},
	}
}

func (f *fakeDialer) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dialed...)
}

// fetch downloads cdnURL through the attachment client over f, its retry wait counted in waits.
func (f *fakeDialer) fetch(t *testing.T, waits *int) error {
	t.Helper()
	fetch := New(newClient(f.hooks()), "test", testOptions())
	fetch.wait = func(context.Context, time.Duration) error { *waits++; return nil }
	_, err := fetch.Fetch(t.Context(), cdnURL, 100)
	return err
}

// TestDialerRefuses resolves the CDN host to each refused range of ADR 0013 §16 through a
// fake resolver: nothing is dialled.
func TestDialerRefuses(t *testing.T) {
	t.Parallel()
	for _, a := range []string{
		"127.0.0.1", "0.0.0.0", "10.1.2.3", "172.16.5.4", "192.168.0.1", "169.254.169.254", "100.64.0.1",
		"224.0.0.251", "255.255.255.255", "192.0.2.1", "198.51.100.7", "203.0.113.9", "198.18.0.1",
		"240.0.0.1", "::", "::1", "fe80::1", "fc00::1", "fd00::1", "ff02::1", "2001:db8::1", "2001:2::1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", // IPv4-mapped: judged as the IPv4 address
		"64:ff9b::7f00:1", "64:ff9b::a29f:82e9", "64:ff9b:1::a29f:82e9", // NAT64
		"2002:7f00:1::1", "2002:a29f:82e9::1", // 6to4
		"2001:0:4136:e378:8000:63bf:3fff:fdd2", // Teredo
	} {
		t.Run(a, func(t *testing.T) {
			t.Parallel()
			f := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr(a)}}
			var waits int
			err := f.fetch(t, &waits)
			if !errors.Is(err, ErrAddress) || !errors.Is(err, addrfilter.ErrRefused) || waits != 0 {
				t.Errorf("error = %v after %d waits, want ErrAddress unretried", err, waits)
			}
			if c := f.calls(); len(c) != 0 {
				t.Errorf("dialled %v", c)
			}
		})
	}
}

func TestDialerSkipsRefused(t *testing.T) {
	t.Parallel()
	f := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("162.159.130.233")}}
	var waits int
	if err := f.fetch(t, &waits); err == nil {
		t.Error("fetched without a network")
	}
	if c := f.calls(); len(c) != 1 || c[0] != "162.159.130.233:443" {
		t.Errorf("dialled %v, want only the public address", c)
	}
}

// TestDialerUnmaps dials a hosts-file style IPv4-mapped answer as the IPv4 address it is.
func TestDialerUnmaps(t *testing.T) {
	t.Parallel()
	f := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("::ffff:162.159.130.233")}}
	var waits int
	_ = f.fetch(t, &waits)
	if c := f.calls(); len(c) != 1 || c[0] != "162.159.130.233:443" {
		t.Errorf("dialled %v, want the IPv4 address", c)
	}
}

// TestDialerRefusalDoesntMask: with one address refused and one failing to connect, the
// connect failure is the error, so a reset is retried rather than read as a refusal.
func TestDialerRefusalDoesntMask(t *testing.T) {
	t.Parallel()
	f := &fakeDialer{
		addrs: []netip.Addr{netip.MustParseAddr("64:ff9b::808:808"), netip.MustParseAddr("162.159.130.233")},
		conn: func(context.Context) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNRESET}
		},
	}
	var waits int
	err := f.fetch(t, &waits)
	if !errors.Is(err, ErrConnect) || !errors.Is(err, syscall.ECONNRESET) || errors.Is(err, addrfilter.ErrRefused) || waits != 1 {
		t.Errorf("fetch error = %v after %d waits, want a retried connect failure, the reset alone", err, waits)
	}
}

// TestDialerIPv4First dials the IPv4 answers before the IPv6 ones.
func TestDialerIPv4First(t *testing.T) {
	t.Parallel()
	f := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("2606:4700::6810:1"), netip.MustParseAddr("162.159.130.233")}}
	var waits int
	_ = f.fetch(t, &waits)
	if c := f.calls(); len(c) != 2 || c[0] != "162.159.130.233:443" || c[1] != "[2606:4700::6810:1]:443" {
		t.Errorf("dialled %v, want IPv4 first", c)
	}
}

func TestDialerEmptyAnswer(t *testing.T) {
	t.Parallel()
	empty := &fakeDialer{}
	var waits int
	if err := empty.fetch(t, &waits); !errors.Is(err, addrfilter.ErrRefused) {
		t.Errorf("no address: error = %v, want ErrRefused", err)
	}
	if c := empty.calls(); len(c) != 0 {
		t.Errorf("dialled %v", c)
	}
}

// TestProductionClientRefuses resolves the CDN host to loopback addresses through the production
// client (its filter, dialer and socket check; only the resolver replaced): refused as
// ErrAddress, nothing retried.
func TestProductionClientRefuses(t *testing.T) {
	t.Parallel()
	for _, a := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		t.Run(a, func(t *testing.T) {
			t.Parallel()
			addr := netip.MustParseAddr(a)
			c := newClient(outbound.Hooks{Resolve: func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{addr}, nil
			}})
			f := New(c, "test", testOptions())
			var waits int
			f.wait = func(context.Context, time.Duration) error { waits++; return nil }
			_, err := f.Fetch(t.Context(), cdnURL, 100)
			if !errors.Is(err, ErrAddress) || !errors.Is(err, addrfilter.ErrRefused) || waits != 0 {
				t.Errorf("error = %v after %d waits, want ErrAddress unretried", err, waits)
			}
		})
	}
}

// TestSocketCheck checks the socket-level hook the production client's dialer carries: the
// port rule, the public-unicast rule and an IPv4-mapped address refused as itself (RefuseMapped),
// then a real connect to a loopback listener, refused before the connection is made.
func TestSocketCheck(t *testing.T) {
	t.Parallel()
	ctl := clientOptions(outbound.Hooks{}).SocketCheck()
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
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	var accepted atomic.Bool
	go func() {
		if c, err := l.Accept(); err == nil {
			accepted.Store(true)
			_ = c.Close()
		}
	}()
	d := &net.Dialer{Control: ctl}
	if c, err := d.DialContext(t.Context(), "tcp", l.Addr().String()); err == nil {
		_ = c.Close()
		t.Error("dialled a loopback listener")
	} else if !errors.Is(err, addrfilter.ErrRefused) {
		t.Errorf("error = %v, want ErrRefused", err)
	}
}

func TestNewClient(t *testing.T) {
	t.Parallel()
	c := NewClient()
	if c.CheckRedirect == nil || !errors.Is(c.CheckRedirect(nil, nil), ErrRedirect) {
		t.Error("redirects not refused")
	}
	f := New(c, "1.2.3", testOptions())
	if f.userAgent != "kei-kun/1.2.3" {
		t.Errorf("user agent %q", f.userAgent)
	}
}

// cdnCert is a self-signed certificate for the two CDN hosts.
func cdnCert(tb testing.TB) (tls.Certificate, *x509.CertPool) {
	tb.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test cdn"},
		DNSNames:  []string{"cdn.discordapp.com", "media.discordapp.net"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		tb.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		tb.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

// cdnServer serves h as both CDN hosts over TLS and returns a fetcher whose dialer resolves them
// to a public address (through the real filter) and connects to the server. The fetcher's retry
// wait records its argument instead of waiting.
func cdnServer(tb testing.TB, h http.HandlerFunc) (*Fetcher, *[]time.Duration) {
	tb.Helper()
	return cdnServerProto(tb, false, h)
}

// cdnServerProto is cdnServer, speaking HTTP/2 when h2 is set (as Discord's CDN does).
func cdnServerProto(tb testing.TB, h2 bool, h http.HandlerFunc) (*Fetcher, *[]time.Duration) {
	tb.Helper()
	cert, pool := cdnCert(tb)
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2 = h2
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	tb.Cleanup(srv.Close)
	return cdnFetcher(tb, pool, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	})
}

// cdnFetcher is a fetcher whose dialer resolves the CDN hosts to a public address (through the
// real filter) and connects with conn, trusting pool; its retry wait records its argument.
func cdnFetcher(tb testing.TB, pool *x509.CertPool, conn func(ctx context.Context) (net.Conn, error)) (*Fetcher, *[]time.Duration) {
	tb.Helper()
	fd := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("162.159.130.233")}, conn: conn}
	h := fd.hooks()
	h.TLS = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	client := newClient(h)
	tb.Cleanup(client.CloseIdleConnections)
	f := New(client, "test", testOptions())
	var waits []time.Duration
	f.wait = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	return f, &waits
}

const cdnURL = "https://cdn.discordapp.com/attachments/1/2/a.png"

func TestFetchStreams(t *testing.T) {
	t.Parallel()
	body := bytes.Repeat([]byte("kei"), 1000)
	var got http.Header
	f, waits := cdnServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write(body)
	})
	b, err := f.Fetch(t.Context(), cdnURL, int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, body) || len(*waits) != 0 {
		t.Errorf("got %d bytes, waits %v", len(b), *waits)
	}
	if got.Get("User-Agent") != "kei-kun/test" || got.Get("Accept-Encoding") != "" {
		t.Errorf("request headers %v", got)
	}
}

// countingClient counts the bytes read of the bodies its client gets.
type countingClient struct {
	doer
	read atomic.Int64
}

func (c *countingClient) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.doer.Do(req)
	if err == nil {
		resp.Body = countedBody{resp.Body, &c.read}
	}
	return resp, err
}

type countedBody struct {
	io.ReadCloser
	read *atomic.Int64
}

func (b countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read.Add(int64(n))
	return n, err
}

func TestFetchSizeCap(t *testing.T) {
	t.Parallel()
	const maxSize = 1000
	tests := []struct {
		name    string
		n       int
		chunked bool
		want    error
		maxRead int // the most bytes of the body that may be read
	}{
		{"at the cap", maxSize, false, nil, maxSize},
		{"at the cap, chunked", maxSize, true, nil, maxSize},
		{"header over the cap", maxSize + 1, false, ErrTooLarge, 0},
		{"body over the cap", 50 * maxSize, true, ErrTooLarge, maxSize + 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, _ := cdnServer(t, func(w http.ResponseWriter, _ *http.Request) {
				if !tt.chunked {
					w.Header().Set("Content-Length", strconv.Itoa(tt.n))
				}
				for i := 0; i < tt.n; i += 100 {
					if _, err := w.Write(bytes.Repeat([]byte{'x'}, min(100, tt.n-i))); err != nil {
						return
					}
					if tt.chunked {
						_ = http.NewResponseController(w).Flush() // a failed flush shows as a short body
					}
				}
			})
			client := &countingClient{doer: f.client}
			f.client = client
			b, err := f.Fetch(t.Context(), cdnURL, maxSize)
			if !errors.Is(err, tt.want) || (tt.want == nil && (err != nil || len(b) != tt.n)) {
				t.Errorf("%d bytes, error = %v, want %v", len(b), err, tt.want)
			}
			if n := client.read.Load(); n > int64(tt.maxRead) {
				t.Errorf("read %d bytes, want at most %d", n, tt.maxRead)
			}
		})
	}
}

// TestFetchPrefix: the start of a file of any size, no more of it read and no room made for the rest.
func TestFetchPrefix(t *testing.T) {
	t.Parallel()
	const n = 1000
	for _, tt := range []struct {
		name    string
		size    int
		chunked bool
		want    int
	}{
		{"shorter", n - 1, false, n - 1},
		{"as long", n, false, n},
		{"far longer", 5 << 20, false, n},
		{"far longer, chunked", 50 * n, true, n},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			body := bytes.Repeat([]byte("kei"), tt.size/3+1)[:tt.size]
			f, _ := cdnServer(t, func(w http.ResponseWriter, _ *http.Request) {
				if !tt.chunked {
					w.Header().Set("Content-Length", strconv.Itoa(tt.size))
				}
				_, _ = w.Write(body) // the client hangs up
			})
			client := &countingClient{doer: f.client}
			f.client = client
			b, err := f.FetchPrefix(t.Context(), cdnURL, n)
			if err != nil || !bytes.Equal(b, body[:tt.want]) {
				t.Errorf("%d bytes, %v; want %d", len(b), err, tt.want)
			}
			if read := client.read.Load(); read > n || cap(b) > 4*n {
				t.Errorf("read %d bytes into %d", read, cap(b))
			}
		})
	}
}

// TestFetchPrefixRefusals: the checks are Fetch's, and there is one attempt.
func TestFetchPrefixRefusals(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		url    string
		answer http.HandlerFunc
		want   error
	}{
		"another host": {"https://example.org/a.txt", nil, ErrURL},
		"a redirect":   {cdnURL, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, cdnURL, http.StatusFound) }, ErrRedirect},
		"gone":         {cdnURL, http.NotFound, ErrGone},
		"encoded":      {cdnURL, func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Encoding", "gzip") }, ErrEncoding},
		"unavailable":  {cdnURL, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }, &StatusError{Code: 503}},
		"cut short":    {cdnURL, func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Length", "50") }, ErrConnect},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			f, waits := cdnServer(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				tt.answer(w, r)
			})
			_, err := f.FetchPrefix(t.Context(), tt.url, 100)
			if err == nil || !errors.Is(err, tt.want) && err.Error() != tt.want.Error() {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if n := requests.Load(); n > 1 || len(*waits) != 0 {
				t.Errorf("%d requests, waits %v", n, *waits)
			}
		})
	}
}

func TestFetchRedirectRefused(t *testing.T) {
	t.Parallel()
	var followed atomic.Bool
	f, _ := cdnServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			followed.Store(true)
			return
		}
		http.Redirect(w, r, "https://media.discordapp.net/next", http.StatusFound)
	})
	_, err := f.Fetch(t.Context(), cdnURL, 100)
	if !errors.Is(err, ErrRedirect) || followed.Load() {
		t.Errorf("error = %v, followed %v; want ErrRedirect, not followed", err, followed.Load())
	}
}

func TestFetchStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		codes    []int // per request; the last repeats
		want     error
		status   int // an *StatusError's code; 0 for none
		requests int32
	}{
		{"not found", []int{404}, ErrGone, 0, 1},
		{"forbidden, no retry", []int{403}, nil, 403, 1},
		{"server error, then fine", []int{503, 200}, nil, 0, 2},
		{"rate limited, then fine", []int{429, 200}, nil, 0, 2},
		{"server error twice", []int{500}, nil, 500, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var n atomic.Int32
			f, waits := cdnServer(t, func(w http.ResponseWriter, _ *http.Request) {
				i := int(n.Add(1)) - 1
				code := tt.codes[min(i, len(tt.codes)-1)]
				w.WriteHeader(code)
				_, _ = io.WriteString(w, "attempt "+strconv.Itoa(i))
			})
			b, err := f.Fetch(t.Context(), cdnURL, 100)
			var se *StatusError
			switch {
			case tt.status != 0:
				if !errors.As(err, &se) || se.Code != tt.status {
					t.Errorf("error = %v, want HTTP %d", err, tt.status)
				}
			case tt.want != nil:
				if !errors.Is(err, tt.want) {
					t.Errorf("error = %v, want %v", err, tt.want)
				}
			case err != nil:
				t.Errorf("error = %v", err)
			default:
				if string(b) != "attempt 1" {
					t.Errorf("got %q, want the retry's body alone", b)
				}
			}
			if got := n.Load(); got != tt.requests {
				t.Errorf("%d requests, want %d", got, tt.requests)
			}
			if wantWaits := int(tt.requests) - 1; len(*waits) != wantWaits || (wantWaits == 1 && (*waits)[0] != 5*time.Second) {
				t.Errorf("waits %v", *waits)
			}
		})
	}
}

// TestFetchNoRetry: without a retry wait a transient failure is final.
func TestFetchNoRetry(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	f, waits := cdnServer(t, func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	f.opts.RetryWait = 0
	_, err := f.Fetch(t.Context(), cdnURL, 100)
	if se, ok := errors.AsType[*StatusError](err); !ok || se.Code != 503 || n.Load() != 1 || len(*waits) != 0 {
		t.Errorf("error = %v after %d requests and waits %v, want one 503", err, n.Load(), *waits)
	}
}

func TestFetchEncodingRefused(t *testing.T) {
	t.Parallel()
	f, _ := cdnServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Content-Encoding"] = []string{"identity", "gzip"}
		_, _ = w.Write([]byte{0x1f, 0x8b})
	})
	if _, err := f.Fetch(t.Context(), cdnURL, 100); !errors.Is(err, ErrEncoding) {
		t.Errorf("error = %v, want ErrEncoding", err)
	}
}

// TestFetchCutBody aborts the body mid-stream on the first request, over HTTP/1.1 (the
// connection closed) and HTTP/2 (a stream error): retried once.
func TestFetchCutBody(t *testing.T) {
	t.Parallel()
	for _, h2 := range []bool{false, true} {
		t.Run(strconv.FormatBool(h2), func(t *testing.T) {
			t.Parallel()
			testCutBody(t, h2)
		})
	}
}

func testCutBody(t *testing.T, h2 bool) {
	t.Helper()
	var n atomic.Int32
	f, waits := cdnServerProto(t, h2, func(w http.ResponseWriter, r *http.Request) {
		if (r.ProtoMajor == 2) != h2 {
			t.Errorf("protocol %s", r.Proto)
		}
		if n.Add(1) == 1 {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("partial"))
			_ = http.NewResponseController(w).Flush() // the abort below is what's tested
			panic(http.ErrAbortHandler)               //nolint:forbidigo // the abort under test
		}
		_, _ = w.Write([]byte("whole"))
	})
	if b, err := f.Fetch(t.Context(), cdnURL, 100); err != nil || string(b) != "whole" || len(*waits) != 1 {
		t.Errorf("error %v, got %q, waits %v", err, b, *waits)
	}
}

// hangUp never answers r: it waits for the client to give up, then drops the connection. A
// handler that just returned would send an empty 200, which can reach the client as its deadline
// fires and pass for a download.
func hangUp(r *http.Request) {
	<-r.Context().Done()
	panic(http.ErrAbortHandler) //nolint:forbidigo // no response at all, not an empty one
}

// TestFetchTimeout runs in a synctest bubble over an in-memory network: each attempt's
// deadline fires only once its request is held by the handler, whatever the machine's load.
func TestFetchTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var n atomic.Int32
		f, waits := pipeCDNServer(t, func(_ http.ResponseWriter, r *http.Request) {
			n.Add(1)
			hangUp(r)
		})
		_, err := f.Fetch(t.Context(), cdnURL, 100)
		if !errors.Is(err, ErrTimeout) || err.Error() != ErrTimeout.Error() {
			t.Errorf("error = %v, want ErrTimeout", err)
		}
		if n.Load() != 2 || len(*waits) != 1 {
			t.Errorf("%d requests, waits %v; want one retry", n.Load(), *waits)
		}
	})
}

// pipeCDNServer is cdnServer over net.Pipe connections instead of TCP, for synctest bubbles.
func pipeCDNServer(tb testing.TB, h http.HandlerFunc) (*Fetcher, *[]time.Duration) {
	tb.Helper()
	cert, pool := cdnCert(tb)
	l := &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
	srv := &http.Server{
		Handler:           h,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){}, // HTTP/1.1, as cdnServer
		ErrorLog:          slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
		ReadHeaderTimeout: time.Minute,
	}
	go func() { _ = srv.ServeTLS(l, "", "") }() // returns ErrServerClosed at cleanup
	tb.Cleanup(func() { _ = srv.Close() })
	return cdnFetcher(tb, pool, l.dial)
}

// pipeListener accepts the server ends of net.Pipe connections made by dial.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *pipeListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(162, 159, 130, 233), Port: 443}
}

func (l *pipeListener) dial(ctx context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func TestFetchCallerCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	var n atomic.Int32
	f, waits := cdnServer(t, func(_ http.ResponseWriter, r *http.Request) {
		n.Add(1)
		cancel()
		hangUp(r)
	})
	_, err := f.Fetch(ctx, cdnURL, 100)
	if !errors.Is(err, context.Canceled) || n.Load() != 1 || len(*waits) != 0 {
		t.Errorf("error %v, %d requests, waits %v; want the cancel, no retry", err, n.Load(), *waits)
	}
}

func TestFetchURLChecked(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	f, _ := cdnServer(t, func(http.ResponseWriter, *http.Request) { n.Add(1) })
	for _, u := range []string{"http://cdn.discordapp.com/a", "https://evil.example/a", "https://cdn.discordapp.com:444/a"} {
		if _, err := f.Fetch(t.Context(), u, 100); !errors.Is(err, ErrURL) {
			t.Errorf("%s: error = %v, want ErrURL", u, err)
		}
	}
	if n.Load() != 0 {
		t.Errorf("%d requests sent", n.Load())
	}
}

// TestFetchUntrusted serves a certificate the client doesn't trust: refused, not retried.
func TestFetchUntrusted(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	fd := &fakeDialer{
		addrs: []netip.Addr{netip.MustParseAddr("162.159.130.233")},
		conn: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		},
	}
	f := New(newClient(fd.hooks()), "test", testOptions())
	f.wait = func(context.Context, time.Duration) error { t.Error("retried"); return nil }
	if _, err := f.Fetch(t.Context(), cdnURL, 100); !errors.Is(err, ErrConnect) {
		t.Errorf("error = %v, want ErrConnect", err)
	}
}

// TestFetchAddressRefused resolves the host to loopback through the real filter: the error
// names the refusal, and nothing is retried.
func TestFetchAddressRefused(t *testing.T) {
	t.Parallel()
	fd := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("64:ff9b::7f00:1")}}
	f := New(newClient(fd.hooks()), "test", testOptions())
	f.wait = func(context.Context, time.Duration) error { t.Error("retried"); return nil }
	_, err := f.Fetch(t.Context(), cdnURL, 100)
	if !errors.Is(err, ErrAddress) || err.Error() != ErrAddress.Error() || len(fd.calls()) != 0 {
		t.Errorf("error = %v, dialled %v; want ErrAddress, nothing dialled", err, fd.calls())
	}
}
