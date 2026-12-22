package server_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/ocr/internal/engine"
	"github.com/hazptr/kei-kun/ocr/internal/hostile"
	"github.com/hazptr/kei-kun/ocr/internal/imagefile"
	"github.com/hazptr/kei-kun/ocr/internal/server"
)

// engineFunc is an engine that is only its Read.
type engineFunc func(ctx context.Context, m *image.RGBA) ([]engine.Line, error)

func (f engineFunc) Read(ctx context.Context, m *image.RGBA) ([]engine.Line, error) { return f(ctx, m) }

// says answers every image with the lines.
func says(lines ...engine.Line) engineFunc {
	return func(context.Context, *image.RGBA) ([]engine.Line, error) { return lines, nil }
}

func picture(tb testing.TB) []byte {
	tb.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 4, 3))); err != nil {
		tb.Fatal(err)
	}
	return b.Bytes()
}

func ask(ctx context.Context, h http.Handler, method, path string, body []byte) (status int, answer string) {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(body)))
	return w.Code, strings.TrimSpace(w.Body.String())
}

func handler(e server.Engine, log io.Writer) *server.Server {
	return server.New(e, "1.2.3", time.Now, slog.New(slog.NewTextHandler(log, nil)))
}

func TestRead(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		engine server.Engine
		body   []byte
		status int
		answer string
	}{
		{
			"lines", says(engine.Line{Text: "HTTP error 403", Confidence: .5}), picture(t), 200,
			`{"lines":[{"text":"HTTP error 403","confidence":0.5}]}`,
		},
		{"no text", says([]engine.Line{}...), picture(t), 200, `{"lines":[]}`},
		{"no image", says(), []byte("text"), 415, `{"error":"unsupported"}`},
		{"four components", says(), hostile.CMYK(9, 9), 415, `{"error":"unsupported"}`},
		{"many pixels", says(), hostile.PNGHeader(9000, 9000), 413, `{"error":"too_large"}`},
		{"many bytes", says(), make([]byte, imagefile.MaxBytes+1), 413, `{"error":"too_large"}`},
		{"engine fails", engineFunc(func(context.Context, *image.RGBA) ([]engine.Line, error) {
			return nil, errors.New("broken")
		}), picture(t), 500, `{"error":"internal"}`},
		{"engine panics", engineFunc(func(context.Context, *image.RGBA) ([]engine.Line, error) {
			panic("broken") //nolint:forbidigo // the panic under test
		}), picture(t), 500, `{"error":"internal"}`},
		{"no AVX2", nil, picture(t), 503, `{"error":"no_avx2"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var log bytes.Buffer
			h := handler(tt.engine, &log)
			for range 2 { // the turn is free again after each
				if status, answer := ask(t.Context(), h, http.MethodPost, "/v1/read", tt.body); status != tt.status || answer != tt.answer {
					t.Errorf("%d %s, want %d %s", status, answer, tt.status, tt.answer)
				}
			}
			if strings.Contains(log.String(), "403") {
				t.Errorf("text read in the log: %s", log.String())
			}
		})
	}
}

// TestReadBodyWithoutLength: a body of unknown length is cut off at the limit.
func TestReadBodyWithoutLength(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/read", io.LimitReader(zeros{}, imagefile.MaxBytes+1))
	r.ContentLength = -1
	w := httptest.NewRecorder()
	handler(says(), io.Discard).ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status %d, want 413", w.Code)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// TestReadOneAtATime: a second image is refused while the first is read, and its caller leaving
// ends the read.
func TestReadOneAtATime(t *testing.T) {
	t.Parallel()
	reading := make(chan struct{})
	h := handler(engineFunc(func(ctx context.Context, _ *image.RGBA) ([]engine.Line, error) {
		close(reading)
		<-ctx.Done()
		return nil, ctx.Err()
	}), io.Discard)
	ctx, leave := context.WithCancel(t.Context())
	done := make(chan struct{})
	img := picture(t)
	go func() {
		defer close(done)
		ask(ctx, h, http.MethodPost, "/v1/read", img)
	}()
	<-reading
	if status, answer := ask(t.Context(), h, http.MethodPost, "/v1/read", img); status != 503 || answer != `{"error":"busy"}` {
		t.Errorf("second image: %d %s", status, answer)
	}
	if status, answer := ask(t.Context(), h, http.MethodGet, "/healthz", nil); status != 200 || answer != `{"version":"1.2.3"}` {
		t.Errorf("health while reading: %d %s", status, answer)
	}
	leave()
	<-done
}

func TestHealth(t *testing.T) {
	t.Parallel()
	if status, answer := ask(t.Context(), handler(nil, io.Discard), http.MethodGet, "/healthz", nil); status != 503 || answer != `{"error":"no_avx2"}` {
		t.Errorf("without AVX2: %d %s", status, answer)
	}
	if status, _ := ask(t.Context(), handler(says(), io.Discard), http.MethodGet, "/v1/read", nil); status != http.StatusMethodNotAllowed {
		t.Errorf("GET /v1/read: %d", status)
	}
}
