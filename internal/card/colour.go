package card

import (
	"image/color"
	"math"
)

// rgb is an opaque colour from 0xRRGGBB.
func rgb(v int) color.RGBA {
	return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff} //nolint:gosec // one byte each
}

// alpha is c at opacity a, premultiplied.
func alpha(c color.RGBA, a float64) color.RGBA {
	f := func(v uint8) uint8 { return uint8(math.Round(float64(v) * a)) }
	return color.RGBA{R: f(c.R), G: f(c.G), B: f(c.B), A: f(c.A)}
}

// mix is a with t of b.
func mix(a, b color.RGBA, t float64) color.RGBA {
	f := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t)) }
	return color.RGBA{R: f(a.R, b.R), G: f(a.G, b.G), B: f(a.B, b.B), A: f(a.A, b.A)}
}

// luminance is WCAG's relative luminance.
func luminance(c color.RGBA) float64 { return luminanceOf(linearOf(c.R), linearOf(c.G), linearOf(c.B)) }

func luminanceOf(r, g, b float64) float64 { return 0.2126*r + 0.7152*g + 0.0722*b }

// linearOf is the light of a colour value, 0 to 1.
func linearOf(v uint8) float64 {
	s := float64(v) / 255
	if s <= 0.04045 {
		return s / 12.92
	}
	return math.Pow((s+0.055)/1.055, 2.4)
}

// contrast is WCAG's contrast ratio of two colours, 1 to 21.
func contrast(a, b color.RGBA) float64 {
	x, y := luminance(a), luminance(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// legible is c lightened until its contrast on bg reaches ratio.
func legible(c, bg color.RGBA, ratio float64) color.RGBA {
	for t := 0.0; t < 1; t += 0.05 {
		if m := mix(c, rgb(0xffffff), t); contrast(m, bg) >= ratio {
			return m
		}
	}
	return rgb(0xffffff)
}

// hsl is c's hue in degrees, saturation and lightness.
func hsl(c color.RGBA) (h, s, l float64) {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	hi, lo := max(r, g, b), min(r, g, b)
	l = (hi + lo) / 2
	d := hi - lo
	if d == 0 {
		return 0, 0, l
	}
	s = d / (1 - math.Abs(2*l-1))
	switch hi {
	case r:
		h = math.Mod((g-b)/d+6, 6)
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h * 60, s, l
}

// fromHSL is hsl's inverse; the hue wraps, the others are clamped.
func fromHSL(h, s, l float64) color.RGBA {
	h = math.Mod(math.Mod(h, 360)+360, 360)
	s, l = min(max(s, 0), 1), min(max(l, 0), 1)
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	var r, g, b float64
	switch int(h / 60) {
	case 0:
		r, g = c, x
	case 1:
		r, g = x, c
	case 2:
		g, b = c, x
	case 3:
		g, b = x, c
	case 4:
		r, b = x, c
	default:
		r, b = c, x
	}
	f := func(v float64) uint8 { return uint8(math.Round((v + l - c/2) * 255)) }
	return color.RGBA{R: f(r), G: f(g), B: f(b), A: 0xff}
}

// turned is c with its hue turned by deg.
func turned(c color.RGBA, deg float64) color.RGBA {
	h, s, l := hsl(c)
	return fromHSL(h+deg, s, l)
}
