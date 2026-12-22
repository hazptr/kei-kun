package card

import (
	"image/color"
	"slices"
	"unicode"

	"github.com/go-text/typesetting/di"
	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/segmenter"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/unicode/bidi"
	"golang.org/x/text/unicode/norm"
)

const (
	// maxRunes bounds a drawn text: Discord's names have at most 32 characters, role names 100.
	maxRunes = 128
	// maxMarks is how many combining marks one cluster keeps: more than any language stacks, few
	// enough that a name can't draw over the rows around it.
	maxMarks = 3
)

// style is how a text is set: the font tried first and the size in card units.
type style struct {
	file string
	size float64
	// tabular sets digits at one width, for numbers above each other.
	tabular bool
}

// line is a text shaped and cut to a width, ready to draw.
type line struct {
	runs  []shaping.Output // left to right
	width float64          // card units
}

// typesetter shapes text. Its shaper, segmenters and faces keep state between calls: one user at
// a time (painter).
type typesetter struct {
	fonts     *fontSet
	fallbacks []fallback
	faces     map[string]*font.Face
	shaper    shaping.HarfbuzzShaper
	split     shaping.Segmenter
	clusters  segmenter.Segmenter
	wrap      shaping.LineWrapper
	pictos    *unicode.RangeTable
}

func newTypesetter(fonts *fontSet) *typesetter {
	return &typesetter{fonts: fonts, fallbacks: fallbacks(), faces: map[string]*font.Face{}, pictos: emojiByDefault()}
}

// face returns this typesetter's face of an embedded font.
func (t *typesetter) face(file string) (*font.Face, error) {
	if f, ok := t.faces[file]; ok {
		return f, nil
	}
	fnt, err := t.fonts.font(file)
	if err != nil {
		return nil, err
	}
	f := font.NewFace(fnt)
	t.faces[file] = f
	return f, nil
}

// drawn is a text as it can be drawn: its characters and the face of each.
type drawn struct {
	text  []rune
	faces []*font.Face
	// visible: at least one character leaves a mark.
	visible bool
}

func (d *drawn) add(cluster []rune, f *font.Face) {
	for _, r := range cluster {
		d.text = append(d.text, r)
		d.faces = append(d.faces, f)
		d.visible = d.visible || !blank(r) && !unicode.In(r, unicode.M, unicode.Cf)
	}
}

// resolve picks the font of every cluster of s: controls and direction marks are left out (a text
// is a line of its own), blanks become spaces, stacked marks are cut to maxMarks. A cluster no
// font has is tried in its compatibility form (a circled or squared letter as the letter), then
// without its marks, and left out when none has a font.
func (t *typesetter) resolve(s, file string) (drawn, error) {
	rs := []rune(s)
	if len(rs) > maxRunes {
		rs = rs[:maxRunes]
	}
	var d drawn
	if len(rs) == 0 {
		return d, nil
	}
	t.clusters.Init(rs)
	for it := t.clusters.GraphemeIterator(); it.Next(); {
		cluster := cleanCluster(it.Grapheme().Text)
		if len(cluster) == 0 {
			continue
		}
		for _, form := range [][]rune{cluster, []rune(norm.NFKC.String(string(cluster))), unmarked(cluster)} {
			if len(form) == 0 {
				continue
			}
			f, ok, err := t.fontOf(form, file)
			if err != nil {
				return drawn{}, err
			}
			if ok {
				d.add(form, f)
				break
			}
		}
	}
	return d, nil
}

// unmarked is a cluster without its combining marks.
func unmarked(cluster []rune) []rune {
	return slices.DeleteFunc(slices.Clone(cluster), func(r rune) bool { return unicode.Is(unicode.M, r) })
}

// cleanCluster is a grapheme cluster without controls and direction marks, blanks as spaces and
// at most maxMarks combining marks.
func cleanCluster(in []rune) []rune {
	out := make([]rune, 0, len(in))
	marks := 0
	for _, r := range in {
		switch {
		case blank(r):
			r = ' '
		case r == zwj || r == zwnj || r >= 0xe0020 && r <= 0xe007f: // joiners, a flag's tags
		case unicode.In(r, unicode.C):
			continue
		case unicode.In(r, unicode.Mn, unicode.Me) && !variation(r):
			marks++
			if marks > maxMarks {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

const (
	zwnj     = 0x200c
	zwj      = 0x200d
	keycap   = 0x20e3
	asText   = 0xfe0e
	asEmoji  = 0xfe0f
	ellipsis = "…"
)

// blank reports a character that shows nothing: white space and the fillers used for empty names.
func blank(r rune) bool {
	switch r {
	case 0x115f, 0x1160, 0x2800, 0x3164, 0xffa0:
		return true
	}
	return unicode.IsSpace(r)
}

func variation(r rune) bool { return r >= 0xfe00 && r <= 0xfe0f || r >= 0xe0100 && r <= 0xe01ef }

// fontOf returns the first font that has all of cluster, false when none has: the emoji font for
// an emoji, else file, then the fallbacks.
func (t *typesetter) fontOf(cluster []rune, file string) (*font.Face, bool, error) {
	files := make([]string, 0, 8)
	if t.emoji(cluster) {
		files = append(files, fontEmoji)
	}
	files = append(files, file)
	for i := range t.fallbacks {
		if t.fallbacks[i].serves(cluster[0]) {
			files = append(files, t.fallbacks[i].file)
		}
	}
	for _, name := range files {
		f, err := t.face(name)
		if err != nil {
			return nil, false, err
		}
		if covers(f, cluster) {
			return f, true, nil
		}
	}
	return nil, false, nil
}

// covers reports whether f has a glyph for each of cluster's characters but joiners and variation
// selectors, which shaping hides when unused.
func covers(f *font.Face, cluster []rune) bool {
	for _, r := range cluster {
		if r == zwj || r == zwnj || variation(r) {
			continue
		}
		if _, ok := f.NominalGlyph(r); !ok {
			return false
		}
	}
	return len(cluster) > 0
}

// emoji reports whether a cluster is shown as an emoji: asked for by its variation selector, a
// keycap or a flag, or a character that is one by default.
func (t *typesetter) emoji(cluster []rune) bool {
	for _, r := range cluster {
		switch r {
		case asText:
			return false
		case asEmoji, keycap:
			return true
		}
	}
	return unicode.Is(t.pictos, cluster[0])
}

// emojiByDefault is Unicode's Emoji_Presentation property in the BMP, and the pictograph blocks
// past it (fontOf asks the emoji font whether it has the character).
func emojiByDefault() *unicode.RangeTable {
	return &unicode.RangeTable{
		R16: []unicode.Range16{
			{0x231a, 0x231b, 1},
			{0x23e9, 0x23ec, 1},
			{0x23f0, 0x23f3, 3},
			{0x25fd, 0x25fe, 1},
			{0x2614, 0x2615, 1},
			{0x2648, 0x2653, 1},
			{0x267f, 0x2693, 0x14},
			{0x26a1, 0x26aa, 9},
			{0x26ab, 0x26bd, 0x12},
			{0x26be, 0x26c4, 6},
			{0x26c5, 0x26ce, 9},
			{0x26d4, 0x26ea, 0x16},
			{0x26f2, 0x26f3, 1},
			{0x26f5, 0x26fa, 5},
			{0x26fd, 0x2705, 8},
			{0x270a, 0x270b, 1},
			{0x2728, 0x274c, 0x24},
			{0x274e, 0x2753, 5},
			{0x2754, 0x2755, 1},
			{0x2757, 0x2795, 0x3e},
			{0x2796, 0x2797, 1},
			{0x27b0, 0x27bf, 0xf},
			{0x2b1b, 0x2b1c, 1},
			{0x2b50, 0x2b55, 5},
		},
		R32: []unicode.Range32{
			{0x1f004, 0x1f0cf, 0xcb},
			{0x1f18e, 0x1f18e, 1},
			{0x1f191, 0x1f19a, 1},
			{0x1f1e6, 0x1f1ff, 1},
			{0x1f201, 0x1f201, 1},
			{0x1f21a, 0x1f22f, 0x15},
			{0x1f232, 0x1f236, 1},
			{0x1f238, 0x1f23a, 1},
			{0x1f250, 0x1f251, 1},
			{0x1f300, 0x1f64f, 1},
			{0x1f680, 0x1f6ff, 1},
			{0x1f7e0, 0x1f7f0, 1},
			{0x1f900, 0x1faff, 1},
		},
	}
}

// oneFace is the font map of a split by direction and script alone: the faces are resolve's.
type oneFace struct{ f *font.Face }

func (o oneFace) ResolveFace(rune) *font.Face { return o.f }

// direction is the text's own: its first letter's.
func direction(rs []rune) di.Direction {
	for _, r := range rs {
		p, _ := bidi.LookupRune(r)
		switch p.Class() { //nolint:exhaustive // the strong classes
		case bidi.L:
			return di.DirectionLTR
		case bidi.R, bidi.AL:
			return di.DirectionRTL
		}
	}
	return di.DirectionLTR
}

// line sets s in st, cut to maxWidth card units with an ellipsis; scale is pixels per card unit.
func (t *typesetter) line(s string, st style, maxWidth, scale float64) (line, error) {
	d, err := t.resolve(s, st.file)
	if err != nil || len(d.text) == 0 {
		return line{}, err
	}
	own, err := t.face(st.file)
	if err != nil {
		return line{}, err
	}
	in := shaping.Input{
		Text: d.text, RunEnd: len(d.text), Direction: direction(d.text), Face: own,
		Size: fixed.Int26_6(st.size * scale * 64), Language: language.NewLanguage("en"),
	}
	if st.tabular {
		in.FontFeatures = []shaping.FontFeature{{Tag: ot.MustNewTag("tnum"), Value: 1}}
	}
	var outs []shaping.Output
	for _, part := range t.split.Split(in, oneFace{own}) {
		for start := part.RunStart; start < part.RunEnd; {
			end := start + 1
			for end < part.RunEnd && d.faces[end] == d.faces[start] {
				end++
			}
			run := part
			run.RunStart, run.RunEnd, run.Face = start, end, d.faces[start]
			outs = append(outs, t.shape(run))
			start = end
		}
	}
	dots := in
	dots.Text = []rune(ellipsis)
	dots.RunEnd = len(dots.Text)
	cfg := shaping.WrapConfig{Direction: in.Direction, TruncateAfterLines: 1, BreakPolicy: shaping.Always}.
		WithTruncator(&t.shaper, dots)
	// The wrapper doesn't count a blank at the cut, which the ellipsis then follows: a line that came
	// out too wide is cut again in as much less room.
	for room := maxWidth; ; {
		lines, _ := t.wrap.WrapParagraphF(cfg, fixed.Int26_6(room*scale*64), d.text, shaping.NewSliceIterator(outs))
		if len(lines) == 0 {
			return line{}, nil
		}
		l := line{runs: slices.Clone(lines[0])} // the wrapper reuses its lines
		for i := range l.runs {
			l.width += float64(l.runs[i].Advance) / 64 / scale
		}
		if l.width <= maxWidth || room <= 0 { // at no room the ellipsis alone is left
			slices.SortStableFunc(l.runs, func(a, b shaping.Output) int { return int(a.VisualIndex) - int(b.VisualIndex) })
			return l, nil
		}
		room -= max(l.width-maxWidth, 1)
	}
}

// shape shapes a run. One of hidden characters alone may come out without a glyph, for which the
// wrapper would read an earlier run's: it gets an empty one (unseen).
func (t *typesetter) shape(run shaping.Input) shaping.Output {
	out := t.shaper.Shape(run)
	if len(out.Glyphs) == 0 {
		out.Glyphs = []shaping.Glyph{{ClusterIndex: run.RunStart, RuneCount: run.RunEnd - run.RunStart, GlyphCount: 1}}
	}
	return out
}

// unseen reports shape's empty glyph: its ID 0 would draw the font's box for a missing character.
func unseen(g *shaping.Glyph) bool { return g.GlyphID == 0 && g.Advance == 0 }

// draw draws l with its left end at x and its baseline at y, in col but for its emoji.
func (c *canvas) draw(l line, x, y float64, col color.RGBA) {
	px, py := x*c.scale, y*c.scale
	for i := range l.runs {
		run := &l.runs[i]
		unit := float64(run.Size) / 64 / float64(run.Face.Upem())
		for j := range run.Glyphs {
			g := &run.Glyphs[j]
			if unseen(g) {
				continue
			}
			at := transform{sx: unit, sy: -unit, dx: px + float64(g.XOffset)/64, dy: py - float64(g.YOffset)/64}
			c.glyph(run.Face, g.GlyphID, at, col)
			px += float64(g.Advance) / 64
		}
	}
}
