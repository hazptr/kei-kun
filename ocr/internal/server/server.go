// Package server answers the bot over HTTP (ADR 0028 §2): one image in, its lines out.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/hazptr/kei-kun/ocr/internal/engine"
	"github.com/hazptr/kei-kun/ocr/internal/imagefile"
)

// The error codes of an answer that isn't 200.
const (
	codeBusy        = "busy"        // 503: another image is being read
	codeNoAVX2      = "no_avx2"     // 503: the CPU lacks AVX2, nothing is loaded
	codeTooLarge    = "too_large"   // 413
	codeUnsupported = "unsupported" // 415
	codeTimeout     = "timeout"     // 422: decoding took too long
	codeInternal    = "internal"    // 500
)

// bodyTimeout bounds the upload: the bot sends an image it holds in memory.
const bodyTimeout = 10 * time.Second

// Engine reads the text in an image (engine.Engine).
type Engine interface {
	Read(ctx context.Context, m *image.RGBA) ([]engine.Line, error)
}

// Server is the reader's HTTP handler.
type Server struct {
	engine  Engine
	version string
	now     func() time.Time
	log     *slog.Logger
	turn    chan struct{} // holds one token while an image is read
	mux     *http.ServeMux
}

// New returns the handler over e, nil on a CPU without AVX2: everything then answers no_avx2.
func New(e Engine, version string, now func() time.Time, log *slog.Logger) *Server {
	s := &Server{engine: e, version: version, now: now, log: log, turn: make(chan struct{}, 1), mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /healthz", s.health)
	s.mux.HandleFunc("POST /v1/read", s.read)
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.engine == nil {
		s.refuse(w, r, http.StatusServiceUnavailable, codeNoAVX2)
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	s.write(w, r, http.StatusOK, struct {
		Version string `json:"version"`
	}{s.version})
}

// read answers one image. Its turn covers the upload too, so one image is held at a time.
func (s *Server) read(w http.ResponseWriter, r *http.Request) {
	select {
	case s.turn <- struct{}{}:
		defer func() { <-s.turn }()
	default:
		s.refuse(w, r, http.StatusServiceUnavailable, codeBusy)
		return
	}
	defer func() { //nolint:contextcheck // r carries it
		if p := recover(); p != nil {
			s.log.ErrorContext(r.Context(), "read panicked", slog.Any("panic", p))
			s.refuse(w, r, http.StatusInternalServerError, codeInternal)
		}
	}()
	start := s.now()
	lines, err := s.lines(w, r)
	ms := slog.Int64("ms", s.now().Sub(start).Milliseconds())
	if err != nil {
		status, code := reason(err)
		s.log.WarnContext(r.Context(), "image not read", slog.String("code", code), ms, slog.Any("err", err))
		s.refuse(w, r, status, code)
		return
	}
	s.log.InfoContext(r.Context(), "image read", slog.Int("lines", len(lines)), ms)
	s.write(w, r, http.StatusOK, struct {
		Lines []engine.Line `json:"lines"`
	}{lines})
}

func (s *Server) lines(w http.ResponseWriter, r *http.Request) ([]engine.Line, error) {
	if r.ContentLength > imagefile.MaxBytes {
		return nil, imagefile.ErrTooLarge
	}
	if err := http.NewResponseController(w).SetReadDeadline(s.now().Add(bodyTimeout)); err != nil &&
		!errors.Is(err, http.ErrNotSupported) {
		return nil, err //nolint:wrapcheck // names itself
	}
	file, err := io.ReadAll(http.MaxBytesReader(w, r.Body, imagefile.MaxBytes))
	if err != nil {
		return nil, err //nolint:wrapcheck // reason tells it apart
	}
	m, err := imagefile.Decode(r.Context(), file)
	if err != nil {
		return nil, err //nolint:wrapcheck // the package's own
	}
	return s.engine.Read(r.Context(), m) //nolint:wrapcheck // the package's own
}

// reason is the status and code of a failed read.
func reason(err error) (status int, code string) {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok || errors.Is(err, imagefile.ErrTooLarge) {
		return http.StatusRequestEntityTooLarge, codeTooLarge
	}
	switch {
	case errors.Is(err, imagefile.ErrUnsupported):
		return http.StatusUnsupportedMediaType, codeUnsupported
	case errors.Is(err, imagefile.ErrTimeout):
		return http.StatusUnprocessableEntity, codeTimeout
	}
	return http.StatusInternalServerError, codeInternal
}

func (s *Server) refuse(w http.ResponseWriter, r *http.Request, status int, code string) {
	s.write(w, r, status, struct {
		Error string `json:"error"`
	}{code})
}

func (s *Server) write(w http.ResponseWriter, r *http.Request, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.log.DebugContext(r.Context(), "write answer", slog.Any("err", err)) // the caller has gone
	}
}
