package imagetext

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// serve answers every request on a Unix socket with h, and returns the socket.
func serve(tb testing.TB, h http.HandlerFunc) string {
	tb.Helper()
	socket := filepath.Join(tb.TempDir(), "ocr.sock")
	l, err := (&net.ListenConfig{}).Listen(tb.Context(), "unix", socket)
	if err != nil {
		tb.Fatal(err)
	}
	srv := &httptest.Server{Listener: l, Config: &http.Server{Handler: h}}
	srv.Start()
	tb.Cleanup(srv.Close)
	return socket
}

func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestClientRead(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		status int
		body   string
		want   error // nil: some other error
	}{
		{"busy", 503, `{"error":"busy"}`, ErrBusy},
		{"no AVX2", 503, `{"error":"no_avx2"}`, ErrNotRunning},
		{"too large", 413, `{"error":"too_large"}`, ErrRefused},
		{"unsupported", 415, `{"error":"unsupported"}`, ErrRefused},
		{"slow to decode", 422, `{"error":"timeout"}`, ErrRefused},
		{"failed", 500, `{"error":"internal"}`, nil},
		{"no JSON", 200, `<html>`, nil},
		{"too long", 200, `{"lines":[{"text":"` + strings.Repeat("a", maxAnswer) + `"}]}`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			text, err := newClient(serve(t, answer(tt.status, tt.body))).Read(t.Context(), []byte("img"))
			if err == nil || text.Lines != nil {
				t.Fatalf("Read = %v, %v; want an error", text, err)
			}
			for _, sentinel := range []error{ErrBusy, ErrNotRunning, ErrRefused} {
				if errors.Is(err, sentinel) != (tt.want == sentinel) { //nolint:errorlint // the case's own sentinel
					t.Errorf("error %v matches %v: %v", err, sentinel, errors.Is(err, sentinel))
				}
			}
		})
	}
}

func TestClientReadText(t *testing.T) {
	t.Parallel()
	c := newClient(serve(t, func(w http.ResponseWriter, r *http.Request) {
		if b, _ := io.ReadAll(r.Body); r.Method != http.MethodPost || r.URL.Path != "/v1/read" || string(b) != "img" {
			t.Errorf("%s %s %q", r.Method, r.URL.Path, b)
		}
		answer(200, `{"lines":[{"text":"HTTP error 403","confidence":0.99}]}`)(w, r)
	}))
	text, err := c.Read(t.Context(), []byte("img"))
	if want := (Text{Lines: []Line{{Text: "HTTP error 403", Confidence: 0.99}}}); err != nil || !reflect.DeepEqual(text, want) {
		t.Errorf("Read = %v, %v; want %v", text, err, want)
	}
}

func TestClientCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		socket  func(testing.TB) string
		state   State
		version string
		err     bool
	}{
		{"running", func(tb testing.TB) string {
			tb.Helper()
			return serve(tb, answer(200, `{"version":"1.2.3"}`))
		}, StateRunning, "1.2.3", false},
		{"no AVX2", func(tb testing.TB) string {
			tb.Helper()
			return serve(tb, answer(503, `{"error":"no_avx2"}`))
		}, StateNoAVX2, "", false},
		{"other failure", func(tb testing.TB) string {
			tb.Helper()
			return serve(tb, answer(500, ``))
		}, StateNotRunning, "", true},
		{"no socket", func(tb testing.TB) string {
			tb.Helper()
			return filepath.Join(tb.TempDir(), "ocr.sock")
		}, StateNotRunning, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			state, version, err := newClient(tt.socket(t)).Check(t.Context())
			if state != tt.state || version != tt.version || (err != nil) != tt.err {
				t.Errorf("Check = %v, %q, %v; want %v, %q, error %v", state, version, err, tt.state, tt.version, tt.err)
			}
		})
	}
}
