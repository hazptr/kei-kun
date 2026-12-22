package engine

import (
	"image"
	"math"

	"golang.org/x/image/draw"
)

const (
	// longSide is the longer side of the image the lines are looked for in.
	longSide = 960
	// textAt is the probability from which a pixel is text; meanAt the least mean over a line.
	textAt = 0.2
	meanAt = 0.45
	// minPixels and minSide are the least a line covers, in the scaled image.
	minPixels = 12
	minSide   = 3
)

// shortSides are what the shorter side is padded to: a compiled model is kept per shape.
func shortSides() []int { return []int{480, 736, longSide} }

// box is a line in the image: its centre, its size along and across the text, and the text's angle.
type box struct{ x, y, w, h, angle float64 }

// lines finds the lines of m, from the top.
func (e *Engine) lines(m *image.RGBA) ([]box, error) {
	size := m.Bounds().Size()
	s := math.Min(1, longSide/float64(max(size.X, size.Y)))
	w := max(1, int(math.Round(float64(size.X)*s)))
	h := max(1, int(math.Round(float64(size.Y)*s)))
	padded := image.Pt(padTo(w, shortSides()), longSide)
	if size.X > size.Y {
		padded = image.Pt(longSide, padTo(h, shortSides()))
	}
	small := image.NewRGBA(image.Rectangle{Max: padded})
	draw.BiLinear.Scale(small, image.Rect(0, 0, w, h), m, m.Bounds(), draw.Src, nil)
	p, _, err := e.find.run(findInput(small), padded.X, padded.Y)
	if err != nil {
		return nil, err
	}
	out := (&probabilities{p: p, w: padded.X, h: padded.Y, seen: make([]bool, len(p))}).boxes()
	kx, ky := float64(size.X)/float64(w), float64(size.Y)/float64(h)
	for i := range out {
		b := &out[i]
		b.x, b.y, b.w, b.h = b.x*kx, b.y*ky, b.w*kx, b.h*ky
	}
	return out, nil
}

// padTo is the first of sizes n fits, or the last.
func padTo(n int, sizes []int) int {
	for _, s := range sizes {
		if n <= s {
			return s
		}
	}
	return sizes[len(sizes)-1]
}

// findInput is m as the first model takes it: blue, green, red, each normalised as in its training.
func findInput(m *image.RGBA) []float32 {
	mean, dev := [3]float32{.485, .456, .406}, [3]float32{.229, .224, .225}
	n := len(m.Pix) / 4
	x := make([]float32, 3*n)
	for i := range n {
		for c := range 3 {
			x[c*n+i] = (float32(m.Pix[4*i+2-c])/255 - mean[c]) / dev[c]
		}
	}
	return x
}

// probabilities is the first model's answer: how likely each pixel of the scaled image is text.
type probabilities struct {
	p    []float32
	w, h int
	seen []bool
}

// boxes are the areas of touching text pixels that are lines.
func (q *probabilities) boxes() []box {
	var out []box
	var area []int
	for i := range q.p {
		if q.seen[i] || q.p[i] <= textAt {
			continue
		}
		area = q.fill(area[:0], i)
		if b, ok := q.box(area); ok {
			out = append(out, b)
		}
	}
	return out
}

// fill appends to area the text pixels connected to pixel i.
func (q *probabilities) fill(area []int, i int) []int {
	q.seen[i] = true
	area = append(area, i)
	for n := 0; n < len(area); n++ {
		x, y := area[n]%q.w, area[n]/q.w
		for _, d := range [4]image.Point{{X: -1}, {X: 1}, {Y: -1}, {Y: 1}} {
			nx, ny := x+d.X, y+d.Y
			if nx < 0 || nx >= q.w || ny < 0 || ny >= q.h {
				continue
			}
			if j := ny*q.w + nx; !q.seen[j] && q.p[j] > textAt {
				q.seen[j] = true
				area = append(area, j)
			}
		}
	}
	return area
}

// box is the line an area is, with a margin: the model marks the middle of the letters only.
func (q *probabilities) box(area []int) (box, bool) {
	n := float64(len(area))
	var sum, mx, my float64
	for _, i := range area {
		sum += float64(q.p[i])
		mx += float64(i % q.w)
		my += float64(i / q.w)
	}
	if n < minPixels || sum/n < meanAt {
		return box{}, false
	}
	mx, my = mx/n, my/n
	angle := q.angle(area, mx, my)
	e := q.extent(area, mx, my, angle)
	if angle != 0 && e.w() < 3*e.h() { // too short to have a direction
		angle = 0
		e = q.extent(area, mx, my, 0)
	}
	w, h := e.w()+1, e.h()+1
	if min(w, h) < minSide {
		return box{}, false
	}
	margin := w * h * 1.4 / (w + h)
	sin, cos := math.Sincos(angle)
	u, v := (e.u0+e.u1)/2+.5, (e.v0+e.v1)/2+.5
	return box{
		x: mx + u*cos - v*sin, y: my + u*sin + v*cos,
		w: w + margin + .3*h, h: h + margin, angle: angle,
	}, true
}

// angle is the direction the area stretches in, 0 when that is nearer to upright.
func (q *probabilities) angle(area []int, mx, my float64) float64 {
	var xx, yy, xy float64
	for _, i := range area {
		x, y := float64(i%q.w)-mx, float64(i/q.w)-my
		xx += x * x
		yy += y * y
		xy += x * y
	}
	a := math.Atan2(2*xy, xx-yy) / 2
	if math.Abs(a) > math.Pi/4 {
		return 0
	}
	return a
}

// extent is how far an area reaches from its centre along (u) and across (v) a direction.
type extent struct{ u0, u1, v0, v1 float64 }

func (e extent) w() float64 { return e.u1 - e.u0 }
func (e extent) h() float64 { return e.v1 - e.v0 }

func (q *probabilities) extent(area []int, mx, my, angle float64) extent {
	sin, cos := math.Sincos(angle)
	e := extent{math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)}
	for _, i := range area {
		x, y := float64(i%q.w)-mx, float64(i/q.w)-my
		u, v := x*cos+y*sin, y*cos-x*sin
		e.u0, e.u1 = min(e.u0, u), max(e.u1, u)
		e.v0, e.v1 = min(e.v0, v), max(e.v1, v)
	}
	return e
}
