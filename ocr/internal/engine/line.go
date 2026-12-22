package engine

import (
	"errors"
	"image"
	"math"
	"strconv"
	"strings"
)

const (
	// lineHeight is the height every line is scaled to.
	lineHeight = 48
	// maxSamples is how many pixels a side are averaged into one when a line shrinks: enough for
	// letters 400 px high, and a bound on what a line that fills a large image costs.
	maxSamples = 8
)

// lineWidths are what a line is padded to: a compiled model is kept per shape. A longer line is read
// up to the last.
func lineWidths() []int { return []int{320, 640, 1600} }

// cut is the line b of m as the second model takes it, turned level and scaled to lineHeight, and
// its padded width.
func cut(m *image.RGBA, b box) (x []float32, width int) {
	used := max(8, int(lineHeight*b.w/b.h))
	width = padTo(used, lineWidths())
	used = min(used, width)
	x = make([]float32, 3*lineHeight*width)
	step := b.h / lineHeight
	k := min(maxSamples, max(1, int(math.Round(step))))
	sin, cos := math.Sincos(b.angle)
	for j := range lineHeight {
		for i := range used {
			var sum [3]float64
			for s := range k * k {
				u := (float64(i)+(float64(s%k)+.5)/float64(k))*step - b.w/2
				v := (float64(j)+(float64(s/k)+.5)/float64(k))*step - b.h/2
				add(&sum, m, b.x+u*cos-v*sin-.5, b.y+u*sin+v*cos-.5)
			}
			for c := range 3 { // blue, green, red
				x[(c*lineHeight+j)*width+i] = float32(sum[2-c]/float64(k*k)/127.5 - 1)
			}
		}
	}
	return x, width
}

// add adds the colour of m at a point between its pixels; outside m the nearest pixel's.
func add(sum *[3]float64, m *image.RGBA, x, y float64) {
	right, bottom := m.Rect.Dx()-1, m.Rect.Dy()-1
	x, y = min(max(x, 0), float64(right)), min(max(y, 0), float64(bottom))
	x0, y0 := int(x), int(y)
	fx, fy := x-float64(x0), y-float64(y0)
	at := y0*m.Stride + 4*x0
	dx, dy := 0, 0
	if x0 < right {
		dx = 4
	}
	if y0 < bottom {
		dy = m.Stride
	}
	for c := range 3 {
		p := m.Pix[at+c:]
		top := float64(p[0])*(1-fx) + float64(p[dx])*fx
		low := float64(p[dy])*(1-fx) + float64(p[dy+dx])*fx
		sum[c] += top*(1-fy) + low*fy
	}
}

// decode is the text of the second model's answer p, for each step along the line the probability
// of every letter, and the mean probability of the letters taken. A letter repeated in the next
// step is the same one, unless letter 0, "none", stands between.
func decode(p []float32, n int, letters []string) (string, float64) {
	var text strings.Builder
	var sum, count float64
	last := 0
	for ; len(p) >= n; p = p[n:] {
		best := 0
		for i, v := range p[:n] {
			if v > p[best] {
				best = i
			}
		}
		if best != 0 && best != last {
			text.WriteString(letters[best])
			sum += float64(p[best])
			count++
		}
		last = best
	}
	if count == 0 {
		return "", 0
	}
	return text.String(), sum / count
}

// letters reads what the second model's outputs stand for from its rec.yml: 0 is "none", then the
// file's character_dict in order, then the space.
func letters(conf string) ([]string, error) {
	_, list, ok := strings.Cut(conf, "character_dict:\n")
	if !ok {
		return nil, errors.New("rec.yml has no character_dict")
	}
	out := []string{""}
	for line := range strings.Lines(list) {
		v, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "  - ")
		if !ok {
			break
		}
		switch {
		case len(v) > 1 && v[0] == '\'':
			v = strings.ReplaceAll(v[1:len(v)-1], "''", "'")
		case len(v) > 1 && v[0] == '"':
			q, err := strconv.Unquote(v)
			if err != nil {
				return nil, errors.New("rec.yml: bad letter " + v)
			}
			v = q
		}
		out = append(out, v)
	}
	return append(out, " "), nil
}
