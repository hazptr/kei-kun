// Package hostile makes the image files that cost a decoder the most, for tests.
package hostile

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
)

// JPEG is a progressive JPEG of w by h in one grey with full-size colour: a scan that has the
// decoder write to all its memory, then scans times the same scan of nothing, some 30 bytes for
// work by the pixel.
func JPEG(w, h uint16, scans int) []byte {
	b := []byte{0xff, 0xd8}
	b = append(b, 0xff, 0xdb, 0, 67, 0)
	b = append(b, bytes.Repeat([]byte{1}, 64)...)
	b = jpegFrame(b, 0xc2, w, h, 3)
	// One Huffman code, "0": a run of 2^14 blocks and more, by the 14 bits after it, without a value.
	b = append(b, 0xff, 0xc4, 0, 20, 0x10, 1)
	b = append(b, append(make([]byte, 15), 0xe0)...)
	// Another, "0" too: no change of a block's grey.
	b = append(b, 0xff, 0xc4, 0, 20, 0x00, 1)
	b = append(b, make([]byte, 16)...)
	blocks := (int(w) + 7) / 8 * ((int(h) + 7) / 8)
	b = append(b, 0xff, 0xda, 0, 12, 3, 1, 0, 2, 0, 3, 0, 0, 0, 0)
	b = append(b, make([]byte, (3*blocks+7)/8)...)
	scan := []byte{0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, 0}
	var bits, n uint
	for blocks > 0 {
		run := min(blocks, 1<<15-1)
		extra := max(0, run-1<<14)
		bits, n = bits<<15|uint(extra), n+15
		for ; n >= 8; n -= 8 {
			scan = stuffed(scan, byte(bits>>(n-8)&0xff))
		}
		blocks -= max(run, 1<<14)
	}
	if n > 0 {
		scan = stuffed(scan, byte((bits<<(8-n)|1<<(8-n)-1)&0xff))
	}
	b = append(b, bytes.Repeat(scan, scans)...)
	return append(b, 0xff, 0xd9)
}

// stuffed appends a byte of a scan; after 0xff comes a 0, or it would be a marker.
func stuffed(scan []byte, c byte) []byte {
	if c == 0xff {
		return append(scan, c, 0)
	}
	return append(scan, c)
}

// CMYK is the header of a JPEG with four components, which takes a third more memory.
func CMYK(w, h uint16) []byte {
	return append(jpegFrame([]byte{0xff, 0xd8}, 0xc2, w, h, 4), 0xff, 0xda, 0, 2)
}

func jpegFrame(b []byte, marker byte, w, h uint16, components byte) []byte {
	b = append(b, 0xff, marker, 0, 8+3*components, 8)
	b = binary.BigEndian.AppendUint16(b, h)
	b = binary.BigEndian.AppendUint16(b, w)
	b = append(b, components)
	for i := range components {
		b = append(b, i+1, 0x11, 0)
	}
	return b
}

// PNG is an interlaced, empty w by h PNG with an alpha channel, depth bits a channel.
func PNG(w, h uint32, depth byte) ([]byte, error) {
	head := binary.BigEndian.AppendUint32(nil, w)
	head = binary.BigEndian.AppendUint32(head, h)
	head = append(head, depth, 6, 0, 0, 1)
	var data bytes.Buffer
	z := zlib.NewWriter(&data)
	for _, p := range [7][4]int{{0, 0, 8, 8}, {4, 0, 8, 8}, {0, 4, 4, 8}, {2, 0, 4, 4}, {0, 2, 2, 4}, {1, 0, 2, 2}, {0, 1, 1, 2}} {
		pw, ph := (int(w)-p[0]+p[2]-1)/p[2], (int(h)-p[1]+p[3]-1)/p[3]
		row := make([]byte, 1+pw*4*int(depth)/8)
		for range ph {
			if _, err := z.Write(row); err != nil {
				return nil, err //nolint:wrapcheck // writes to memory
			}
		}
	}
	if err := z.Close(); err != nil {
		return nil, err //nolint:wrapcheck // writes to memory
	}
	out := []byte("\x89PNG\r\n\x1a\n")
	out = chunk(out, "IHDR", head)
	out = chunk(out, "IDAT", data.Bytes())
	return chunk(out, "IEND", nil), nil
}

// PNGHeader is a PNG that is only a header.
func PNGHeader(w, h uint32) []byte {
	head := binary.BigEndian.AppendUint32(nil, w)
	head = binary.BigEndian.AppendUint32(head, h)
	return chunk([]byte("\x89PNG\r\n\x1a\n"), "IHDR", append(head, 8, 2, 0, 0, 0))
}

func chunk(b []byte, name string, data []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(data))) //nolint:gosec // a test's sizes
	start := len(b)
	b = append(append(b, name...), data...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b[start:]))
}
