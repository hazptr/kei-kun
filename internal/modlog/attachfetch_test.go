package modlog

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
)

func TestAttachmentURL(t *testing.T) {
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
			u, err := attachmentURL(tt.url)
			if tt.ok && (err != nil || u == nil) {
				t.Errorf("refused: %v", err)
			}
			if !tt.ok && !errors.Is(err, ErrAttachURL) {
				t.Errorf("error = %v, want ErrAttachURL", err)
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

func (f *fakeDialer) dialer() attachDialer {
	return attachDialer{
		lookup: func(context.Context, string) ([]netip.Addr, error) { return f.addrs, nil },
		filter: attachFilter(),
		dial: func(ctx context.Context, _, address string) (net.Conn, error) {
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

// TestAttachDialerRefuses resolves the CDN host to each refused range of ADR 0013 §16 through a
// fake resolver: nothing is dialled.
func TestAttachDialerRefuses(t *testing.T) {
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
			_, err := f.dialer().DialContext(t.Context(), "tcp", "cdn.discordapp.com:443")
			if !errors.Is(err, addrfilter.ErrRefused) {
				t.Errorf("error = %v, want ErrRefused", err)
			}
			if c := f.calls(); len(c) != 0 {
				t.Errorf("dialled %v", c)
			}
		})
	}
}

func TestAttachDialerSkipsRefused(t *testing.T) {
	t.Parallel()
	f := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("162.159.130.233")}}
	if _, err := f.dialer().DialContext(t.Context(), "tcp", "cdn.discordapp.com:443"); err == nil {
		t.Error("dialled without a network")
	}
	if c := f.calls(); len(c) != 1 || c[0] != "162.159.130.233:443" {
		t.Errorf("dialled %v, want only the public address", c)
	}
}

// TestAttachDialerUnmaps dials a hosts-file style IPv4-mapped answer as the IPv4 address it is.
func TestAttachDialerUnmaps(t *testing.T) {
	t.Parallel()
	f := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("::ffff:162.159.130.233")}}
	_, _ = f.dialer().DialContext(t.Context(), "tcp", "cdn.discordapp.com:443")
	if c := f.calls(); len(c) != 1 || c[0] != "162.159.130.233:443" {
		t.Errorf("dialled %v, want the IPv4 address", c)
	}
}

// TestAttachDialerRefusalDoesntMask: with one address refused and one failing to connect, the
// connect failure is the error, so a reset is retried rather than read as a refusal.
func TestAttachDialerRefusalDoesntMask(t *testing.T) {
	t.Parallel()
	f := &fakeDialer{
		addrs: []netip.Addr{netip.MustParseAddr("64:ff9b::808:808"), netip.MustParseAddr("162.159.130.233")},
		conn: func(context.Context) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNRESET}
		},
	}
	_, err := f.dialer().DialContext(t.Context(), "tcp", "cdn.discordapp.com:443")
	if !errors.Is(err, syscall.ECONNRESET) || errors.Is(err, addrfilter.ErrRefused) {
		t.Errorf("error = %v, want the reset alone", err)
	}
	fetch := newAttachmentFetcher(newAttachmentClient(f.dialer(), nil), "test")
	var waits int
	fetch.wait = func(context.Context, time.Duration) error { waits++; return nil }
	if err := fetch.Fetch(t.Context(), cdnURL, 100, &memSink{}); !errors.Is(err, ErrAttachConnect) || waits != 1 {
		t.Errorf("fetch error = %v after %d waits, want a retried connect failure", err, waits)
	}
}

// TestAttachDialerIPv4First dials the IPv4 answers before the IPv6 ones.
func TestAttachDialerIPv4First(t *testing.T) {
	t.Parallel()
	f := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("2606:4700::6810:1"), netip.MustParseAddr("162.159.130.233")}}
	_, _ = f.dialer().DialContext(t.Context(), "tcp", "cdn.discordapp.com:443")
	if c := f.calls(); len(c) != 2 || c[0] != "162.159.130.233:443" || c[1] != "[2606:4700::6810:1]:443" {
		t.Errorf("dialled %v, want IPv4 first", c)
	}
}

func TestAttachDialerPortAndEmptyAnswer(t *testing.T) {
	t.Parallel()
	f := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("162.159.130.233")}}
	if _, err := f.dialer().DialContext(t.Context(), "tcp", "cdn.discordapp.com:80"); !errors.Is(err, addrfilter.ErrRefused) {
		t.Errorf("port 80: error = %v, want ErrRefused", err)
	}
	empty := &fakeDialer{}
	if _, err := empty.dialer().DialContext(t.Context(), "tcp", "cdn.discordapp.com:443"); !errors.Is(err, addrfilter.ErrRefused) {
		t.Errorf("no address: error = %v, want ErrRefused", err)
	}
	if c := append(f.calls(), empty.calls()...); len(c) != 0 {
		t.Errorf("dialled %v", c)
	}
}

// TestAttachControl checks the socket-level hook the production dialer carries, on a real
// connect to a loopback listener: refused before the connection is made.
func TestAttachControl(t *testing.T) {
	t.Parallel()
	ctl := attachControl(attachFilter())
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

// TestProductionDialerControl dials a loopback listener through the production dialer's own
// net.Dialer: its Control refuses before the connection is made.
func TestProductionDialerControl(t *testing.T) {
	t.Parallel()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	if c, err := productionAttachDialer().dial(t.Context(), "tcp", l.Addr().String()); err == nil {
		_ = c.Close()
		t.Error("dialled a loopback listener")
	} else if !errors.Is(err, addrfilter.ErrRefused) {
		t.Errorf("error = %v, want ErrRefused", err)
	}
}

func TestNewAttachmentClient(t *testing.T) {
	t.Parallel()
	c := NewAttachmentClient()
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport %T", c.Transport)
	}
	if tr.Proxy != nil || !tr.DisableCompression || tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.RootCAs != nil {
		t.Errorf("transport: proxy %v, compression off %v, tls %+v", tr.Proxy != nil, tr.DisableCompression, tr.TLSClientConfig)
	}
	if c.CheckRedirect == nil || !errors.Is(c.CheckRedirect(nil, nil), ErrAttachRedirect) {
		t.Error("redirects not refused")
	}
	f := newAttachmentFetcher(c, "1.2.3")
	if f.timeout != 30*time.Second || f.retryWait != 5*time.Second || f.userAgent != "kei-kun/1.2.3" {
		t.Errorf("fetcher: timeout %v, retry wait %v, user agent %q", f.timeout, f.retryWait, f.userAgent)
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
func cdnServer(tb testing.TB, h http.HandlerFunc) (*attachmentFetcher, *[]time.Duration) {
	tb.Helper()
	return cdnServerProto(tb, false, h)
}

// cdnServerProto is cdnServer, speaking HTTP/2 when h2 is set (as Discord's CDN does).
func cdnServerProto(tb testing.TB, h2 bool, h http.HandlerFunc) (*attachmentFetcher, *[]time.Duration) {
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
func cdnFetcher(tb testing.TB, pool *x509.CertPool, conn func(ctx context.Context) (net.Conn, error)) (*attachmentFetcher, *[]time.Duration) {
	tb.Helper()
	fd := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("162.159.130.233")}, conn: conn}
	client := newAttachmentClient(fd.dialer(), &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	tb.Cleanup(client.CloseIdleConnections)
	f := newAttachmentFetcher(client, "test")
	var waits []time.Duration
	f.wait = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	return f, &waits
}

// memSink is an attachSink in memory, counting resets.
type memSink struct {
	bytes.Buffer
	resets int
	fail   error
}

func (m *memSink) Write(p []byte) (int, error) {
	if m.fail != nil {
		return 0, m.fail
	}
	return m.Buffer.Write(p)
}

func (m *memSink) Reset() error {
	m.resets++
	m.Buffer.Reset()
	return nil
}

const cdnURL = "https://cdn.discordapp.com/attachments/1/2/a.png"

func TestAttachFetchStreams(t *testing.T) {
	t.Parallel()
	body := bytes.Repeat([]byte("kei"), 1000)
	var got http.Header
	f, waits := cdnServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write(body)
	})
	var sink memSink
	if err := f.Fetch(t.Context(), cdnURL, int64(len(body)), &sink); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sink.Bytes(), body) || sink.resets != 0 || len(*waits) != 0 {
		t.Errorf("got %d bytes, %d resets, waits %v", sink.Len(), sink.resets, *waits)
	}
	if got.Get("User-Agent") != "kei-kun/test" || got.Get("Accept-Encoding") != "" {
		t.Errorf("request headers %v", got)
	}
}

func TestAttachFetchSizeCap(t *testing.T) {
	t.Parallel()
	const maxSize = 1000
	tests := []struct {
		name    string
		n       int
		chunked bool
		want    error
		maxRead int // the most bytes the sink may see
	}{
		{"at the cap", maxSize, false, nil, maxSize},
		{"at the cap, chunked", maxSize, true, nil, maxSize},
		{"header over the cap", maxSize + 1, false, ErrAttachTooLarge, 0},
		{"body over the cap", 50 * maxSize, true, ErrAttachTooLarge, maxSize + 1},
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
			var sink memSink
			err := f.Fetch(t.Context(), cdnURL, maxSize, &sink)
			if !errors.Is(err, tt.want) || (tt.want == nil && err != nil) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if sink.Len() > tt.maxRead {
				t.Errorf("sink got %d bytes, want at most %d", sink.Len(), tt.maxRead)
			}
		})
	}
}

func TestAttachFetchRedirectRefused(t *testing.T) {
	t.Parallel()
	var followed atomic.Bool
	f, _ := cdnServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			followed.Store(true)
			return
		}
		http.Redirect(w, r, "https://media.discordapp.net/next", http.StatusFound)
	})
	err := f.Fetch(t.Context(), cdnURL, 100, &memSink{})
	if !errors.Is(err, ErrAttachRedirect) || followed.Load() {
		t.Errorf("error = %v, followed %v; want ErrAttachRedirect, not followed", err, followed.Load())
	}
}

func TestAttachFetchStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		codes    []int // per request; the last repeats
		want     error
		status   int // an *AttachStatusError's code; 0 for none
		requests int32
	}{
		{"not found", []int{404}, ErrAttachGone, 0, 1},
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
			var sink memSink
			err := f.Fetch(t.Context(), cdnURL, 100, &sink)
			var se *AttachStatusError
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
				if sink.String() != "attempt 1" || sink.resets != 1 {
					t.Errorf("sink %q after %d resets, want the retry's body alone", sink.String(), sink.resets)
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

func TestAttachFetchEncodingRefused(t *testing.T) {
	t.Parallel()
	f, _ := cdnServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Content-Encoding"] = []string{"identity", "gzip"}
		_, _ = w.Write([]byte{0x1f, 0x8b})
	})
	if err := f.Fetch(t.Context(), cdnURL, 100, &memSink{}); !errors.Is(err, ErrAttachEncoding) {
		t.Errorf("error = %v, want ErrAttachEncoding", err)
	}
}

// TestAttachFetchCutBody aborts the body mid-stream on the first request, over HTTP/1.1 (the
// connection closed) and HTTP/2 (a stream error): retried once.
func TestAttachFetchCutBody(t *testing.T) {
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
	var sink memSink
	if err := f.Fetch(t.Context(), cdnURL, 100, &sink); err != nil || sink.String() != "whole" || len(*waits) != 1 {
		t.Errorf("error %v, sink %q, waits %v", err, sink.String(), *waits)
	}
}

// hangUp never answers r: it waits for the client to give up, then drops the connection. A
// handler that just returned would send an empty 200, which can reach the client as its deadline
// fires and pass for a download.
func hangUp(r *http.Request) {
	<-r.Context().Done()
	panic(http.ErrAbortHandler) //nolint:forbidigo // no response at all, not an empty one
}

// TestAttachFetchTimeout runs in a synctest bubble over an in-memory network: each attempt's
// deadline fires only once its request is held by the handler, whatever the machine's load.
func TestAttachFetchTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var n atomic.Int32
		f, waits := pipeCDNServer(t, func(_ http.ResponseWriter, r *http.Request) {
			n.Add(1)
			hangUp(r)
		})
		err := f.Fetch(t.Context(), cdnURL, 100, &memSink{})
		if !errors.Is(err, ErrAttachTimeout) || err.Error() != ErrAttachTimeout.Error() {
			t.Errorf("error = %v, want ErrAttachTimeout", err)
		}
		if n.Load() != 2 || len(*waits) != 1 {
			t.Errorf("%d requests, waits %v; want one retry", n.Load(), *waits)
		}
	})
}

// pipeCDNServer is cdnServer over net.Pipe connections instead of TCP, for synctest bubbles.
func pipeCDNServer(tb testing.TB, h http.HandlerFunc) (*attachmentFetcher, *[]time.Duration) {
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
	return &net.TCPAddr{IP: net.IPv4(162, 159, 130, 233), Port: attachPort}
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

func TestAttachFetchCallerCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	var n atomic.Int32
	f, waits := cdnServer(t, func(_ http.ResponseWriter, r *http.Request) {
		n.Add(1)
		cancel()
		hangUp(r)
	})
	err := f.Fetch(ctx, cdnURL, 100, &memSink{})
	if !errors.Is(err, context.Canceled) || n.Load() != 1 || len(*waits) != 0 {
		t.Errorf("error %v, %d requests, waits %v; want the cancel, no retry", err, n.Load(), *waits)
	}
}

func TestAttachFetchSinkFailure(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	f, _ := cdnServer(t, func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		_, _ = w.Write([]byte("data"))
	})
	disk := errors.New("disk full")
	err := f.Fetch(t.Context(), cdnURL, 100, &memSink{fail: disk})
	if !errors.Is(err, disk) || n.Load() != 1 {
		t.Errorf("error %v after %d requests, want the sink's error and no retry", err, n.Load())
	}
}

func TestAttachFetchURLChecked(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	f, _ := cdnServer(t, func(http.ResponseWriter, *http.Request) { n.Add(1) })
	for _, u := range []string{"http://cdn.discordapp.com/a", "https://evil.example/a", "https://cdn.discordapp.com:444/a"} {
		if err := f.Fetch(t.Context(), u, 100, &memSink{}); !errors.Is(err, ErrAttachURL) {
			t.Errorf("%s: error = %v, want ErrAttachURL", u, err)
		}
	}
	if n.Load() != 0 {
		t.Errorf("%d requests sent", n.Load())
	}
}

// TestAttachFetchUntrusted serves a certificate the client doesn't trust: refused, not retried.
func TestAttachFetchUntrusted(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	fd := &fakeDialer{
		addrs: []netip.Addr{netip.MustParseAddr("162.159.130.233")},
		conn: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		},
	}
	f := newAttachmentFetcher(newAttachmentClient(fd.dialer(), nil), "test")
	f.wait = func(context.Context, time.Duration) error { t.Error("retried"); return nil }
	if err := f.Fetch(t.Context(), cdnURL, 100, &memSink{}); !errors.Is(err, ErrAttachConnect) {
		t.Errorf("error = %v, want ErrAttachConnect", err)
	}
}

// TestAttachFetchAddressRefused resolves the host to loopback through the real filter: the error
// names the refusal, and nothing is retried.
func TestAttachFetchAddressRefused(t *testing.T) {
	t.Parallel()
	fd := &fakeDialer{addrs: []netip.Addr{netip.MustParseAddr("64:ff9b::7f00:1")}}
	f := newAttachmentFetcher(newAttachmentClient(fd.dialer(), nil), "test")
	f.wait = func(context.Context, time.Duration) error { t.Error("retried"); return nil }
	err := f.Fetch(t.Context(), cdnURL, 100, &memSink{})
	if !errors.Is(err, ErrAttachAddress) || err.Error() != ErrAttachAddress.Error() || len(fd.calls()) != 0 {
		t.Errorf("error = %v, dialled %v; want ErrAttachAddress, nothing dialled", err, fd.calls())
	}
}
