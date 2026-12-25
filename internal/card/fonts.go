package card

import (
	"bytes"
	"embed"
	"fmt"
	"slices"
	"sync"

	"github.com/go-text/typesetting/font"
)

// The embedded fonts (fonts/NOTICE.txt has their sources and licences; scripts/card-fonts.py
// builds them). A character is drawn from the first font that has its whole cluster, the style's
// own first, then fallbacks in order.
//
//go:embed fonts/*.ttf fonts/*.otf
var fontFiles embed.FS

// The styles' fonts and the emoji font, by file.
const (
	fontMedium   = "Inter-Medium.ttf"
	fontSemiBold = "Inter-SemiBold.ttf"
	fontDisplay  = "InterDisplay-ExtraBold.ttf"
	fontEmoji    = "Twemoji.ttf"
)

// fallback is a font behind the styles' own, with the blocks it may serve: a font is read only
// when a character in its blocks is drawn.
type fallback struct {
	file   string
	blocks [][2]rune
}

// serves reports whether r is in f's blocks.
func (f *fallback) serves(r rune) bool {
	return slices.ContainsFunc(f.blocks, func(b [2]rune) bool { return r >= b[0] && r <= b[1] })
}

// fallbacks are the fonts behind Inter, in the order they are asked.
func fallbacks() []fallback {
	return []fallback{
		{fontSemiBold, [][2]rune{{0x20, 0x52f}, {0x1e00, 0x21ff}}},
		{"NotoSans-SemiBold.ttf", [][2]rune{{0xa0, 0x52f}, {0x1d00, 0x218f}, {0x25cc, 0x25cc}, {0x2c60, 0x2c7f}, {0xa640, 0xa7ff}, {0xab30, 0xab6f}, {0xfb00, 0xfb06}}},
		{"NotoSansArabic.ttf", [][2]rune{{0x600, 0x6ff}, {0x750, 0x77f}, {0x870, 0x8ff}, {0xfb50, 0xfdff}, {0xfe70, 0xfefc}}},
		{"NotoSansHebrew.ttf", [][2]rune{{0x590, 0x5ff}, {0xfb1d, 0xfb4f}}},
		{"NotoSansCJKjp-Medium.otf", [][2]rune{{0x1100, 0x11ff}, {0x2e80, 0x9fff}, {0xac00, 0xd7a3}, {0xf900, 0xfaff}, {0xff00, 0xffef}, {0x20000, 0x2ffff}}},
		{"NotoSansThai.ttf", [][2]rune{{0xe00, 0xe7f}}},
		{"NotoSansLao.ttf", [][2]rune{{0xe80, 0xeff}}},
		{"NotoSansDevanagari.ttf", [][2]rune{{0x900, 0x97f}, {0xa8e0, 0xa8ff}}},
		{"NotoSansBengali.ttf", [][2]rune{{0x980, 0x9ff}}},
		{"NotoSansGurmukhi.ttf", [][2]rune{{0xa00, 0xa7f}}},
		{"NotoSansGujarati.ttf", [][2]rune{{0xa80, 0xaff}}},
		{"NotoSansTamil.ttf", [][2]rune{{0xb80, 0xbff}}},
		{"NotoSansTelugu.ttf", [][2]rune{{0xc00, 0xc7f}}},
		{"NotoSansKannada.ttf", [][2]rune{{0xc80, 0xcff}}},
		{"NotoSansMalayalam.ttf", [][2]rune{{0xd00, 0xd7f}}},
		{"NotoSansSinhala.ttf", [][2]rune{{0xd80, 0xdff}}},
		{"NotoSansMyanmar.ttf", [][2]rune{{0x1000, 0x109f}}},
		{"NotoSansKhmer.ttf", [][2]rune{{0x1780, 0x17ff}}},
		{"NotoSansGeorgian.ttf", [][2]rune{{0x10a0, 0x10ff}, {0x1c90, 0x1cbf}}},
		{"NotoSansArmenian.ttf", [][2]rune{{0x530, 0x58f}}},
		{"NotoSansJavanese.ttf", [][2]rune{{0xa9c1, 0xa9cd}}},
		{"NotoSansMath.ttf", [][2]rune{{0x2100, 0x214f}, {0x1d400, 0x1d7ff}}},
		{"NotoSansSymbols.ttf", [][2]rune{{0x2000, 0x2bff}, {0x1f100, 0x1f1ff}}},
		{"NotoSansSymbols2.ttf", [][2]rune{{0x2000, 0x2bff}, {0x1f000, 0x1f0ff}, {0x1f650, 0x1f67f}, {0x1f780, 0x1f7ff}}},
		{"NotoSansMath.ttf", [][2]rune{{0x2190, 0x23ff}, {0x27c0, 0x27ef}}},
		{"NotoSansCJKjp-Boxes.otf", [][2]rune{{0x2500, 0x259f}, {0xfe30, 0xfe4f}}},
	}
}

// fontSet holds the parsed fonts, each read on first use and kept. Safe for concurrent use.
type fontSet struct {
	mu     sync.Mutex
	parsed map[string]*font.Font
}

func newFontSet() *fontSet { return &fontSet{parsed: map[string]*font.Font{}} }

// font returns the embedded font file, parsed.
func (s *fontSet) font(file string) (*font.Font, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.parsed[file]; ok {
		return f, nil
	}
	b, err := fontFiles.ReadFile("fonts/" + file)
	if err != nil {
		return nil, fmt.Errorf("read font: %w", err)
	}
	face, err := font.ParseTTF(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("parse font %s: %w", file, err)
	}
	s.parsed[file] = face.Font
	return face.Font, nil
}
