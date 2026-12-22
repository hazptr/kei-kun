package emoji

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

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

// emoteFile is one of a 7TV emote's files that an add may take: its URL, format, pixel size
// and listed byte size.
type emoteFile struct {
	URL    string
	Format Format
	Px     int
	Size   int
}

// maxPx is the largest emoji image an add takes, in pixels (Discord shows emoji at most 128).
const maxPx = 128

// formatOfMime is a 7TV image's format by its listed MIME type; false for one an add doesn't
// take.
func formatOfMime(mime string) (Format, bool) {
	switch mime {
	case "image/webp":
		return FormatWebP, true
	case "image/avif":
		return FormatAVIF, true
	case "image/gif":
		return FormatGIF, true
	case "image/png":
		return FormatPNG, true
	}
	return "", false
}

// formatRank orders formats within a size (§4): animated WebP → AVIF → GIF; static WebP → PNG →
// AVIF. -1 is a format the kind doesn't take (a static PNG of an animated emote, a GIF of a
// static one).
func formatRank(f Format, animated bool) int {
	order := []Format{FormatWebP, FormatPNG, FormatAVIF}
	if animated {
		order = []Format{FormatWebP, FormatAVIF, FormatGIF}
	}
	return slices.Index(order, f)
}

// sevenTVRenditions are e's files an add may take, largest first and by format within a size
// (§4): at most 128 px, on 7TV's CDN under e's own ID, never an animated emote's _static
// first-frame files.
func sevenTVRenditions(e *gqlEmote) []emoteFile {
	out := make([]emoteFile, 0, len(e.Images))
	file := sevenTVFile()
	for _, img := range e.Images {
		if f, ok := fileOf(e, img, file); ok {
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b emoteFile) int {
		return cmp.Or(cmp.Compare(b.Px, a.Px),
			cmp.Compare(formatRank(a.Format, e.Flags.Animated), formatRank(b.Format, e.Flags.Animated)))
	})
	return out
}

// fileOf is img as a file an add may take: on 7TV's CDN under e's own ID (file, sevenTVFile),
// not a _static file of an animated emote, a format e's kind takes, at most 128 px.
func fileOf(e *gqlEmote, img gqlImage, file *regexp.Regexp) (emoteFile, bool) {
	u, ok := sevenTVFileURL(img.URL, e.ID, file)
	if !ok || e.Flags.Animated && strings.Contains(u.Path, "_static") {
		return emoteFile{}, false
	}
	f, ok := formatOfMime(img.Mime)
	px := max(img.Width, img.Height)
	if !ok || formatRank(f, e.Flags.Animated) < 0 || px <= 0 || px > maxPx || img.Size < 0 {
		return emoteFile{}, false
	}
	return emoteFile{URL: u.String(), Format: f, Px: px, Size: img.Size}, true
}

// sevenTVFileURL is raw when it is a file of emote id on 7TV's CDN: https, no user info, port or
// query, the path one of file's (sevenTVFile).
func sevenTVFileURL(raw, id string, file *regexp.Regexp) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "cdn.7tv.app" || u.User != nil || u.Port() != "" || u.RawQuery != "" {
		return nil, false
	}
	m := file.FindStringSubmatch(u.Path)
	return u, len(m) == 2 && m[1] == id
}

// fitting are rs's renditions listed at most 256 KiB, in order: the ones an add downloads,
// at most maxRenditions (§3 step 5; one over the cap anyway is skipped for the next).
func fitting(rs []emoteFile) []string {
	var out []string
	for _, r := range rs {
		if r.Size <= maxImage {
			out = append(out, r.URL)
		}
	}
	return out[:min(len(out), maxRenditions)]
}

// bttvRenditions are a BTTV emote's downloads (§4): 3x, 2x and 1x as WebP, then the original
// at 3x (no extension: the file as uploaded, GIF for an animated emote). The CDN lists no sizes.
func bttvRenditions(id string) []string {
	base := "https://cdn.betterttv.net/emote/" + id + "/"
	return []string{base + "3x.webp", base + "2x.webp", base + "1x.webp", base + "3x"}
}

// sevenTVPreview and bttvPreview are an emote's preview downloads, smallest first: 7TV's 1x as
// AVIF then WebP (an animated emote's AVIF is the smaller), BTTV's 1x as WebP then as uploaded.
func sevenTVPreview(id string) []string {
	base := "https://cdn.7tv.app/emote/" + id + "/1x."
	return []string{base + "avif", base + "webp"}
}

func bttvPreview(id string) []string {
	base := "https://cdn.betterttv.net/emote/" + id + "/1x"
	return []string{base + ".webp", base}
}
