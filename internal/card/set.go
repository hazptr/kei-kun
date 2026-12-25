package card

import (
	"image/color"
	"slices"

	"github.com/go-text/typesetting/di"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/math/fixed"

	"github.com/hazptr/kei-kun/internal/msgtext"
)

// setText is a text shaped once, whatever width it is broken to and whatever size it is drawn at.
type setText struct {
	clusters []cluster // in reading order
	rtl      bool
	dots     cluster // the ellipsis after a cut
	px       float64 // the pixels per em it is shaped at
}

// cluster is what is drawn as one: a letter with its marks, a ligature, a thing.
type cluster struct {
	run    *shaping.Output // nil for a thing
	glyphs []shaping.Glyph
	thing  thing
	width  float64 // in pixels, as shaped
	level  uint8
	before lineBreak
	blank  bool
	struck bool
	tall   bool // of a script whose marks stack
}

// lineBreak is whether a line may end before a cluster.
type lineBreak uint8

const (
	breakNever lineBreak = iota
	breakInWord
	breakAtWord
)

// line is a part of a text in the order it is drawn in.
type line struct {
	clusters []cluster // left to right
	width    float64   // card units
	zoom     float64   // from the pixels it is shaped at to those it is drawn at
}

// The widths of things, in ems.
const (
	pictureWidth = 1.3 // with a little room on both sides
	pictureSide  = 1.2
	barWidth     = 0.55
)

// set shapes d in st at px pixels per em.
func (t *typesetter) set(d *drawn, st style, px float64) (*setText, error) {
	own, err := t.face(st.file)
	if err != nil {
		return nil, err
	}
	s := &setText{rtl: rightToLeft(classes(d.text)), px: px}
	in := shaping.Input{Face: own, Size: fixed.Int26_6(px * 64), Language: language.NewLanguage("en")}
	if st.tabular {
		in.FontFeatures = []shaping.FontFeature{{Tag: ot.MustNewTag("tnum"), Value: 1}}
	}
	base := uint8(0)
	if s.rtl {
		base = 1
	}
	dots := in
	dots.Text = []rune(ellipsis)
	dots.RunEnd, dots.Direction = len(dots.Text), directionOf(base)
	out := t.shape(dots)
	s.dots = cluster{run: &out, glyphs: out.Glyphs, width: float64(out.Advance) / 64, level: base}
	if len(d.text) == 0 {
		return s, nil
	}
	in.Text = slices.Clone(d.text)
	for i, r := range in.Text {
		if r == '\t' {
			in.Text[i] = ' '
		}
	}
	breaks, level := t.breaks(d), levels(d.text, s.rtl)
	for start := 0; start < len(d.text); {
		end := start + 1
		for end < len(d.text) && level[end] == level[start] {
			end++
		}
		in.RunStart, in.RunEnd, in.Direction = start, end, directionOf(level[start])
		for _, part := range t.split.Split(in, oneFace{own}) { // by script
			part.Direction = in.Direction
			t.part(s, d, part, level[start])
		}
		start = end
	}
	at := 0
	for i := range s.clusters {
		c := &s.clusters[i]
		c.before = breaks[at]
		at += c.size()
	}
	return s, nil
}

// size is how many characters c is.
func (c *cluster) size() int {
	if c.run == nil {
		return 1
	}
	return c.glyphs[0].RunesCount()
}

func directionOf(level uint8) di.Direction {
	if level%2 == 1 {
		return di.DirectionRTL
	}
	return di.DirectionLTR
}

// part adds a part of d of one direction and script to s, each face shaped alone.
func (t *typesetter) part(s *setText, d *drawn, part shaping.Input, level uint8) {
	for start := part.RunStart; start < part.RunEnd; {
		end := start + 1
		if d.faces[start] == nil {
			c := cluster{thing: d.things[start], width: barWidth * s.px, level: level, struck: d.struck[start]}
			if c.thing.picture != nil {
				c.width = pictureWidth * s.px
			}
			s.clusters = append(s.clusters, c)
			start = end
			continue
		}
		for end < part.RunEnd && d.faces[end] == d.faces[start] {
			end++
		}
		run := part
		run.RunStart, run.RunEnd, run.Face = start, end, d.faces[start]
		s.shaped(t.shape(run), d, level)
		start = end
	}
}

// shaped adds the clusters of a run to s.
func (s *setText) shaped(run shaping.Output, d *drawn, level uint8) {
	first := len(s.clusters)
	for i := 0; i < len(run.Glyphs); {
		at, end := run.Glyphs[i].TextIndex(), i+1
		for end < len(run.Glyphs) && run.Glyphs[end].TextIndex() == at {
			end++
		}
		c := cluster{run: &run, glyphs: run.Glyphs[i:end], level: level, struck: d.struck[at], blank: true}
		for _, g := range c.glyphs {
			c.width += float64(g.Advance) / 64
		}
		for _, r := range d.text[at : at+c.size()] {
			c.blank = c.blank && (msgtext.Blank(r) || msgtext.Direction(r))
			c.tall = c.tall || tall(r)
		}
		s.clusters = append(s.clusters, c)
		i = end
	}
	if level%2 == 1 { // shaped from left to right too
		slices.Reverse(s.clusters[first:])
	}
}

// tall reports a letter of the Indic scripts, Thai, Lao, Burmese or Khmer, whose marks stand above and
// below each other.
func tall(r rune) bool {
	return r >= 0x900 && r <= 0xeff || r >= 0x1000 && r <= 0x109f || r >= 0x1780 && r <= 0x17ff
}

// breaks is where lines of text may end: before each character, by the rules of its script. Those
// without spaces between words have no such places but between letters, never after a vowel that is
// written before its letter. A bar is a word.
func (t *typesetter) breaks(d *drawn) []lineBreak {
	out := make([]lineBreak, len(d.text))
	t.clusters.Init(d.text)
	for it := t.clusters.GraphemeIterator(); it.Next(); {
		if at := it.Grapheme().Offset; at > 0 && (!leads(d.text[at-1]) || leads(d.text[at])) {
			out[at] = breakInWord
		}
	}
	for it := t.clusters.LineIterator(); it.Next(); {
		if at := it.Line().Offset; out[at] == breakInWord && (!d.bar(at-1) || !d.bar(at)) {
			out[at] = breakAtWord
		}
	}
	return out
}

// bar reports whether a piece of a bar stands at i.
func (d *drawn) bar(i int) bool {
	th, ok := d.things[i]
	return ok && th.picture == nil
}

// leads reports a Thai or Lao vowel written before the letter it follows in speech.
func leads(r rune) bool { return r >= 0xe40 && r <= 0xe44 || r >= 0xec0 && r <= 0xec4 }

// shape shapes a run. One of hidden characters alone may come out without a glyph: it gets an empty
// one (unseen).
func (t *typesetter) shape(run shaping.Input) shaping.Output {
	out := t.shaper.Shape(run)
	if len(out.Glyphs) == 0 {
		out.Glyphs = []shaping.Glyph{{ClusterIndex: run.RunStart, RuneCount: run.RunEnd - run.RunStart, GlyphCount: 1}}
	}
	return out
}

// unseen reports shape's empty glyph: its ID 0 would draw the font's box for a missing character.
func unseen(g *shaping.Glyph) bool { return g.GlyphID == 0 && g.Advance == 0 }

// part is a line's clusters, from one to before another.
type part struct{ from, to int }

// wrap breaks s into lines of width shaped pixels: between words, in a word only when it is longer than a
// line. Blanks at a line's end don't count.
func (s *setText) wrap(width float64) []part {
	var out []part
	start, word, wide := 0, 0, 0.0
	for i := 0; i < len(s.clusters); i++ {
		c := &s.clusters[i]
		if i > start && c.before == breakAtWord {
			word = i
		}
		if end := s.breakAt(start, word, i); !c.blank && wide+c.width > width && end > start {
			out = append(out, part{start, end})
			start, word, wide = end, end, 0
			i = end - 1
			continue
		}
		wide += c.width
	}
	return append(out, part{start, len(s.clusters)})
}

// breakAt is where the line from start ends when the cluster at i has no more room, word being the last
// place between two words; start when it can't end before i.
func (s *setText) breakAt(start, word, i int) int {
	if word > start {
		return word
	}
	for i > start && s.clusters[i].before == breakNever {
		i--
	}
	return i
}

// solid is p without the blanks at its end.
func (s *setText) solid(p part) part {
	for p.to > p.from && s.clusters[p.to-1].blank {
		p.to--
	}
	return p
}

// width is p's in shaped pixels, without the blanks at its end.
func (s *setText) width(p part) float64 {
	w := 0.0
	p = s.solid(p)
	for i := p.from; i < p.to; i++ {
		w += s.clusters[i].width
	}
	return w
}

// cut is the start of p that fits in width shaped pixels with the ellipsis after it.
func (s *setText) cut(p part, width float64) part {
	width -= s.dots.width
	p = s.solid(p)
	for p.to > p.from && s.width(p) > width {
		p.to--
		for p.to > p.from && s.clusters[p.to].before == breakNever {
			p.to--
		}
		p = s.solid(p)
	}
	return p
}

// line is p to draw at size card units, scale pixels each, with the ellipsis after it if dots.
func (s *setText) line(p part, size, scale float64, dots bool) line {
	p = s.solid(p)
	l := line{clusters: slices.Clone(s.clusters[p.from:p.to]), zoom: size * scale / s.px}
	if dots {
		l.clusters = append(l.clusters, s.dots)
	}
	visual(l.clusters, func(c *cluster) uint8 { return c.level })
	for i := range l.clusters {
		l.width += l.clusters[i].width
	}
	l.width *= l.zoom / scale
	return l
}

// line sets s in st, cut to maxWidth card units with an ellipsis; scale is pixels per card unit.
func (t *typesetter) line(s string, st style, maxWidth, scale float64) (line, error) {
	d, err := t.resolve(s, st.file)
	if err != nil || len(d.text) == 0 {
		return line{}, err
	}
	set, err := t.set(&d, st, st.size*scale)
	if err != nil {
		return line{}, err
	}
	all := part{0, len(set.clusters)}
	if set.width(all) <= maxWidth*scale {
		return set.line(all, st.size, scale, false), nil
	}
	return set.line(set.cut(all, maxWidth*scale), st.size, scale, true), nil
}

// draw draws l with its left end at x and its baseline at y, in col but for its emoji and pictures.
func (c *canvas) draw(l line, x, y float64, col color.RGBA) {
	px, py := x*c.scale, y*c.scale
	for i := range l.clusters {
		k := &l.clusters[i]
		if k.run == nil {
			px += k.width * l.zoom // drawn by things
			continue
		}
		unit := float64(k.run.Size) / 64 / float64(k.run.Face.Upem()) * l.zoom
		for j := range k.glyphs {
			g := &k.glyphs[j]
			if unseen(g) {
				continue
			}
			at := transform{sx: unit, sy: -unit, dx: px + float64(g.XOffset)/64*l.zoom, dy: py - float64(g.YOffset)/64*l.zoom}
			c.glyph(k.run.Face, g.GlyphID, at, col)
			px += float64(g.Advance) / 64 * l.zoom
		}
	}
}
