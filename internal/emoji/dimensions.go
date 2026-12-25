package emoji

import (
	"bytes"
	"encoding/binary"
)

// How large the picture in a suggestion's file is (ADR 0022 §13), read from its headers, pure. The Vote
// tab's browser decodes the file as it is, and 31 KiB of PNG can be 16,000 px a side, a gigabyte.

// maxSide is the most pixels a side of a suggestion has. Discord shows emoji at 128 and asks for that
// size; 7TV's and BTTV's largest are 128 high, the wide ones about 384 wide; what people draw emoji and
// stickers at is mostly 512 or less. 100 animations of this size, of as many frames as fit in 256 KiB,
// leave the tab usable in Chrome; at 1024 it scrolls at a few frames a second.
const maxSide = 512

// side is the longer side of b's picture in pixels, the largest where it names several; false when its
// headers don't say, which is for a file no browser shows. f is what Sniff said.
func side(b []byte, f Format) (int, bool) {
	n := 0
	switch f {
	case FormatPNG:
		n = pngSide(b)
	case FormatJPEG:
		n = jpegSide(b)
	case FormatGIF:
		n = gifSide(b)
	case FormatWebP:
		n = webpSide(b)
	case FormatAVIF:
		n, _ = avifSide(b)
	}
	return n, n > 0
}

// pngSide reads IHDR, which is first. An APNG's frames lie within it.
func pngSide(b []byte) int {
	if len(b) < 24 || string(b[12:16]) != "IHDR" {
		return 0
	}
	return int(max(binary.BigEndian.Uint32(b[16:]), binary.BigEndian.Uint32(b[20:])))
}

// jpegSide walks the segments to the frame header (SOF). Anything out of place before it is 0, as decoders
// differ in what they skip.
func jpegSide(b []byte) int {
	b = b[2:]
	for len(b) >= 9 && b[0] == 0xFF {
		m := b[1]
		switch {
		case m == 0xFF: // fill
			b = b[1:]
			continue
		case m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC:
			h, w := binary.BigEndian.Uint16(b[5:]), binary.BigEndian.Uint16(b[7:])
			if h == 0 { // told after the picture (DNL), which browsers don't read
				return 0
			}
			return int(max(h, w))
		case m <= 0x01, m >= 0xD0 && m <= 0xDA: // without a length, or the picture before its header
			return 0
		}
		n := 2 + int(binary.BigEndian.Uint16(b[2:]))
		if n < 4 || n > len(b) {
			return 0
		}
		b = b[n:]
	}
	return 0
}

// gifSide is the largest of the screen and of every frame's far edge: browsers widen the screen to the
// first frame.
func gifSide(b []byte) int {
	if len(b) < 13 {
		return 0
	}
	le := binary.LittleEndian
	most := int(max(le.Uint16(b[6:]), le.Uint16(b[8:])))
	b = skip(b, 13+colorTable(b[10]))
	for len(b) > 0 {
		switch b[0] {
		case 0x21: // extension: its label, then data
			b = subBlocks(skip(b, 2))
		case 0x2C: // frame: its place and size, its colors, the code size, then data
			if len(b) < 10 {
				return most
			}
			most = max(most, int(le.Uint16(b[1:]))+int(le.Uint16(b[5:])), int(le.Uint16(b[3:]))+int(le.Uint16(b[7:])))
			b = subBlocks(skip(b, 11+colorTable(b[9])))
		default: // the end, or what browsers take for it
			return most
		}
	}
	return most
}

// colorTable is the size of the color table that a GIF's flags announce.
func colorTable(flags byte) int {
	if flags&0x80 == 0 {
		return 0
	}
	return 3 << (flags&7 + 1)
}

// subBlocks is b after its GIF data, blocks led by their length up to an empty one.
func subBlocks(b []byte) []byte {
	for len(b) > 0 {
		n := int(b[0])
		b = skip(b, 1+n)
		if n == 0 {
			break
		}
	}
	return b
}

// skip is b without its first n bytes, empty when it has fewer.
func skip(b []byte, n int) []byte { return b[min(n, len(b)):] }

// webpSide reads the first chunk: the canvas (VP8X), or the one picture (VP8, VP8L). Browsers refuse a
// picture that isn't as large as its canvas, and a frame beyond it.
func webpSide(b []byte) int {
	if len(b) < 30 {
		return 0
	}
	le, data := binary.LittleEndian, b[20:]
	switch string(b[12:16]) {
	case "VP8X":
		w, h := le.Uint32(data[4:])&0xFFFFFF, le.Uint32(data[6:])>>8
		return int(max(w, h)) + 1
	case "VP8 ":
		if !bytes.Equal(data[3:6], []byte{0x9D, 0x01, 0x2A}) {
			return 0
		}
		return int(max(le.Uint16(data[6:])&0x3FFF, le.Uint16(data[8:])&0x3FFF))
	case "VP8L":
		if data[0] != 0x2F {
			return 0
		}
		size := le.Uint32(data[1:])
		return int(max(size&0x3FFF, size>>14&0x3FFF)) + 1
	}
	return 0
}

// avifSide is the largest of the sizes b's boxes name: those of the pictures and their tiles (ispe), and
// of a sequence's tracks (tkhd). false once a box ends past its parent, as browsers refuse the file. The
// AV1 data can still say more than its boxes; Chrome then draws it at the size of the boxes.
func avifSide(b []byte) (int, bool) {
	be, most := binary.BigEndian, 0
	for len(b) >= 8 {
		head, size := 8, uint64(be.Uint32(b))
		switch {
		case size == 0: // to the end
			size = uint64(len(b))
		case size == 1 && len(b) >= 16: // 64 bits, after the type
			head, size = 16, be.Uint64(b[8:])
		}
		if size < uint64(head) || size > uint64(len(b)) {
			return 0, false
		}
		kind, body := string(b[4:8]), b[head:size]
		b = b[size:]
		n, ok := 0, true
		switch kind {
		case "meta": // with a version and flags before its boxes
			n, ok = avifSide(skip(body, 4))
		case "iprp", "ipco", "moov", "trak":
			n, ok = avifSide(body)
		case "ispe":
			if ok = len(body) >= 12; ok {
				n = int(max(be.Uint32(body[4:]), be.Uint32(body[8:])))
			}
		case "tkhd": // the size comes last, in 1/65536 px
			if ok = len(body) >= 8; ok {
				size := body[len(body)-8:]
				n = int(max(be.Uint32(size), be.Uint32(size[4:])) >> 16)
			}
		}
		if !ok {
			return 0, false
		}
		most = max(most, n)
	}
	return most, true
}
