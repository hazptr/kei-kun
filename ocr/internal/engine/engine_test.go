package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"github.com/hazptr/kei-kun/ocr/internal/imagefile"
)

// errorTexts are what a rule would look for; a screen shows at most one of them.
func errorTexts() []string {
	return []string{
		"HTTP error 403", "HTTP error 404", "HTTP error 429", "Failed to pass the site check", "No pages found",
		"Unable to resolve host", "Nenhuma página encontrada", "No se encontraron páginas",
	}
}

// screens are the images of testdata (screens.html), and the error text each shows; "" for none.
func screens() []string {
	return []string{
		"HTTP error 403", "Failed to pass the site check", "No pages found", "Failed to pass the site check",
		"HTTP error 404", "Unable to resolve host", "HTTP error 403", "Nenhuma página encontrada",
		"No se encontraron páginas", "", "", "",
	}
}

// key is s without what a reader gets wrong most: spaces, punctuation, case and accents.
func key(s string) string {
	s = strings.NewReplacer("á", "a", "í", "i", "é", "e", "ó", "o").Replace(strings.ToLower(s))
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// minRight of the 18 images with an error text are read right: the engine takes the U of one for a
// J. An update of it that finds fewer, or one text that isn't there, needs a look.
const minRight = 17

// TestRead holds the engine to its results on testdata, as they are and as small JPEGs of low
// quality. One engine for all of it: it reads one image at a time.
func TestRead(t *testing.T) {
	t.Parallel()
	e, err := New(t.Context(), "../../models")
	if err != nil {
		t.Fatalf("%v (make ocr-models)", err)
	}
	right := 0
	for i, want := range screens() {
		file, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("%d.png", i+1)))
		if err != nil {
			t.Fatal(err)
		}
		screen, err := imagefile.Decode(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		for name, m := range map[string]*image.RGBA{"as it is": screen, "small JPEG": reshared(t, screen)} {
			lines, err := e.Read(t.Context(), m)
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range errorTexts() {
				switch found := strings.Contains(key(joined(lines)), key(text)); {
				case found && text == want:
					right++
				case found:
					t.Errorf("screen %d, %s: found %q in\n%s", i+1, name, text, joined(lines))
				case text == want:
					t.Logf("screen %d, %s: no %q in\n%s", i+1, name, text, joined(lines))
				}
			}
		}
	}
	if right < minRight {
		t.Errorf("%d right, want at least %d", right, minRight)
	}
	checkOrder(t, e)
	checkManyLines(t, e)
}

// checkOrder: lines come from the top, those side by side from the left.
func checkOrder(t *testing.T, e *Engine) {
	t.Helper()
	m := written(t, 900, 500, []placedText{
		{"third row", 40, 400}, {"right", 600, 100}, {"second row", 300, 250}, {"left", 40, 100},
	})
	lines, err := e.Read(t.Context(), m)
	if got := joined(lines); err != nil || got != "left\nright\nsecond row\nthird row" {
		t.Errorf("read %q, %v", got, err)
	}
	empty, err := e.Read(t.Context(), image.NewRGBA(image.Rect(0, 0, 1, 1)))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("one pixel: %v, %v; want no line", empty, err)
	}
}

// checkManyLines: of 240 lines 200 are read, and none once the caller has gone.
func checkManyLines(t *testing.T, e *Engine) {
	t.Helper()
	texts := make([]placedText, 0, 240)
	for row := range 40 {
		for col := range 6 {
			texts = append(texts, placedText{fmt.Sprintf("word %d", 100+row*6+col), 30 + col*320, 50 + row*48})
		}
	}
	m := written(t, 1920, 1960, texts)
	lines, err := e.Read(t.Context(), m)
	if err != nil || len(lines) < 190 || len(lines) > maxLines || strings.Contains(joined(lines), "339") {
		t.Errorf("read %d lines, %v; want the first %d", len(lines), err, maxLines)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.Read(ctx, m); !errors.Is(err, context.Canceled) {
		t.Errorf("caller gone: %v", err)
	}
}

func joined(lines []Line) string {
	texts := make([]string, len(lines))
	for i, l := range lines {
		texts[i] = l.Text
	}
	return strings.Join(texts, "\n")
}

// reshared is m at half its width, through a JPEG of quality 30.
func reshared(tb testing.TB, m *image.RGBA) *image.RGBA {
	tb.Helper()
	small := image.NewRGBA(image.Rect(0, 0, 540, 540*m.Rect.Dy()/m.Rect.Dx()))
	xdraw.BiLinear.Scale(small, small.Rect, m, m.Rect, xdraw.Src, nil)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, small, &jpeg.Options{Quality: 30}); err != nil {
		tb.Fatal(err)
	}
	out, err := imagefile.Decode(tb.Context(), b.Bytes())
	if err != nil {
		tb.Fatal(err)
	}
	return out
}

// placedText is a text and where its first letter stands.
type placedText struct {
	text string
	x, y int
}

// written is a white image with texts in black, 32 px high.
func written(tb testing.TB, w, h int, texts []placedText) *image.RGBA {
	tb.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(m, m.Rect, image.White, image.Point{}, draw.Src)
	f, err := opentype.Parse(goregular.TTF)
	if err != nil {
		tb.Fatal(err)
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 32, DPI: 72})
	if err != nil {
		tb.Fatal(err)
	}
	for _, t := range texts {
		(&font.Drawer{Dst: m, Src: image.Black, Face: face, Dot: fixed.P(t.x, t.y)}).DrawString(t.text)
	}
	return m
}

func TestDecode(t *testing.T) {
	t.Parallel()
	names := []string{"", "a", "b"}
	step := func(best int, p float32) []float32 {
		s := []float32{.1, .1, .1}
		s[best] = p
		return s
	}
	tests := []struct {
		name  string
		steps [][]float32
		text  string
		conf  float64
	}{
		{"nothing", nil, "", 0},
		{"no letter", [][]float32{step(0, .9), step(0, .9)}, "", 0},
		{"one letter over two steps", [][]float32{step(1, .9), step(1, .5)}, "a", .9},
		{"the same letter twice", [][]float32{step(1, .9), step(0, .9), step(1, .5)}, "aa", .7},
		{"two letters", [][]float32{step(1, .75), step(2, .25)}, "ab", .5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			text, conf := decode(slices.Concat(tt.steps...), 3, names)
			if text != tt.text || math.Abs(conf-tt.conf) > 1e-6 {
				t.Errorf("%q %v, want %q %v", text, conf, tt.text, tt.conf)
			}
		})
	}
}

func TestLetters(t *testing.T) {
	t.Parallel()
	got, err := letters("PostProcess:\n  character_dict:\n  - a\n  - '1'\n  - ''''\n  - \"\\u3000\"\nOther: x\n")
	if want := []string{"", "a", "1", "'", "\u3000", " "}; err != nil || !slices.Equal(got, want) {
		t.Errorf("letters = %q, %v; want %q", got, err, want)
	}
	for _, bad := range []string{"", "  character_dict:\n  - \"\\q\"\n"} {
		if _, err := letters(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// TestBox finds a level and a tilted bar of text at their place and angle.
func TestBox(t *testing.T) {
	t.Parallel()
	for _, angle := range []float64{0, .3, -.3} {
		q := &probabilities{p: make([]float32, 480*480), w: 480, h: 480, seen: make([]bool, 480*480)}
		sin, cos := math.Sincos(angle)
		for y := range 480 {
			for x := range 480 {
				dx, dy := float64(x)-240, float64(y)-200
				if math.Abs(dx*cos+dy*sin) <= 100 && math.Abs(dy*cos-dx*sin) <= 8 {
					q.p[y*480+x] = .9
				}
			}
		}
		b := q.boxes()
		if len(b) != 1 || math.Abs(b[0].x-240) > 2 || math.Abs(b[0].y-200) > 2 || math.Abs(b[0].angle-angle) > .02 ||
			b[0].w < 200 || b[0].w > 240 || b[0].h < 17 || b[0].h > 45 {
			t.Errorf("angle %v: %+v", angle, b)
		}
	}
}
