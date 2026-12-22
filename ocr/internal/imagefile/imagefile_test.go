package imagefile

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/ocr/internal/hostile"
)

// A 4 by 3 image of one red, as WebP.
const (
	webpLossless = "UklGRh4AAABXRUJQVlA4TBEAAAAvA4AAAAdQjyIXpf+BiOh/AAA="
	webpLossy    = "UklGRjoAAABXRUJQVlA4IC4AAACQAQCdASoEAAMAAUAmJaACdLoAA5gA/vFNr+LaR0KZD/7xn/9xn/9xn/yIAAAA"
	webpAnimated = "UklGRqoAAABXRUJQVlA4WAoAAAACAAAAAwAAAgAAQU5JTQYAAAAAAAAAAABBTk1GRgAAAAAAAAAAAAMAAAIAAAAAAAJWUDggLgAAADABAJ0B" +
		"KgQAAwABQCYloAADcAD+8U2v/62/HP5rqb//94z//7jP//uM/+RAAABBTk1GMAAAAAAAAAAAAAMAAAIAAAAAAABWUDggGAAAADQBAJ0BKgQAAwAA" +
		"ACYlpAADcAD+/SBQAA=="
)

func unbase64(tb testing.TB, s string) []byte {
	tb.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

// encoded is m through an encoder.
func encoded(tb testing.TB, encode func(*bytes.Buffer) error) []byte {
	tb.Helper()
	var b bytes.Buffer
	if err := encode(&b); err != nil {
		tb.Fatal(err)
	}
	return b.Bytes()
}

func red() *image.NRGBA {
	m := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	for i := range m.Pix {
		m.Pix[i] = [4]byte{200, 30, 40, 255}[i%4]
	}
	return m
}

func TestDecode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		file []byte
	}{
		{"png", encoded(t, func(b *bytes.Buffer) error { return png.Encode(b, red()) })},
		{"jpeg", encoded(t, func(b *bytes.Buffer) error { return jpeg.Encode(b, red(), nil) })},
		{"webp, lossless", unbase64(t, webpLossless)},
		{"webp, lossy", unbase64(t, webpLossy)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m, err := Decode(t.Context(), tt.file)
			if err != nil {
				t.Fatal(err)
			}
			c := m.RGBAAt(3, 2)
			if m.Bounds() != image.Rect(0, 0, 4, 3) || c.R < 190 || c.G > 45 || c.B > 55 || c.A != 255 {
				t.Errorf("%v, corner %v; want 4x3 in red", m.Bounds(), c)
			}
		})
	}
}

func TestDecodeRefuses(t *testing.T) {
	t.Parallel()
	deep, err := hostile.PNG(100, 90, 16)
	if err != nil {
		t.Fatal(err)
	}
	whole := encoded(t, func(b *bytes.Buffer) error { return png.Encode(b, red()) })
	tests := []struct {
		name string
		file []byte
		want error
	}{
		{"empty", nil, ErrUnsupported},
		{"text", []byte("HTTP error 403"), ErrUnsupported},
		{"gif", encoded(t, func(b *bytes.Buffer) error { return gif.Encode(b, red(), nil) }), ErrUnsupported},
		{"animated webp", unbase64(t, webpAnimated), ErrUnsupported},
		{"four components", hostile.CMYK(100, 100), ErrUnsupported},
		{"16 bits a channel", deep, ErrUnsupported},
		{"16 bits of grey", encoded(t, func(b *bytes.Buffer) error {
			return png.Encode(b, image.NewGray16(image.Rect(0, 0, 4, 3)))
		}), ErrUnsupported},
		{"cut short", whole[:len(whole)-20], ErrUnsupported},
		{"over 16 megapixels", hostile.PNGHeader(4000, 4001), ErrTooLarge},
		{"jpeg over 16 megapixels", hostile.JPEG(4001, 4000, 1), ErrTooLarge},
		{"a line of pixels", hostile.PNGHeader(16_000_000, 1), ErrTooLarge},
		{"sides that overflow", hostile.PNGHeader(1<<31-1, 1<<31-1), ErrUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if m, err := Decode(t.Context(), tt.file); m != nil || !errors.Is(err, tt.want) {
				t.Errorf("Decode = %v, %v; want %v", m != nil, err, tt.want)
			}
		})
	}
}

// TestAcceptModels: the models that take several times the memory are refused before decoding.
func TestAcceptModels(t *testing.T) {
	t.Parallel()
	for _, m := range []color.Model{color.CMYKModel, color.RGBA64Model, color.NRGBA64Model, color.Gray16Model} {
		if err := accept(image.Config{ColorModel: m, Width: 100, Height: 90}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("accept(%v) = %v", m, err)
		}
	}
	if err := accept(image.Config{ColorModel: color.RGBAModel, Width: 100, Height: 90}); err != nil {
		t.Error(err)
	}
}

// TestDecodeEnds: a small JPEG of 100,000 scans, over half an hour of work, ends with its time or
// its caller.
func TestDecodeEnds(t *testing.T) {
	t.Parallel()
	file := hostile.JPEG(4000, 4000, 100_000)
	if len(file) > MaxBytes {
		t.Fatalf("%d bytes, over the size limit", len(file))
	}
	gone, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	for _, tt := range []struct {
		name    string
		ctx     context.Context //nolint:containedctx // the case's caller
		timeout time.Duration
		want    error
	}{
		{"time", t.Context(), 100 * time.Millisecond, ErrTimeout},
		{"caller", gone, time.Hour, context.DeadlineExceeded},
	} {
		start := time.Now()
		_, err := decode(tt.ctx, file, tt.timeout)
		// 512 bytes hold about 20 scans; the rest is for a slow machine and the race detector.
		if took := time.Since(start); !errors.Is(err, tt.want) || took > 30*time.Second {
			t.Errorf("%s: %v after %v, want %v soon after", tt.name, err, took, tt.want)
		}
	}
}

// TestHostileFilesDecode: the generated files are accepted as they are, so the tests with them
// measure what they claim to.
func TestHostileFilesDecode(t *testing.T) {
	t.Parallel()
	interlaced, err := hostile.PNG(100, 90, 8)
	if err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string][]byte{"jpeg": hostile.JPEG(100, 90, 3), "png": interlaced} {
		if m, err := Decode(t.Context(), file); err != nil || m.Bounds() != image.Rect(0, 0, 100, 90) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if c, err := jpeg.DecodeConfig(bytes.NewReader(hostile.CMYK(10, 10))); err != nil || c.ColorModel != color.CMYKModel {
		t.Errorf("four components: %v", err)
	}
}
