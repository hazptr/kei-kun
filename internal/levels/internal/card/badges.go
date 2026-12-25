package card

import (
	"image/color"
	"math"

	ot "github.com/go-text/typesetting/font/opentype"
)

// Badge is one pill of the row under a rank card.
type Badge struct {
	Icon Icon
	// Words is the badge in words, "2 years", and Number what is left of it in a row whose words don't
	// fit, "2".
	Words, Number string
}

// Icon is a badge's picture, drawn from discs, boxes and strokes.
type Icon int

// The icons.
const (
	IconClock  Icon = iota // years on the server
	IconAnswer             // members helped
	IconBug                // reports fixed
)

// The row's measures, in card units: its place on the card, and a pill's parts from its left end.
const (
	badgeY      = 143
	badgeHeight = 24
	badgeGap    = 6
	badgeIconX  = 8
	badgeIcon   = 14 // the icon's side
	badgeTextX  = 27
	badgeEnd    = 10 // from the text to the right end
	badgePanel  = 0.55
)

func badgeStyle() style { return style{file: fontSemiBold, size: 14} }

// badges draws the row, all in words or, when that is too wide for the card, all as numbers.
func (b *brush) badges(row []Badge, accent color.RGBA) {
	lines, width := b.badgeLines(row, func(v *Badge) string { return v.Words })
	if width > cardWidth-2*pad {
		lines, _ = b.badgeLines(row, func(v *Badge) string { return v.Number })
	}
	x := float64(pad)
	for i, l := range lines {
		w := badgeTextX + l.width + badgeEnd
		b.round(x, badgeY, w, badgeHeight, badgeHeight/2, flat(alpha(ink(), badgePanel)))
		b.icon(row[i].Icon, x+badgeIconX, badgeY+(badgeHeight-badgeIcon)/2, accent)
		b.draw(l, x+badgeTextX, badgeY+17, white())
		x += w + badgeGap
	}
}

// badgeLines sets the text of each badge and measures the row they make.
func (b *brush) badgeLines(row []Badge, text func(*Badge) string) (lines []line, width float64) {
	lines = make([]line, len(row))
	width = float64(len(row)-1) * badgeGap
	for i := range row {
		lines[i] = b.set(text(&row[i]), badgeStyle(), 1e4)
		width += badgeTextX + lines[i].width + badgeEnd
	}
	return lines, width
}

// point is a place on an icon, in card units from its top left corner.
type point struct{ x, y float64 }

// icon draws an icon at x, y in col, the lines on it in ink.
func (b *brush) icon(kind Icon, x, y float64, col color.RGBA) {
	stroke := func(width float64, col color.RGBA, pts ...point) { b.stroke(x, y, width, flat(col), pts...) }
	switch kind {
	case IconClock:
		b.round(x+0.5, y+0.5, 13, 13, 6.5, flat(col))
		stroke(1.6, ink(), point{7, 3.8}, point{7, 7.4}, point{9.6, 9})
	case IconAnswer: // a speech bubble with a tick
		b.round(x+0.3, y+1, 13.4, 9.8, 3, flat(col))
		b.polygon(x, y, flat(col), point{3, 10}, point{7, 10}, point{3, 13.6})
		stroke(1.6, ink(), point{4.2, 6}, point{6.2, 8}, point{9.8, 4})
	case IconBug:
		for _, leg := range [][2]float64{{2.9, 4.6}, {7.6, 7.6}, {12.4, 10.4}} { // its foot and where it joins
			stroke(1.3, col, point{1, leg[0]}, point{4, leg[1]})
			stroke(1.3, col, point{13, leg[0]}, point{10, leg[1]})
		}
		b.round(x+4.4, y+0.6, 5.2, 4.4, 2.2, flat(col))
		b.round(x+3.3, y+3.4, 7.4, 10.2, 3.7, flat(col))
		stroke(1.1, ink(), point{7, 5.6}, point{7, 12.6})
	}
}

// polygon fills the shape between pts, from x, y.
func (c *canvas) polygon(x, y float64, src source, pts ...point) {
	c.path.reset()
	op := ot.SegmentOpMoveTo
	for _, p := range pts {
		c.path.add(seg(op, x+p.x, y+p.y), transform{sx: c.scale, sy: c.scale})
		op = ot.SegmentOpLineTo
	}
	c.fill(src)
}

// stroke draws a line through pts, from x, y, with round ends and joints; src is opaque, as they overlap.
func (c *canvas) stroke(x, y, width float64, src source, pts ...point) {
	r := width / 2
	for i, p := range pts {
		c.round(x+p.x-r, y+p.y-r, width, width, r, src)
		if i == 0 {
			continue
		}
		q := pts[i-1]
		d := math.Hypot(p.x-q.x, p.y-q.y)
		nx, ny := (q.y-p.y)/d*r, (p.x-q.x)/d*r
		c.polygon(x, y, src, point{q.x + nx, q.y + ny}, point{p.x + nx, p.y + ny}, point{p.x - nx, p.y - ny}, point{q.x - nx, q.y - ny})
	}
}
