package card

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/font/opentype/tables"
	"golang.org/x/image/vector"
)

// canvas draws anti-aliased shapes and text on an image. Coordinates are card units, scale pixels
// each.
type canvas struct {
	img   *image.RGBA
	scale float64
	*pen
}

// pen is a canvas's working memory, kept between cards.
type pen struct {
	ras  vector.Rasterizer
	path path
	mask []uint8
}

// source gives the colour of each pixel a shape covers.
type source interface{ at(x, y int) color.RGBA }

// flat is one colour everywhere.
type flat color.RGBA

func (f flat) at(int, int) color.RGBA { return color.RGBA(f) }

// transform maps a path's points to pixels.
type transform struct{ sx, sy, dx, dy float64 }

// path is an outline in pixels.
type path struct {
	segs                   []ot.Segment
	minX, minY, maxX, maxY float32
}

func (p *path) reset() {
	p.segs = p.segs[:0]
	p.minX, p.minY = math.MaxFloat32, math.MaxFloat32
	p.maxX, p.maxY = -math.MaxFloat32, -math.MaxFloat32
}

// add appends a segment, its points mapped by t.
func (p *path) add(s ot.Segment, t transform) {
	n := 1
	switch s.Op {
	case ot.SegmentOpQuadTo:
		n = 2
	case ot.SegmentOpCubeTo:
		n = 3
	case ot.SegmentOpMoveTo, ot.SegmentOpLineTo:
	}
	for i := range n {
		x, y := float32(float64(s.Args[i].X)*t.sx+t.dx), float32(float64(s.Args[i].Y)*t.sy+t.dy)
		s.Args[i] = ot.SegmentPoint{X: x, Y: y}
		p.minX, p.maxX = min(p.minX, x), max(p.maxX, x)
		p.minY, p.maxY = min(p.minY, y), max(p.maxY, y)
	}
	p.segs = append(p.segs, s)
}

// fill draws the path in src, clipped to the image.
func (c *canvas) fill(src source) {
	p := &c.path
	if len(p.segs) == 0 {
		return
	}
	r := image.Rect(int(math.Floor(float64(p.minX))), int(math.Floor(float64(p.minY))),
		int(math.Ceil(float64(p.maxX))), int(math.Ceil(float64(p.maxY)))).Intersect(c.img.Rect)
	if r.Empty() {
		return
	}
	c.trace(r)
	if f, ok := src.(flat); ok {
		c.ras.Draw(c.img, r, image.NewUniform(color.RGBA(f)), image.Point{})
		return
	}
	if n := r.Dx() * r.Dy(); cap(c.mask) < n {
		c.mask = make([]uint8, n)
	}
	mask := &image.Alpha{Pix: c.mask[:r.Dx()*r.Dy()], Stride: r.Dx(), Rect: image.Rect(0, 0, r.Dx(), r.Dy())}
	c.ras.DrawOp = draw.Src
	c.ras.Draw(mask, mask.Rect, image.Opaque, image.Point{})
	c.ras.DrawOp = draw.Over
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := c.img.Pix[c.img.PixOffset(r.Min.X, y):]
		for i, a := range mask.Pix[(y-r.Min.Y)*mask.Stride:][:mask.Stride] {
			if a > 0 {
				over(row[i*4:i*4+4:i*4+4], src.at(r.Min.X+i, y), uint32(a))
			}
		}
	}
}

// over draws col on an opaque pixel at coverage a of 255.
func over(px []uint8, col color.RGBA, a uint32) {
	keep := 255*255 - uint32(col.A)*a
	for i, v := range [3]uint8{col.R, col.G, col.B} {
		px[i] = uint8((uint32(px[i])*keep + uint32(v)*a*255 + 255*255/2) / (255 * 255)) //nolint:gosec // at most 255
	}
}

// trace rasterizes the path, the rasterizer covering r.
func (c *canvas) trace(r image.Rectangle) {
	p := &c.path
	c.ras.Reset(r.Dx(), r.Dy())
	ox, oy := float32(r.Min.X), float32(r.Min.Y)
	for i, s := range p.segs {
		a := s.Args
		switch s.Op {
		case ot.SegmentOpMoveTo:
			if i > 0 {
				c.ras.ClosePath()
			}
			c.ras.MoveTo(a[0].X-ox, a[0].Y-oy)
		case ot.SegmentOpLineTo:
			c.ras.LineTo(a[0].X-ox, a[0].Y-oy)
		case ot.SegmentOpQuadTo:
			c.ras.QuadTo(a[0].X-ox, a[0].Y-oy, a[1].X-ox, a[1].Y-oy)
		case ot.SegmentOpCubeTo:
			c.ras.CubeTo(a[0].X-ox, a[0].Y-oy, a[1].X-ox, a[1].Y-oy, a[2].X-ox, a[2].Y-oy)
		}
	}
	c.ras.ClosePath()
}

// glyph draws a glyph, its layers in their own colours when it has them.
func (c *canvas) glyph(f *font.Face, gid font.GID, at transform, col color.RGBA) {
	if f.COLR != nil && len(f.CPAL) > 0 {
		if paint, ok := f.COLR.Search(tables.GlyphID(gid)); ok { //nolint:gosec // the emoji font has under 65,536 glyphs
			if layers, ok := paint.(tables.PaintColrLayersResolved); ok {
				for _, l := range layers {
					c.outline(f, font.GID(l.GlyphID), at, paletteColor(f.CPAL[0], l.PaletteIndex, col))
				}
				return
			}
		}
	}
	c.outline(f, gid, at, col)
}

// paletteColor is an entry of an emoji font's palette; 0xffff is the text's own colour.
func paletteColor(p []tables.ColorRecord, i uint16, text color.RGBA) color.RGBA {
	if int(i) >= len(p) {
		return text
	}
	e := p[i]
	return color.RGBAModel.Convert(color.NRGBA{R: e.Red, G: e.Green, B: e.Blue, A: e.Alpha}).(color.RGBA) //nolint:errcheck,forcetypeassert // RGBAModel's result
}

func (c *canvas) outline(f *font.Face, gid font.GID, at transform, col color.RGBA) {
	o, ok := f.GlyphDataOutline(tables.GlyphID(gid)) //nolint:gosec // a glyph of the font, under 65,536
	if !ok {
		return
	}
	c.path.reset()
	for _, s := range o.Segments {
		c.path.add(s, at)
	}
	c.fill(flat(col))
}

func seg(op ot.SegmentOp, pts ...float64) ot.Segment {
	s := ot.Segment{Op: op}
	for i := 0; i+1 < len(pts); i += 2 {
		s.Args[i/2] = ot.SegmentPoint{X: float32(pts[i]), Y: float32(pts[i+1])}
	}
	return s
}

// addRound adds a rectangle with corners of radius r to the path; reverse turns it the other way
// round, a hole in what is around it.
func (c *canvas) addRound(x, y, w, h, r float64, reverse bool) {
	const k = 0.5522847498 // a quarter circle as a cubic
	r = min(r, w/2, h/2)
	q := r * (1 - k)
	x1, y1 := x+w, y+h
	segs := []ot.Segment{
		seg(ot.SegmentOpMoveTo, x+r, y),
		seg(ot.SegmentOpLineTo, x1-r, y),
		seg(ot.SegmentOpCubeTo, x1-q, y, x1, y+q, x1, y+r),
		seg(ot.SegmentOpLineTo, x1, y1-r),
		seg(ot.SegmentOpCubeTo, x1, y1-q, x1-q, y1, x1-r, y1),
		seg(ot.SegmentOpLineTo, x+r, y1),
		seg(ot.SegmentOpCubeTo, x+q, y1, x, y1-q, x, y1-r),
		seg(ot.SegmentOpLineTo, x, y+r),
		seg(ot.SegmentOpCubeTo, x, y+q, x+q, y, x+r, y),
	}
	t := transform{sx: c.scale, sy: c.scale}
	if reverse { // mirrored left to right
		t.sx, t.dx = -c.scale, (2*x+w)*c.scale
	}
	for _, s := range segs {
		c.path.add(s, t)
	}
}

// round fills a rectangle with corners of radius r.
func (c *canvas) round(x, y, w, h, r float64, src source) {
	c.path.reset()
	c.addRound(x, y, w, h, r, false)
	c.fill(src)
}

// ring draws a circle line of the given width inside radius r.
func (c *canvas) ring(cx, cy, r, width float64, src source) {
	c.path.reset()
	c.addRound(cx-r, cy-r, 2*r, 2*r, r, false)
	in := r - width
	c.addRound(cx-in, cy-in, 2*in, 2*in, in, true)
	c.fill(src)
}

// picture draws img, a square, as a circle of radius r.
func (c *canvas) picture(cx, cy, r float64, img *image.RGBA) {
	if px := int(math.Round(2 * r * c.scale)); img.Rect.Dx() != px {
		img = cover(img, px, px)
	}
	pt := image.Pt(int(math.Round((cx-r)*c.scale)), int(math.Round((cy-r)*c.scale)))
	c.round(cx-r, cy-r, 2*r, 2*r, r, placed{img, pt})
}

// placed is an image put down at a point.
type placed struct {
	img *image.RGBA
	pt  image.Point
}

func (s placed) at(x, y int) color.RGBA {
	return s.img.RGBAAt(s.img.Rect.Min.X+x-s.pt.X, s.img.Rect.Min.Y+y-s.pt.Y)
}

// ramp is a horizontal gradient between two pixel columns.
type ramp struct {
	x0, x1   int
	from, to color.RGBA
}

func (g ramp) at(x, _ int) color.RGBA {
	return mix(g.from, g.to, min(max(float64(x-g.x0)/float64(max(g.x1-g.x0, 1)), 0), 1))
}

// paste copies src's top left part over the whole canvas.
func (c *canvas) paste(src *image.RGBA) { draw.Draw(c.img, c.img.Rect, src, src.Rect.Min, draw.Src) }
