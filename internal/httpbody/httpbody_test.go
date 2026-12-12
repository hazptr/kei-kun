package httpbody

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func gzipped(tb testing.TB, s string) []byte {
	tb.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := io.WriteString(zw, s); err != nil {
		tb.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

func TestGzipped(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		lines   []string
		want    bool
		wantErr bool
	}{
		{"none", nil, false, false},
		{"identity", []string{"identity"}, false, false},
		{"gzip", []string{"gzip"}, true, false},
		{"x-gzip, upper case", []string{" X-GZIP "}, true, false},
		{"gzip with identity", []string{"identity, gzip"}, true, false},
		{"brotli", []string{"br"}, false, true},
		{"gzip twice", []string{"gzip, gzip"}, false, true},
		{"over two lines", []string{"gzip", "deflate"}, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := http.Header{}
			for _, l := range tt.lines {
				h.Add("Content-Encoding", l)
			}
			got, err := Gzipped(h)
			if got != tt.want || (err != nil) != tt.wantErr || (err != nil && !errors.Is(err, ErrEncoding)) {
				t.Errorf("Gzipped(%q) = %v, %v", tt.lines, got, err)
			}
		})
	}
}

func TestReader(t *testing.T) {
	t.Parallel()
	const limit = 1 << 10
	tests := []struct {
		name      string
		gzip      bool
		size      int
		wantRead  int
		wantLarge bool
	}{
		{"under the cap", false, 10, 10, false},
		{"at the cap", false, limit, limit, false},
		{"over the cap", false, limit + 100, limit + 1, true},
		{"gzip at the cap", true, limit, limit, false},
		{"gzip bomb", true, 64 * limit, limit + 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			body := []byte(strings.Repeat("a", tt.size))
			h := http.Header{}
			if tt.gzip {
				body = gzipped(t, string(body))
				h.Set("Content-Encoding", "gzip")
			}
			r, err := Open(h, bytes.NewReader(body), limit)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tt.wantRead || r.TooLarge() != tt.wantLarge || r.Gzipped() != tt.gzip {
				t.Errorf("read %d (want %d), TooLarge %v, Gzipped %v", len(got), tt.wantRead, r.TooLarge(), r.Gzipped())
			}
			if err := r.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
	}
}

func TestOpenErrors(t *testing.T) {
	t.Parallel()
	gz := http.Header{"Content-Encoding": {"gzip"}}
	if _, err := Open(http.Header{"Content-Encoding": {"br"}}, strings.NewReader("x"), 10); !errors.Is(err, ErrEncoding) {
		t.Errorf("brotli: %v", err)
	}
	if _, err := Open(gz, strings.NewReader(strings.Repeat("x", 20)), 10); !errors.Is(err, gzip.ErrHeader) {
		t.Errorf("not gzip: %v", err)
	}
	if _, err := Open(gz, strings.NewReader("\x1f\x8b"), 10); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("header cut short: %v", err)
	}
	corrupt := gzipped(t, "hello")
	corrupt[len(corrupt)-5] ^= 0xff
	r, err := Open(gz, bytes.NewReader(corrupt), 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(r); !errors.Is(err, gzip.ErrChecksum) {
		t.Errorf("bad checksum: %v", err)
	}
}
