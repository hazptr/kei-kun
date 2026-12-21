package emoji

import (
	"bytes"
	"encoding/binary"
	"strconv"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// The rendition choice and the sniff (ADR 0022 §4, §3 step 5), pure: which URLs an add
// downloads, largest first, and what the bytes it got are. No image is decoded: the sniff reads
// headers only.

// maxImage is Discord's limit for an emoji image (256 KiB): one byte more is refused.
const maxImage = MaxImage

// maxRenditions is how many downloads one add tries.
const maxRenditions = 4

// Format is an image format Discord takes for an emoji.
type Format string

// The formats, by their magic bytes.
const (
	FormatPNG  Format = "png"
	FormatJPEG Format = "jpeg"
	FormatGIF  Format = "gif"
	FormatWebP Format = "webp"
	FormatAVIF Format = "avif"
)

// IconType is f's MIME type as disgo's data URI takes it.
func (f Format) IconType() discord.IconType {
	switch f {
	case FormatPNG:
		return discord.IconTypePNG
	case FormatJPEG:
		return discord.IconTypeJPEG
	case FormatGIF:
		return discord.IconTypeGIF
	case FormatWebP:
		return discord.IconTypeWEBP
	default:
		return discord.IconTypeAVIF
	}
}

// Sniffed is what the bytes say: the format and the slot kind.
type Sniffed struct {
	Format   Format
	Animated bool
}

// Sniff reads b's magic bytes: PNG, JPEG, GIF, WebP or AVIF, whatever a Content-Type, a file
// name or an input's a|s flag said; false for anything else. The slot is animated for a GIF, a
// WebP with an ANIM chunk and an AVIF with the avis brand (an image sequence); static otherwise.
func Sniff(b []byte) (Sniffed, bool) {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return Sniffed{Format: FormatPNG}, true
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}):
		return Sniffed{Format: FormatJPEG}, true
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return Sniffed{Format: FormatGIF, Animated: true}, true
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return Sniffed{Format: FormatWebP, Animated: webpAnimated(b[12:])}, true
	}
	if animated, ok := avif(b); ok {
		return Sniffed{Format: FormatAVIF, Animated: animated}, true
	}
	return Sniffed{}, false
}

// webpAnimated walks a WebP's chunks (after "RIFF<size>WEBP") for an ANIM chunk.
func webpAnimated(b []byte) bool {
	for len(b) >= 8 {
		if string(b[:4]) == "ANIM" {
			return true
		}
		size := int64(binary.LittleEndian.Uint32(b[4:8]))
		size += size & 1 // chunks are padded to an even length
		if size > int64(len(b)-8) {
			return false
		}
		b = b[8+size:]
	}
	return false
}

// avif reads an ISO BMFF file's ftyp box: an AVIF has the brand avif or avis among its major and
// compatible brands; avis is an image sequence (animated).
func avif(b []byte) (animated, ok bool) {
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return false, false
	}
	size := int(binary.BigEndian.Uint32(b[:4]))
	if size < 16 || size > len(b) {
		size = min(len(b), 4096)
	}
	brands := [][]byte{b[8:12]}
	for i := 16; i+4 <= size; i += 4 {
		brands = append(brands, b[i:i+4])
	}
	for _, br := range brands {
		switch string(br) {
		case "avis":
			animated, ok = true, true
		case "avif":
			ok = true
		}
	}
	return animated, ok
}

// discordRenditions are a custom emoji's downloads on Discord's CDN, largest first: WebP at
// 128, 96 and 64 px, which Discord resizes on request; animated when the input said so (§4).
func discordRenditions(id snowflake.ID, animated bool) []string {
	sizes := []int{128, 96, 64}
	out := make([]string, 0, len(sizes))
	for _, s := range sizes {
		u := "https://cdn.discordapp.com/emojis/" + id.String() + ".webp?size=" + strconv.Itoa(s)
		if animated {
			u += "&animated=true"
		}
		out = append(out, u)
	}
	return out
}

// PreviewURL is a custom emoji's picture for a page or a list (Discord's CDN, in the CSP's
// img-src): small, animated when the input said so.
func PreviewURL(id snowflake.ID, animated bool) string {
	u := "https://cdn.discordapp.com/emojis/" + id.String() + ".webp?size=64"
	if animated {
		u += "&animated=true"
	}
	return u
}
