package card

import (
	"image"
	"image/color"
	"math"
)

// Background names what a card is drawn on.
type Background string

// The built-in backgrounds, drawn in shades of the accent colour, and the operator's own image.
const (
	BackgroundPlain  Background = "plain"
	BackgroundGlow   Background = "glow"
	BackgroundAurora Background = "aurora"
	BackgroundWaves  Background = "waves"
	BackgroundRings  Background = "rings"
	BackgroundCustom Background = "custom"
)

// ink is the darkest shade cards start from: apart from Discord's dark theme (#313338, #1a1a1e)
// once tinted, and a dark card on its light one.
func ink() color.RGBA { return rgb(0x12141b) }

// base is the background's flat shade under accent.
func base(accent color.RGBA) color.RGBA { return mix(ink(), deep(accent), 0.14) }

// deep is accent as a background's light: dark enough for white text and the accent itself to
// stand out on it, whatever the accent (a yellow of the lightness of a blue is far brighter).
func deep(accent color.RGBA) color.RGBA {
	h, s, l := hsl(accent)
	s, l = min(s, 0.6), min(max(l, 0.3), 0.44)
	for contrast(white(), fromHSL(h, s, l)) < 5 {
		l -= 0.01
	}
	return fromHSL(h, s, l)
}

// vivid is accent as text and bars: lightened where the background needs it.
func vivid(accent color.RGBA) color.RGBA {
	ratio := 4.5
	if _, s, _ := hsl(accent); s < 0.15 {
		ratio = 9 // a grey needs more to look chosen rather than disabled
	}
	return legible(accent, mix(base(accent), deep(accent), 0.2), ratio)
}

// beside is the colour a bar runs to from vivid.
func beside(accent color.RGBA) color.RGBA {
	return legible(turned(vivid(accent), 35), base(accent), 4.5)
}

// shader gives a pixel's colour at (x, y) in card units.
type shader func(x, y float64) color.RGBA

// paint fills a w×h pixel image from s.
func paint(w, h int, scale float64, s shader) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		row := img.Pix[y*img.Stride:]
		for x := range w {
			c := s((float64(x)+0.5)/scale, (float64(y)+0.5)/scale)
			row[x*4], row[x*4+1], row[x*4+2], row[x*4+3] = c.R, c.G, c.B, 0xff
		}
	}
	return img
}

// light is a soft round light.
type light struct {
	x, y, r float64
	col     color.RGBA
	power   float64
}

// lit is b under lights.
func lit(b color.RGBA, x, y float64, lights []light) color.RGBA {
	for _, l := range lights {
		d := ((x-l.x)*(x-l.x) + (y-l.y)*(y-l.y)) / (l.r * l.r)
		if d < 4 {
			b = mix(b, l.col, l.power*math.Exp(-d*2))
		}
	}
	return b
}

// builtin draws a built-in background of w×h pixels.
func builtin(kind Background, accent color.RGBA, w, h int, scale float64) *image.RGBA {
	b := base(accent)
	accent = deep(accent)
	cw, ch := float64(w)/scale, float64(h)/scale
	switch kind {
	case BackgroundGlow:
		lights := []light{
			{x: cw * 0.95, y: -20, r: cw * 0.62, col: accent, power: 0.6},
			{x: 0, y: ch + 10, r: cw * 0.45, col: turned(accent, 40), power: 0.4},
		}
		return paint(w, h, scale, func(x, y float64) color.RGBA { return lit(b, x, y, lights) })
	case BackgroundAurora:
		lights := []light{
			{x: cw * 0.05, y: -ch * 0.1, r: cw * 0.5, col: turned(accent, -55), power: 0.5},
			{x: cw * 0.62, y: -ch * 0.15, r: cw * 0.4, col: accent, power: 0.55},
			{x: cw * 1.02, y: ch * 0.95, r: cw * 0.55, col: turned(accent, 55), power: 0.5},
		}
		return paint(w, h, scale, func(x, y float64) color.RGBA { return lit(b, x, y, lights) })
	case BackgroundWaves:
		return paint(w, h, scale, waves(b, accent, cw, ch))
	case BackgroundRings:
		return paint(w, h, scale, rings(b, accent, cw))
	case BackgroundPlain, BackgroundCustom:
	}
	return paint(w, h, scale, func(float64, float64) color.RGBA { return b })
}

// waves layers three translucent waves over the lower part.
func waves(b, accent color.RGBA, cw, ch float64) shader {
	type wave struct {
		top, height, length, phase, power float64
		col                               color.RGBA
	}
	ws := []wave{
		{top: 0.36, height: 13, length: 0.95, phase: 0.4, power: 0.2, col: turned(accent, 30)},
		{top: 0.56, height: 11, length: 0.7, phase: 2.6, power: 0.24, col: accent},
		{top: 0.76, height: 9, length: 0.85, phase: 4.4, power: 0.28, col: turned(accent, -25)},
	}
	return func(x, y float64) color.RGBA {
		c := b
		for i := range ws {
			v := &ws[i]
			top := v.top*ch + v.height*math.Sin(2*math.Pi*x/(cw*v.length)+v.phase)
			c = mix(c, v.col, v.power*min(max((y-top)*2, 0), 1))
		}
		return c
	}
}

// rings draws widening bands around the top right corner.
func rings(b, accent color.RGBA, cw float64) shader {
	const band = 44
	return func(x, y float64) color.RGBA {
		d := math.Hypot(x-cw*0.93, y-6)
		fade := max(1-d/(cw*0.95), 0)
		n := math.Floor(d / band)
		step := min(max((d-n*band)*2, 0), 1) // the band's edge, smoothed
		p := func(n float64) float64 { return max(0.6-0.1*n, 0.04) }
		return mix(b, turned(accent, d/9), fade*(p(n-1)+(p(n)-p(n-1))*step))
	}
}

// scrim darkens the operator's image under the text: at most this much of it shows.
const scrim = 0.52

// panelOf is how opaque the panels under the text are: more over the operator's image, which may
// be anything.
func panelOf(k Background) float64 {
	if k == BackgroundCustom {
		return 0.72
	}
	return 0.45
}

// custom cuts the middle out of src to w×h pixels, darkened so the text stays readable on any
// image.
func custom(src image.Image, w, h int) *image.RGBA {
	img := cover(src, w, h)
	for i := 0; i < len(img.Pix); i += 4 {
		c := mix(ink(), color.RGBA{R: img.Pix[i], G: img.Pix[i+1], B: img.Pix[i+2], A: 0xff}, scrim)
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, 0xff
	}
	return img
}
