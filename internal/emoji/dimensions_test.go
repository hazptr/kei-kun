package emoji

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"
)

// box is an ISO BMFF box.
func box(kind string, bodies ...[]byte) []byte {
	body := slices.Concat(bodies...)
	return slices.Concat(binary.BigEndian.AppendUint32(nil, uint32(8+len(body))), []byte(kind), body)
}

func be32(ns ...uint32) []byte {
	var b []byte
	for _, n := range ns {
		b = binary.BigEndian.AppendUint32(b, n)
	}
	return b
}

// webpOf is a WebP of one chunk.
func webpOf(fourcc string, data ...byte) []byte {
	b := pad(append([]byte("RIFF\x00\x00\x00\x00WEBP"+fourcc+"\x00\x00\x00\x00"), data...), 40)
	return b
}

// gifFrame is a frame at x, y of w by h, with a color table and data of two blocks.
func gifFrame(x, y, w, h uint16) []byte {
	b := []byte{0x21, 0xF9, 4, 0, 1, 0, 0, 0, 0x2C}
	for _, n := range []uint16{x, y, w, h} {
		b = binary.LittleEndian.AppendUint16(b, n)
	}
	return append(b, 0x80, 0, 0, 0, 9, 9, 9, 2, 1, 0x3B, 2, 0x2C, 0x2C, 0)
}

// TestSide: the size as each format's headers name it, the largest of several, and none for a file that
// names none or is cut off before it.
func TestSide(t *testing.T) {
	t.Parallel()
	pic := image.NewPaletted(image.Rect(0, 0, 40, 30), color.Palette{color.Black, color.White})
	encoded := func(enc func(*bytes.Buffer) error) []byte {
		var b bytes.Buffer
		if err := enc(&b); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	jpg := encoded(func(b *bytes.Buffer) error { return jpeg.Encode(b, pic, nil) })
	screen := func(w, h byte) []byte { return []byte{'G', 'I', 'F', '8', '9', 'a', w, 0, h, 0, 0, 0, 0} }
	ftyp := avifImage("avif", "mif1")[:20]
	ispe := func(w, h uint32) []byte { return box("ispe", be32(0, w, h)) }
	meta := func(props ...[]byte) []byte {
		return box("meta", be32(0), box("hdlr", be32(0)), box("iprp", box("ipco", props...), box("ipma", be32(0))))
	}
	tkhd := func(w, h uint32) []byte { return box("trak", box("tkhd", make([]byte, 76), be32(w<<16, h<<16))) }
	for _, tt := range []struct {
		name string
		b    []byte
		want int
	}{
		{"png", encoded(func(b *bytes.Buffer) error { return png.Encode(b, pic) }), 40},
		{"png, higher", pngSized(20, 16000, 64), 16000},
		{"png of another first chunk", append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dCgBI"), be32(1, 1, 0)...), 0},
		{"png cut off", pngSized(20, 20, 0)[:20], 0},
		{"jpeg", jpg, 40},
		{"jpeg with fill and a thumbnail", slices.Concat(jpg[:2], []byte{0xFF, 0xE1, 0, 12, 0xFF, 0xC0, 0, 11, 8, 0, 1, 0, 1, 0, 0xFF}, jpg[2:]), 40},
		{"jpeg with a marker without a length", slices.Concat(jpg[:2], []byte{0xFF, 0x01, 0, 2}, jpg[2:]), 0},
		{"jpeg with a gap", slices.Concat(jpg[:2], []byte{0xFF, 0xE1, 0, 3, 9, 0}, jpg[2:]), 0},
		{"jpeg without a height", []byte{0xFF, 0xD8, 0xFF, 0xC0, 0, 11, 8, 0, 0, 0, 9, 1, 0, 0}, 0},
		{"jpeg cut off", jpg[:20], 0},
		{"gif", encoded(func(b *bytes.Buffer) error { return gif.Encode(b, pic, nil) }), 40},
		{"gif, a frame past the screen", slices.Concat(screen(9, 9), gifFrame(0, 0, 9, 9), gifFrame(200, 3, 300, 9), []byte{0x3B}), 500},
		{"gif, a frame below the screen", slices.Concat(screen(9, 9), gifFrame(3, 200, 9, 301)), 501},
		{"gif cut off in a frame", slices.Concat(screen(9, 7), gifFrame(0, 0, 9, 99)[:12]), 9},
		{"gif cut off", screen(9, 9)[:9], 0},
		{"webp canvas", webpOf("VP8X", 0, 0, 0, 0, 0xFF, 0x01, 0, 0x00, 0x02, 0), 513},
		{"webp lossy, scaled", webpOf("VP8 ", 0, 0, 0, 0x9D, 1, 0x2A, 0x10, 0x40, 0x20, 0x00), 32},
		{"webp lossy, no key frame", webpOf("VP8 ", 0, 0, 0, 0, 0, 0, 0x10, 0, 0x20, 0), 0},
		{"webp lossless", webpOf("VP8L", append([]byte{0x2F}, binary.LittleEndian.AppendUint32(nil, 9|699<<14|1<<28)...)...), 700},
		{"webp of another first chunk", webpOf("ICCP", 0, 0, 0, 0), 0},
		{"avif, its largest picture", slices.Concat(ftyp, meta(ispe(64, 64), box("pixi", be32(0)), ispe(100, 8000)), box("mdat")), 8000},
		{"avif sequence", slices.Concat(ftyp, box("moov", box("mvhd", be32(0)), tkhd(0, 0), tkhd(600, 400)), meta(ispe(64, 64))), 600},
		{"avif, long and open sizes", slices.Concat(ftyp, be32(1), []byte("free"), be32(0, 16), be32(0), meta(ispe(70, 60))[4:]), 70},
		{"avif, a box past the end", slices.Concat(ftyp, meta(ispe(64, 64)), be32(99), []byte("mdat")), 0},
		{"avif, a box past its parent", slices.Concat(ftyp, box("meta", be32(0), be32(99), []byte("iprp")), meta(ispe(9, 9))), 0},
		{"avif, a box smaller than its head", slices.Concat(ftyp, meta(ispe(64, 64)), be32(1), []byte("mdat")), 0},
		{"avif, a short ispe", slices.Concat(ftyp, meta(box("ispe", be32(0, 9)))), 0},
		{"avif without a size", ftyp, 0},
	} {
		s, ok := Sniff(tt.b)
		if !ok {
			t.Errorf("%s: no image", tt.name)
			continue
		}
		if got, ok := side(tt.b, s.Format); got != tt.want || ok != (tt.want > 0) {
			t.Errorf("%s: %d %v, want %d", tt.name, got, ok, tt.want)
		}
	}
}

// FuzzSide: no file makes it fail or run on.
func FuzzSide(f *testing.F) {
	for _, b := range [][]byte{pngImage(64), jpegImage(64), gifImage(64), webpImage(true, 200), avifImage("avif")} {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if s, ok := Sniff(b); ok {
			if n, ok := side(b, s.Format); n < 0 || ok != (n > 0) {
				t.Errorf("%d %v", n, ok)
			}
		}
	})
}
