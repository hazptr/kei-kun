package card

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"

	xdraw "golang.org/x/image/draw"
)

// Limits of the images read from outside, checked on the header before anything is decoded.
const (
	// maxAvatarSide bounds an avatar: Discord serves the size asked for, its default avatars at
	// 256.
	maxAvatarSide = 512
	// MaxBackgroundPixels bounds an uploaded background: 16 MiB decoded, at most ~64 MiB while a
	// progressive JPEG or a 16-bit PNG is read.
	MaxBackgroundPixels = 4 << 20
	// maxBackgroundSide bounds its sides.
	maxBackgroundSide = 8192
	// MinBackgroundSide refuses an image too small to fill a card.
	MinBackgroundSide = 200
	// backgroundQuality is the stored JPEG's.
	backgroundQuality = 90
)

// The refusals of an image.
var (
	ErrImageFormat = errors.New("not a PNG or JPEG image")
	ErrImageSize   = errors.New("image dimensions out of range")
)

// DecodeAvatar decodes a PNG avatar (an animated one's first frame) and scales it to a square of
// px pixels.
func DecodeAvatar(b []byte, px int) (*image.RGBA, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImageFormat, err)
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxAvatarSide || cfg.Height > maxAvatarSide {
		return nil, ErrImageSize
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImageFormat, err)
	}
	return cover(img, px, px), nil
}

// NormalizeBackground reads an uploaded PNG or JPEG and returns the image kept: scaled to what the
// cards use and written anew as a JPEG, so nothing else of the file is stored.
func NormalizeBackground(b []byte) ([]byte, error) {
	cfg, format, err := decodeConfig(b)
	if err != nil {
		return nil, err
	}
	w, h := cfg.Width, cfg.Height
	if min(w, h) < MinBackgroundSide || max(w, h) > maxBackgroundSide || w*h > MaxBackgroundPixels {
		return nil, ErrImageSize
	}
	decode := jpeg.Decode
	if format == formatPNG {
		decode = png.Decode
	}
	img, err := decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImageFormat, err)
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, cover(img, pixels(cardWidth), pixels(boardMaxHeight)), &jpeg.Options{Quality: backgroundQuality}); err != nil {
		return nil, fmt.Errorf("encode background: %w", err)
	}
	return out.Bytes(), nil
}

// DecodeBackground decodes a kept background (NormalizeBackground's).
func DecodeBackground(b []byte) (image.Image, error) {
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("decode background: %w", err)
	}
	return img, nil
}

const formatPNG, formatJPEG = "png", "jpeg"

// decodeConfig reads the header of a PNG or JPEG, told apart by their signatures.
func decodeConfig(b []byte) (cfg image.Config, format string, err error) {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		cfg, err = png.DecodeConfig(bytes.NewReader(b))
		format = formatPNG
	case bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(b))
		format = formatJPEG
	default:
		return image.Config{}, "", ErrImageFormat
	}
	if err != nil {
		return image.Config{}, "", fmt.Errorf("%w: %w", ErrImageFormat, err)
	}
	return cfg, format, nil
}

// cover scales the largest middle part of src with w×h's shape to w×h pixels, transparent parts
// on the cards' dark shade.
func cover(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	cw, ch := b.Dx(), b.Dy()
	if cw*h > ch*w {
		cw = max(ch*w/h, 1)
	} else {
		ch = max(cw*h/w, 1)
	}
	x, y := b.Min.X+(b.Dx()-cw)/2, b.Min.Y+(b.Dy()-ch)/2
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(out, out.Rect, image.NewUniform(ink()), image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(out, out.Rect, src, image.Rect(x, y, x+cw, y+ch), draw.Over, nil)
	return out
}
