// Package httpbody reads an HTTP response body for a fetcher that decompresses it itself (the
// transport's own decompression off): one gzip at most, and a cap that counts decompressed bytes,
// so a small compressed body can't expand past it.
package httpbody

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ErrEncoding is a Content-Encoding other than one gzip.
var ErrEncoding = errors.New("bad content encoding")

// Gzipped reads every Content-Encoding line of h; "identity" counts as none. More than one
// encoding, or one other than gzip, is ErrEncoding.
func Gzipped(h http.Header) (bool, error) {
	var codings []string
	for _, line := range h.Values("Content-Encoding") {
		for c := range strings.SplitSeq(line, ",") {
			c = strings.ToLower(strings.TrimSpace(c))
			if c != "" && c != "identity" {
				codings = append(codings, c)
			}
		}
	}
	switch {
	case len(codings) == 0:
		return false, nil
	case len(codings) == 1 && (codings[0] == "gzip" || codings[0] == "x-gzip"):
		return true, nil
	}
	return false, ErrEncoding
}

// Reader is a response body, decompressed when gzipped, that yields at most limit+1 bytes: one
// past the cap, so its reader can tell a body at the cap from one over it (TooLarge) without
// reading further.
type Reader struct {
	r       io.Reader
	zr      *gzip.Reader
	n       int64
	limit   int64
	gzipped bool
}

// Open returns body as a Reader capped at limit decompressed bytes, decompressing it when h says
// gzip. The error is ErrEncoding for another encoding, or the gzip header's error (wrapped:
// gzip.ErrHeader, io.EOF or io.ErrUnexpectedEOF for a body cut short, or the body's own read
// error).
func Open(h http.Header, body io.Reader, limit int64) (*Reader, error) {
	gz, err := Gzipped(h)
	if err != nil {
		return nil, err
	}
	r := &Reader{r: body, limit: limit, gzipped: gz}
	if gz {
		zr, err := gzip.NewReader(body)
		if err != nil {
			return nil, fmt.Errorf("gzip header: %w", err)
		}
		r.zr, r.r = zr, zr
	}
	r.r = io.LimitReader(r.r, limit+1)
	return r, nil
}

// Read reads decompressed bytes, at most limit+1 in all. Its errors are the body's and gzip's
// as they are (gzip.ErrChecksum, flate.CorruptInputError, io.ErrUnexpectedEOF), so callers can
// classify them.
func (r *Reader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.n += int64(n)
	return n, err //nolint:wrapcheck // io.Reader contract: io.EOF must come back unwrapped
}

// TooLarge reports whether more than limit bytes were read: the body is over the cap.
func (r *Reader) TooLarge() bool { return r.n > r.limit }

// Gzipped reports whether the body was gzip-encoded.
func (r *Reader) Gzipped() bool { return r.gzipped }

// Close returns the gzip stream's error, if one was seen; it doesn't close the body, which
// stays the caller's.
func (r *Reader) Close() error {
	if r.zr == nil {
		return nil
	}
	if err := r.zr.Close(); err != nil {
		return fmt.Errorf("close gzip reader: %w", err)
	}
	return nil
}
