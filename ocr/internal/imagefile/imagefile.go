// Package imagefile decodes the image files strangers send, within the reader's limits (ADR 0028
// §2): what a file is and how large is judged from its header, and decoding ends with the caller or
// after a fixed time.
package imagefile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"time"

	"golang.org/x/image/webp"
)

// The limits of an image.
const (
	// MaxBytes is the largest file.
	MaxBytes = 8 << 20
	// MaxPixels is the largest image, by its header.
	MaxPixels = 16_000_000
	// maxSide keeps an image of a few pixels by millions out: scaling it costs memory by its
	// longer side.
	maxSide = 1<<16 - 1
	// decodeTimeout ends the decoding of a file made to take long, such as a JPEG of thousands of
	// scans.
	decodeTimeout = 5 * time.Second
	// maxRead is the most a decoder is handed at once: it works through what it holds before it
	// asks for more, and only then learns that its time is up.
	maxRead = 512
)

var (
	// ErrTooLarge is an image over MaxPixels or a side over 65,535.
	ErrTooLarge = errors.New("image too large")
	// ErrUnsupported is a file that is no PNG, JPEG or WebP the reader takes: another format, a
	// four-component JPEG, a PNG with 16 bits a channel, or a damaged one.
	ErrUnsupported = errors.New("unsupported image")
	// ErrTimeout is a decoding that took too long.
	ErrTimeout = errors.New("decoding timed out")
)

// format is one kind of file: its first bytes and its decoder.
type format struct {
	magic  string // '?' is any byte
	config func(io.Reader) (image.Config, error)
	decode func(io.Reader) (image.Image, error)
}

func formats() []format {
	return []format{
		{"\x89PNG\r\n\x1a\n", png.DecodeConfig, png.Decode},
		{"\xff\xd8", jpeg.DecodeConfig, jpeg.Decode},
		{"RIFF????WEBPVP8", webp.DecodeConfig, webp.Decode},
	}
}

func (f *format) matches(file []byte) bool {
	if len(file) < len(f.magic) {
		return false
	}
	for i := range len(f.magic) {
		if c := f.magic[i]; c != '?' && c != file[i] {
			return false
		}
	}
	return true
}

// Decode decodes file. The error matches ErrTooLarge, ErrUnsupported or ErrTimeout, or wraps ctx's
// when it ended first.
func Decode(ctx context.Context, file []byte) (*image.RGBA, error) {
	return decode(ctx, file, decodeTimeout)
}

func decode(ctx context.Context, file []byte, timeout time.Duration) (*image.RGBA, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, ErrTimeout)
	defer cancel()
	for _, f := range formats() {
		if !f.matches(file) {
			continue
		}
		c, err := f.config(&reader{ctx: ctx, r: bytes.NewReader(file)})
		if err != nil {
			return nil, failed(ctx, err)
		}
		if refused := accept(c); refused != nil {
			return nil, refused
		}
		m, err := f.decode(&reader{ctx: ctx, r: bytes.NewReader(file)})
		if err != nil {
			return nil, failed(ctx, err)
		}
		return toRGBA(m), nil
	}
	return nil, ErrUnsupported
}

// accept judges an image by its header.
func accept(c image.Config) error {
	switch {
	case c.Width < 1 || c.Height < 1:
		return ErrUnsupported
	case c.Width > maxSide || c.Height > maxSide || c.Width*c.Height > MaxPixels:
		return ErrTooLarge
	}
	switch c.ColorModel {
	case color.CMYKModel, color.RGBA64Model, color.NRGBA64Model, color.Gray16Model:
		return ErrUnsupported // several times the memory of the same image in 8 bits or three components
	}
	return nil
}

// failed is a decoder's error: ctx's cause when that is what stopped it, else a damaged file.
func failed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("decode: %w", context.Cause(ctx))
	}
	return fmt.Errorf("%w: %w", ErrUnsupported, err)
}

func toRGBA(m image.Image) *image.RGBA {
	b := m.Bounds()
	if rgba, ok := m.(*image.RGBA); ok && b.Min == (image.Point{}) {
		return rgba
	}
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), m, b.Min, draw.Src)
	return out
}

// reader is a file as a decoder gets it: maxRead bytes at a time, and none once ctx has ended.
type reader struct {
	ctx context.Context //nolint:containedctx // io.Reader has no context parameter; it lives for one decode
	r   *bytes.Reader
}

func (r *reader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, context.Cause(r.ctx) //nolint:wrapcheck // failed names it
	}
	return r.r.Read(p[:min(len(p), maxRead)]) //nolint:wrapcheck // io.EOF must stay itself
}
