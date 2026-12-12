package extrepos

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fixedNow() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) }

func allowAll(string, string, syscall.RawConn) error { return nil }

// tlsServer starts an https test server and returns a Fetcher that trusts it and dials any
// address (the filter has its own tests).
func tlsServer(tb testing.TB, h http.HandlerFunc) (*httptest.Server, *Fetcher) {
	tb.Helper()
	return tlsServerDialing(tb, allowAll, h)
}

// tlsServerDialing is tlsServer with control checking each dial.
func tlsServerDialing(tb testing.TB, control func(string, string, syscall.RawConn) error, h http.HandlerFunc) (*httptest.Server, *Fetcher) {
	tb.Helper()
	srv := httptest.NewTLSServer(h)
	tb.Cleanup(srv.Close)
	// Every httptest TLS server uses the same certificate, so this pool trusts them all.
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	client := newHTTPClient(control, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	tb.Cleanup(client.CloseIdleConnections)
	return srv, NewFetcher(client, "test", fixedNow)
}

func gzipped(tb testing.TB, b []byte) []byte {
	tb.Helper()
	return gzipStream(tb, bytes.NewReader(b))
}

func gzipStream(tb testing.TB, r io.Reader) []byte {
	tb.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := io.Copy(zw, r); err != nil {
		tb.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

// pattern is an endless, non-uniform byte stream, so a hash of its prefix depends on the length.
type pattern struct{ n int }

func (p *pattern) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = byte(p.n % 251)
		p.n++
	}
	return len(b), nil
}

func patternOf(n int64) io.Reader { return io.LimitReader(&pattern{}, n) }

func patternHash(tb testing.TB, n int64) [sha256.Size]byte {
	tb.Helper()
	h := sha256.New()
	if _, err := io.Copy(h, patternOf(n)); err != nil {
		tb.Fatal(err)
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}

func TestFetchConditional(t *testing.T) {
	t.Parallel()
	const etag = `W/"abc"`
	const lastMod = "Wed, 09 Dec 2026 10:00:00 GMT"
	body := []byte(`[{"pkg":"a"}]`)
	srv, f := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "kei-kun/test" || r.Header.Get("Accept-Encoding") != "gzip" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", lastMod)
		inm, ims := r.Header.Get("If-None-Match"), r.Header.Get("If-Modified-Since")
		if (inm == etag && ims == "") || (inm == "" && ims == lastMod) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(body)
	})
	tests := []struct {
		name        string
		v           Validators
		notModified bool
	}{
		{"no validators", Validators{}, false},
		{"etag", Validators{ETag: etag}, true},
		{"stale etag", Validators{ETag: `W/"old"`}, false},
		{"last modified alone", Validators{LastModified: lastMod}, true},
		{"etag wins over last modified", Validators{ETag: etag, LastModified: lastMod}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := f.Fetch(t.Context(), srv.URL+"/index.min.json", tt.v)
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if got.NotModified != tt.notModified {
				t.Fatalf("NotModified = %v, want %v", got.NotModified, tt.notModified)
			}
			if got.Validators != (Validators{ETag: etag, LastModified: lastMod}) {
				t.Errorf("Validators = %+v", got.Validators)
			}
			if tt.notModified {
				if got.Body != nil || got.Hash != ([sha256.Size]byte{}) {
					t.Errorf("304 has a body or hash")
				}
				return
			}
			if !bytes.Equal(got.Body, body) || got.Hash != sha256.Sum256(body) || got.TooLarge {
				t.Errorf("got body %q, TooLarge %v", got.Body, got.TooLarge)
			}
		})
	}
}

func TestFetchLongValidatorsDropped(t *testing.T) {
	t.Parallel()
	long := `"` + strings.Repeat("a", maxValidator) + `"`
	srv, f := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", long)
		w.Header().Set("Last-Modified", "Wed, 09 Dec 2026 10:00:00 GMT")
		_, _ = w.Write([]byte("[]"))
	})
	got, err := f.Fetch(t.Context(), srv.URL, Validators{})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got.Validators != (Validators{LastModified: "Wed, 09 Dec 2026 10:00:00 GMT"}) {
		t.Errorf("Validators = %+v", got.Validators)
	}
}

// TestFetchValidatorsNotASCIIDropped: a validator with a byte outside printable ASCII (here not
// UTF-8, which Postgres refuses as text) is dropped, the other kept.
func TestFetchValidatorsNotASCIIDropped(t *testing.T) {
	t.Parallel()
	for _, etag := range []string{"W/\"caf\xe9\"", "\"caf\u00e9\""} {
		srv, f := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header()["Etag"] = []string{etag}
			w.Header().Set("Last-Modified", "Wed, 09 Dec 2026 10:00:00 GMT")
			_, _ = w.Write([]byte("[]"))
		})
		got, err := f.Fetch(t.Context(), srv.URL, Validators{})
		if err != nil {
			t.Fatalf("Fetch(%q): %v", etag, err)
		}
		if got.Validators != (Validators{LastModified: "Wed, 09 Dec 2026 10:00:00 GMT"}) {
			t.Errorf("ETag %q: Validators = %+v", etag, got.Validators)
		}
	}
	if got := validator("\"a\x7fb\""); got != "" {
		t.Errorf("validator(DEL) = %q", got)
	}
	if got := validator(`W/"a-b c!~"`); got != `W/"a-b c!~"` {
		t.Errorf("validator(printable) = %q", got)
	}
}

func TestFetchURLRefused(t *testing.T) {
	t.Parallel()
	called := make(chan struct{}, 1)
	srv, f := tlsServer(t, func(http.ResponseWriter, *http.Request) { called <- struct{}{} })
	host := strings.TrimPrefix(srv.URL, "https://")
	for _, raw := range []string{
		"http://" + host + "/index.json",
		"https://user:pass@" + host + "/index.json",
		"https://user@" + host + "/index.json",
		"https:///index.json",
		"ftp://" + host,
		"://",
	} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			if _, err := f.Fetch(t.Context(), raw, Validators{}); !errors.Is(err, ErrURL) {
				t.Errorf("Fetch error = %v, want ErrURL", err)
			}
		})
	}
	t.Cleanup(func() {
		if len(called) != 0 {
			t.Errorf("a refused URL reached the server")
		}
	})
}

func TestFetchBody(t *testing.T) {
	t.Parallel()
	plain := []byte(`{"extensionList":{"extensions":[]}}`)
	gz := gzipped(t, plain)
	tests := []struct {
		name      string
		encodings []string // Content-Encoding lines
		length    int      // Content-Length when not zero
		send      []byte
		want      []byte
		wantErr   error
	}{
		{"identity", nil, 0, plain, plain, nil},
		{"identity named", []string{"identity"}, 0, plain, plain, nil},
		{"gzip", []string{"gzip"}, 0, gz, plain, nil},
		{"gzip upper case", []string{" GZIP "}, 0, gz, plain, nil},
		{"identity and gzip", []string{"identity", "gzip"}, 0, gz, plain, nil},
		{"empty body", nil, 0, nil, []byte{}, nil},
		{"two encodings in a line", []string{"gzip, gzip"}, 0, gz, nil, ErrEncoding},
		{"two encoding lines", []string{"gzip", "gzip"}, 0, gz, nil, ErrEncoding},
		{"unsupported encoding", []string{"br"}, 0, plain, nil, ErrEncoding},
		{"corrupt gzip", []string{"gzip"}, 0, []byte("this is not a gzip stream at all"), nil, ErrEncoding},
		{"truncated gzip", []string{"gzip"}, 0, gz[:len(gz)-12], nil, ErrTruncated},
		{"short Content-Length", nil, len(plain) + 100, plain, nil, ErrTruncated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv, f := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
				for _, e := range tt.encodings {
					w.Header().Add("Content-Encoding", e)
				}
				if tt.length != 0 {
					w.Header().Set("Content-Length", strconv.Itoa(tt.length))
				}
				_, _ = w.Write(tt.send)
			})
			got, err := f.Fetch(t.Context(), srv.URL, Validators{})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || err.Error() != tt.wantErr.Error() {
					t.Errorf("Fetch error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if got.TooLarge || !bytes.Equal(got.Body, tt.want) || got.Body == nil || got.Hash != sha256.Sum256(tt.want) {
				t.Errorf("TooLarge = %v, body %q", got.TooLarge, got.Body)
			}
		})
	}
}

// TestFetchLargeBodies streams its bodies and runs alone, one case at a time: each case holds
// up to 32 MiB in the fetcher, on a host the tests share.
func TestFetchLargeBodies(t *testing.T) { //nolint:paralleltest // sequential to bound memory, see above
	tests := []largeBody{
		{"exactly the cap", true, maxBody, false},
		{"gzip bomb", true, maxBody + 1<<20, true},
		{"plain over the cap", false, maxBody + 1<<10, true},
	}
	for _, tt := range tests {
		checkLargeBody(t, tt)
	}
}

type largeBody struct {
	name     string
	gzip     bool
	size     int64
	tooLarge bool
}

func checkLargeBody(t *testing.T, tt largeBody) {
	t.Helper()
	var gz []byte
	if tt.gzip {
		gz = gzipStream(t, patternOf(tt.size))
	}
	srv, f := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if tt.gzip {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gz)
			return
		}
		w.Header().Set("Content-Length", strconv.FormatInt(tt.size, 10))
		_, _ = io.Copy(w, patternOf(tt.size))
	})
	hashed := min(tt.size, maxBody+1)
	want := patternHash(t, hashed)
	for range 2 { // the same body hashes the same every time
		got, err := f.Fetch(t.Context(), srv.URL, Validators{})
		if err != nil {
			t.Errorf("%s: Fetch: %v", tt.name, err)
			return
		}
		if got.TooLarge != tt.tooLarge || got.Hash != want {
			t.Errorf("%s: TooLarge = %v, hash matches the first %d bytes: %v", tt.name, got.TooLarge, hashed, got.Hash == want)
		}
		if tt.tooLarge != (got.Body == nil) || (!tt.tooLarge && int64(len(got.Body)) != tt.size) {
			t.Errorf("%s: body length %d", tt.name, len(got.Body))
		}
	}
}

func TestFetchStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		code       int
		retryAfter string
		want       time.Duration
	}{
		{"429 seconds", http.StatusTooManyRequests, "120", 2 * time.Minute},
		{"503 date", http.StatusServiceUnavailable, fixedNow().Add(90 * time.Minute).Format(http.TimeFormat), 90 * time.Minute},
		{"429 capped", http.StatusTooManyRequests, "86400", maxRetryAfter},
		{"429 without", http.StatusTooManyRequests, "", 0},
		{"500 ignores Retry-After", http.StatusInternalServerError, "120", 0},
		{"304 without validators", http.StatusNotModified, "", 0},
		{"404", http.StatusNotFound, "", 0},
		{"410", http.StatusGone, "", 0},
		{"204", http.StatusNoContent, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv, f := tlsServer(t, func(w http.ResponseWriter, _ *http.Request) {
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(tt.code)
			})
			_, err := f.Fetch(t.Context(), srv.URL, Validators{})
			se, ok := errors.AsType[*StatusError](err)
			if !ok {
				t.Fatalf("Fetch error = %v, want *StatusError", err)
			}
			if se.Code != tt.code || se.RetryAfter != tt.want {
				t.Errorf("got %d %v, want %d %v", se.Code, se.RetryAfter, tt.code, tt.want)
			}
		})
	}
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	now := fixedNow()
	tests := []struct {
		name string
		in   string
		want time.Duration
	}{
		{"empty", "", 0},
		{"seconds", " 30 ", 30 * time.Second},
		{"zero", "0", 0},
		{"negative", "-5", 0},
		{"just past the cap", "21601", maxRetryAfter},
		{"overflowing int64", "99999999999999999999999999", maxRetryAfter},
		{"date", now.Add(time.Hour).Format(http.TimeFormat), time.Hour},
		{"past date", now.Add(-time.Hour).Format(http.TimeFormat), 0},
		{"far date", now.Add(48 * time.Hour).Format(http.TimeFormat), maxRetryAfter},
		{"garbage", "soon", 0},
		{"digits and garbage", "12s", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := retryAfter(tt.in, now); got != tt.want {
				t.Errorf("retryAfter(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestFetchRedirects(t *testing.T) {
	t.Parallel()
	var srvURL string
	longHost := strings.Repeat("a", 150) + ".example"
	srv, f := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/insecure":
			http.Redirect(w, r, strings.Replace(srvURL, "https://", "http://", 1)+"/secret/path?q=1", http.StatusFound)
		case r.URL.Path == "/userinfo":
			http.Redirect(w, r, strings.Replace(srvURL, "https://", "https://user:pass@", 1)+"/hop/0", http.StatusFound)
		case r.URL.Path == "/long":
			http.Redirect(w, r, "http://"+longHost+"/x", http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/hop/"):
			n, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/hop/"))
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if n == 0 {
				w.Header().Set("ETag", `"final"`)
				_, _ = w.Write([]byte("[]"))
				return
			}
			http.Redirect(w, r, "/hop/"+strconv.Itoa(n-1), http.StatusMovedPermanently)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	srvURL = srv.URL
	host := strings.TrimPrefix(srvURL, "https://")
	hostname, _, _ := net.SplitHostPort(host)
	tests := []struct {
		name    string
		path    string
		wantErr string // "" when followed
	}{
		{"three redirects followed", "/hop/3", ""},
		{"four redirects refused", "/hop/4", "redirect refused: more than 3"},
		{"redirect to http refused", "/insecure", "redirect refused: to http://" + hostname},
		{"redirect with user info refused", "/userinfo", "redirect refused: to https://" + hostname},
		{"long host cut", "/long", "redirect refused: to http://" + longHost[:maxRedirectHost] + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := f.Fetch(t.Context(), srvURL+tt.path, Validators{})
			if tt.wantErr != "" {
				if !errors.Is(err, ErrRedirect) || err.Error() != tt.wantErr {
					t.Errorf("Fetch error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got.Validators.ETag != `"final"` || string(got.Body) != "[]" {
				t.Errorf("Fetch = %+v, %v", got, err)
			}
		})
	}
}

// TestFetchRedirectHopFiltered redirects to a second server whose address the dial check
// refuses: every hop's dial goes through the filter, not just the first.
func TestFetchRedirectHopFiltered(t *testing.T) {
	t.Parallel()
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(target.Close)
	targetAddr := strings.TrimPrefix(target.URL, "https://")
	refuseTarget := func(_, address string, _ syscall.RawConn) error {
		if address == targetAddr {
			return ErrAddressRefused
		}
		return nil
	}
	srv, f := tlsServerDialing(t, refuseTarget, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/index.json", http.StatusFound)
	})
	_, err := f.Fetch(t.Context(), srv.URL, Validators{})
	if !errors.Is(err, ErrAddressRefused) || err.Error() != ErrAddressRefused.Error() {
		t.Errorf("Fetch error = %v, want ErrAddressRefused", err)
	}
}

func TestFetchUntrustedCertificate(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	client := newHTTPClient(allowAll, &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12})
	t.Cleanup(client.CloseIdleConnections)
	_, err := NewFetcher(client, "test", fixedNow).Fetch(t.Context(), srv.URL, Validators{})
	if !errors.Is(err, ErrTLS) || err.Error() != ErrTLS.Error() {
		t.Errorf("Fetch error = %v, want ErrTLS", err)
	}
}

func TestClassify(t *testing.T) {
	t.Parallel()
	resolver := "192.168.1.1:53"
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"dns", &url.Error{Op: "Get", URL: "https://x", Err: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "x", Server: resolver}}}, ErrDNS},
		{"connect", &url.Error{Op: "Get", URL: "https://x", Err: &net.OpError{Op: "dial", Net: "tcp", Source: &net.TCPAddr{IP: net.IPv4(192, 168, 1, 1)}, Err: syscall.ECONNREFUSED}}, ErrConnect},
		{"address refused", &url.Error{Op: "Get", URL: "https://x", Err: &net.OpError{Op: "dial", Err: errors.Join(ErrAddressRefused, errors.New("192.168.1.1"))}}, ErrAddressRefused},
		{"tls", &url.Error{Op: "Get", URL: "https://x", Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}}, ErrTLS},
		{"tls alert", &url.Error{Op: "Get", URL: "https://x", Err: &net.OpError{Op: "remote error", Err: tls.AlertError(40)}}, ErrTLS},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := classify(tt.err)
			if !errors.Is(got, tt.want) || got.Error() != tt.want.Error() {
				t.Errorf("classify = %q, want %q", got, tt.want)
			}
			if strings.Contains(got.Error(), "192.168") {
				t.Errorf("text leaks a local address: %q", got)
			}
		})
	}
}

func TestFetchSlowBodyCut(t *testing.T) {
	t.Parallel()
	flushed := make(chan struct{})
	srv, f := tlsServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("[{"))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		close(flushed)
		<-r.Context().Done()
	})
	// The limit covers the TLS handshake too, which can take most of a second on a loaded
	// runner; 3 s leaves room for the body to start before the cut.
	f.timeout = 3 * time.Second
	_, err := f.Fetch(t.Context(), srv.URL, Validators{})
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("Fetch error = %v, want ErrTimeout", err)
	}
	select {
	case <-flushed:
	default:
		t.Errorf("cut before the body started")
	}
}

func TestFetchCallerContext(t *testing.T) {
	t.Parallel()
	srv, f := tlsServer(t, func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	t.Run("canceled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := f.Fetch(ctx, srv.URL, Validators{})
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrTimeout) {
			t.Errorf("Fetch error = %v, want context.Canceled", err)
		}
	})
	t.Run("parent deadline", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		_, err := f.Fetch(ctx, srv.URL, Validators{})
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrTimeout) {
			t.Errorf("Fetch error = %v, want context.DeadlineExceeded", err)
		}
	})
}

func TestNewFetcherDefaults(t *testing.T) {
	t.Parallel()
	f := NewFetcher(NewHTTPClient(false), "1.2.3", fixedNow)
	if f.timeout != 30*time.Second || f.userAgent != "kei-kun/1.2.3" {
		t.Errorf("timeout %v, user agent %q", f.timeout, f.userAgent)
	}
}

// TestHTTPClientRefusesLoopback runs the production client against a loopback server: the
// filter is wired into the dialer, and the opt-in doesn't lift loopback.
func TestHTTPClientRefusesLoopback(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	for _, allowPrivate := range []bool{false, true} {
		t.Run(strconv.FormatBool(allowPrivate), func(t *testing.T) {
			t.Parallel()
			f := NewFetcher(NewHTTPClient(allowPrivate), "test", fixedNow)
			_, err := f.Fetch(t.Context(), srv.URL, Validators{})
			if !errors.Is(err, ErrAddressRefused) || err.Error() != ErrAddressRefused.Error() {
				t.Errorf("Fetch error = %v, want ErrAddressRefused", err)
			}
		})
	}
}

func TestAddrFilter(t *testing.T) {
	t.Parallel()
	tests := []struct {
		address string
		allowed bool // by default
		optIn   bool // with allowPrivate
	}{
		// IPv4: each listed range, the private ranges, and what isn't global unicast.
		{"0.1.2.3:443", false, false},
		{"10.0.0.1:443", false, true},
		{"100.64.0.1:443", false, true},
		{"100.127.255.254:443", false, true},
		{"127.0.0.1:443", false, false},
		{"169.254.169.254:443", false, false},
		{"172.16.0.1:443", false, true},
		{"172.31.255.1:443", false, true},
		{"192.0.0.8:443", false, false},
		{"192.0.2.1:443", false, false},
		{"192.88.99.1:443", false, false},
		{"192.168.1.1:443", false, true},
		{"198.18.0.1:443", false, false},
		{"198.19.255.1:443", false, false},
		{"198.51.100.1:443", false, false},
		{"203.0.113.1:443", false, false},
		{"224.0.0.1:443", false, false},
		{"240.0.0.1:443", false, false},
		{"255.255.255.255:443", false, false},
		{"8.8.8.8:443", true, true},
		{"185.199.108.133:443", true, true},
		{"100.128.0.1:443", true, true},
		// IPv6: outside 2000::/3, each excluded range, and the 2000::/3 remainder.
		{"[::]:443", false, false},
		{"[::1]:443", false, false},
		{"[64:ff9b::808:808]:443", false, false},
		{"[100::1]:443", false, false},
		{"[4000::1]:443", false, false},
		{"[ff02::1]:443", false, false},
		{"[fc00::1]:443", false, true},
		{"[fd12:3456::1]:443", false, true},
		{"[fe80::1%eth0]:443", false, false},
		{"[2001::1]:443", false, false},
		{"[2001:1ff:ffff::1]:443", false, false},
		{"[2001:db8::1]:443", false, false},
		{"[2002:c000:204::1]:443", false, false},
		{"[3fff::1]:443", false, false},
		{"[2606:4700::1111]:443", true, true},
		{"[2001:4860:4860::8888]:443", true, true},
		{"[2a00:1450::1%eth0]:443", true, true},
		// IPv4-mapped: unmapped, then checked as IPv4.
		{"[::ffff:10.0.0.1]:443", false, true},
		{"[::ffff:127.0.0.1]:443", false, false},
		{"[::ffff:8.8.8.8]:443", true, true},
		// Not an address.
		{"example.org:443", false, false},
	}
	def, optIn := newAddrFilter(false), newAddrFilter(true)
	for _, tt := range tests {
		t.Run(tt.address, func(t *testing.T) {
			t.Parallel()
			for _, c := range []struct {
				f    addrFilter
				want bool
			}{{def, tt.allowed}, {optIn, tt.optIn}} {
				err := c.f.control("tcp", tt.address, nil)
				if c.want && err != nil {
					t.Errorf("allowPrivate=%v: refused: %v", c.f.allowPrivate, err)
				}
				if !c.want && !errors.Is(err, ErrAddressRefused) {
					t.Errorf("allowPrivate=%v: error = %v, want ErrAddressRefused", c.f.allowPrivate, err)
				}
			}
		})
	}
}
