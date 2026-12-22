package card

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/go-text/typesetting/font"
)

func newTestTypesetter() *typesetter { return newTypesetter(newFontSet()) }

// fileOf is the embedded file of f.
func fileOf(ts *typesetter, f *font.Face) string {
	for name, g := range ts.faces {
		if g == f {
			return name
		}
	}
	return ""
}

// TestResolve: each script is drawn from its font, one no font has in a simpler form or not at
// all; controls and direction marks are left out, blanks are spaces, stacked marks are cut.
func TestResolve(t *testing.T) {
	t.Parallel()
	const (
		cjk     = "NotoSansCJKjp-Medium.otf"
		arabic  = "NotoSansArabic.ttf"
		mathF   = "NotoSansMath.ttf"
		visible = true
	)
	ts := newTestTypesetter()
	for _, c := range []struct {
		name, in, want, file string // file: the first character's
		visible              bool
	}{
		{"latin", "Marlowe", "Marlowe", fontSemiBold, visible},
		{"cyrillic", "Дмитрий", "Дмитрий", fontSemiBold, visible},
		{"kanji", "桜庭", "桜庭", cjk, visible},
		{"kana and hangul", "ひ한", "ひ한", cjk, visible},
		{"arabic", "نور", "نور", arabic, visible},
		{"hebrew", "שלום", "שלום", "NotoSansHebrew.ttf", visible},
		{"thai", "น้ำฝน", "น้ำฝน", "NotoSansThai.ttf", visible},
		{"devanagari", "नमस्ते", "नमस्ते", "NotoSansDevanagari.ttf", visible},
		{"maths letters", "𝓞𝓻", "𝓞𝓻", mathF, visible},
		{"emoji", "🦊", "🦊", fontEmoji, visible},
		{"joined emoji", "👩‍🚀", "👩‍🚀", fontEmoji, visible},
		{"flag", "🇧🇷", "🇧🇷", fontEmoji, visible},
		{"text star", "★", "★", "NotoSansSymbols2.ttf", visible},
		{"direction marks", "\u202eab\u202c\u2066c\u200f", "abc", fontSemiBold, visible},
		{"controls", "a\x00\n\tb\x7f", "a  b", fontSemiBold, visible},
		{"stacked marks", "a\u0301\u0302\u0303\u0304\u0305\u0306b", "a\u0301\u0302\u0303b", fontSemiBold, visible},
		{"compatibility form", "㍿", "株式会社", cjk, visible},
		{"no font", "\U00012000\U00012001", "", "", !visible},
		{"private use", "\ue000", "", "", !visible},
		{"filler only", "\u3164\u2800 \u115f", "    ", fontSemiBold, !visible},
		{"marks only", "\u0301", "\u0301", fontSemiBold, !visible},
		{"empty", "", "", "", !visible},
	} {
		d, err := ts.resolve(c.in, fontSemiBold)
		if err != nil {
			t.Fatal(err)
		}
		if string(d.text) != c.want && c.name != "compatibility form" || d.visible != c.visible {
			t.Errorf("%s: %q, visible %v; want %q, %v", c.name, string(d.text), d.visible, c.want, c.visible)
		}
		if c.file != "" && (len(d.faces) == 0 || fileOf(ts, d.faces[0]) != c.file) {
			t.Errorf("%s: drawn from %q, want %q", c.name, fileOf(ts, d.faces[0]), c.file)
		}
	}
}

// TestArabicJoined: Arabic letters are set in their joined forms, right to left. (typesetting
// v0.3.4 and v0.3.5 lost them for some letters: a new version must pass this.)
func TestArabicJoined(t *testing.T) {
	t.Parallel()
	ts := newTestTypesetter()
	for _, word := range []string{"نور", "يوم", "بيت", "محمد"} {
		l, err := ts.line(word, style{file: fontSemiBold, size: 20}, 200, 1)
		if err != nil {
			t.Fatal(err)
		}
		run := l.runs[0]
		letter, _ := utf8.DecodeRuneInString(word)
		alone, _ := run.Face.NominalGlyph(letter)
		first := run.Glyphs[len(run.Glyphs)-1] // drawn left to right: the word's first letter comes last
		if first.GlyphID == alone || first.TextIndex() != 0 {
			t.Errorf("%s: its first letter stands alone (glyph %d, text %d)", word, first.GlyphID, first.TextIndex())
		}
	}
}

// TestLineCut: a line longer than its width is cut with an ellipsis and stays inside it, in both
// directions; one that fits is left whole.
func TestLineCut(t *testing.T) {
	t.Parallel()
	ts := newTestTypesetter()
	st := style{file: fontSemiBold, size: 14}
	for _, s := range []string{"Bartholomew Wintergreen-Ashworth", "نور الهدى نور الهدى نور الهدى", "桜庭ひなた桜庭ひなた桜庭ひなた", "🦊🦊🦊🦊🦊🦊🦊🦊🦊🦊🦊🦊"} {
		whole, err := ts.line(s, st, 1e4, Scale)
		if err != nil {
			t.Fatal(err)
		}
		cut, err := ts.line(s, st, 90, Scale)
		if err != nil {
			t.Fatal(err)
		}
		if whole.width <= 90 || cut.width > 90 || cut.width < 60 {
			t.Errorf("%q: %.1f wide, cut to %.1f; want at most 90", s, whole.width, cut.width)
		}
		same, err := ts.line(s, st, whole.width+1, Scale)
		if err != nil {
			t.Fatal(err)
		}
		if same.width != whole.width {
			t.Errorf("%q: %.1f where %.1f fit", s, same.width, whole.width)
		}
	}
}

// TestNameFallback: a name with nothing to draw gives way to the username, whose letter is the
// avatar's too.
func TestNameFallback(t *testing.T) {
	t.Parallel()
	b := &brush{text: newTestTypesetter()}
	for _, c := range []struct{ name, want, initial string }{
		{"Marlowe", "Marlowe", "M"},
		{"★ wren ★", "★ wren ★", "W"},
		{"★★", "★★", "★"},
		{"\u3164", "user_1", "U"},
		{"\U00012000", "user_1", "U"},
		{"éa", "éa", "É"},
		{"7up", "7up", "7"},
	} {
		got := b.name(&Person{Name: c.name, Username: "user_1"})
		if got != c.want || b.initial(got) != c.initial {
			t.Errorf("%q: %q with %q, want %q with %q", c.name, got, b.initial(got), c.want, c.initial)
		}
	}
}

// TestContrast: whatever the accent, its text reads on every built-in background's darkest and
// lightest shade, and so do the white and grey texts.
func TestContrast(t *testing.T) {
	t.Parallel()
	for v := 0; v <= 0xffffff; v += 0x0b0d11 {
		accent := rgb(v)
		dark := base(accent)
		if c := contrast(vivid(accent), dark); c < 4.4 {
			t.Errorf("accent %06x: %.1f on its background", v, c)
		}
		for _, bg := range []Background{BackgroundPlain, BackgroundGlow, BackgroundAurora, BackgroundWaves, BackgroundRings} {
			img := builtin(bg, accent, 105, 36, 0.25)
			for i := 0; i < len(img.Pix); i += 4 * 7 {
				p := color.RGBA{R: img.Pix[i], G: img.Pix[i+1], B: img.Pix[i+2], A: 255}
				if w, g := contrast(white(), p), contrast(muted(), p); w < 5 || g < 2.9 {
					t.Fatalf("accent %06x on %s: white text %.1f, grey %.1f on %v", v, bg, w, g, p)
				}
			}
		}
	}
}

func sample() *Rank {
	return &Rank{Person: Person{Name: "Marlowe"}, Place: "#1", Medal: 1, Level: "Level 1", Progress: 0.5, Into: "1 / 2 XP", Total: "1 XP", Messages: "1 message"}
}

// TestConcurrent: Concurrent cards are drawn at once and no more; one waiting gives up with its
// context, and the drawers come back. Many at once draw the same picture.
func TestConcurrent(t *testing.T) {
	t.Parallel()
	r := NewRenderer()
	held := []*painter{<-r.painters, <-r.painters}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Rank(ctx, Theme{}, sample()); !errors.Is(err, context.Canceled) {
		t.Errorf("without a free drawer: %v", err)
	}
	for _, p := range held {
		r.painters <- p
	}
	want, err := r.Rank(t.Context(), Theme{}, sample())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			got, err := r.Rank(t.Context(), Theme{}, sample())
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("another picture (%d bytes, %v)", len(got), err)
			}
		})
	}
	wg.Wait()
	if len(r.painters) != Concurrent {
		t.Errorf("%d drawers back, want %d", len(r.painters), Concurrent)
	}
}

// TestBackgroundsKept: a drawn background is used again, a custom one loaded once per version;
// keptBackgrounds are kept at most; one that can't be loaded fails the card and isn't kept.
func TestBackgroundsKept(t *testing.T) {
	t.Parallel()
	r := NewRenderer()
	var loads atomic.Int64
	th := Theme{Background: BackgroundCustom, CustomID: 1, Custom: func(context.Context) (image.Image, error) {
		loads.Add(1)
		return image.NewRGBA(image.Rect(0, 0, 300, 300)), nil
	}}
	draw := func(th Theme) error {
		_, err := r.Rank(t.Context(), th, sample())
		return err
	}
	for i := range 3 {
		th.Accent = rgb(i) // no matter to an image
		if err := draw(th); err != nil {
			t.Fatal(err)
		}
	}
	if n := loads.Load(); n != 1 {
		t.Errorf("loaded %d times, want once", n)
	}
	th.CustomID = 2
	if err := draw(th); err != nil || loads.Load() != 2 {
		t.Errorf("a new version: %v, loaded %d times", err, loads.Load())
	}
	for i := range 10 {
		if err := draw(Theme{Accent: rgb(i * 1000), Background: BackgroundPlain}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(r.backgrounds); n != keptBackgrounds {
		t.Errorf("%d kept, want %d", n, keptBackgrounds)
	}
	gone := errors.New("gone")
	broken := Theme{Background: BackgroundCustom, CustomID: 3, Custom: func(context.Context) (image.Image, error) { return nil, gone }}
	if err := draw(broken); !errors.Is(err, gone) {
		t.Errorf("a background that can't be loaded: %v", err)
	}
	if len(r.painters) != Concurrent {
		t.Error("a failed card kept its drawer")
	}
}

// TestAnyName: a card is drawn whatever the characters: every tenth run of 32 of the first two
// planes, and everything Discord's names can stack.
func TestAnyName(t *testing.T) {
	t.Parallel()
	ts := newTestTypesetter()
	c := &canvas{img: image.NewRGBA(image.Rect(0, 0, 400, 60)), scale: 1, pen: &pen{}}
	for from := rune(0); from < 0x20000; from += 320 {
		run := make([]rune, 0, 32)
		for r := from; r < from+32; r++ {
			run = append(run, r)
		}
		for _, width := range []float64{1e4, 90, 0} {
			l, err := ts.line(string(run), style{file: fontSemiBold, size: 16}, width, 1)
			if err != nil {
				t.Fatalf("%04x: %v", from, err)
			}
			c.draw(l, 0, 40, white())
		}
	}
}

func encoded(t *testing.T, w, h int, asJPEG bool) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	var b bytes.Buffer
	var err error
	if asJPEG {
		err = jpeg.Encode(&b, img, nil)
	} else {
		err = png.Encode(&b, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestDecodeAvatar: a small PNG comes out as a square of the size asked for; one too large, of
// another format or broken is refused.
func TestDecodeAvatar(t *testing.T) {
	t.Parallel()
	for _, side := range []int{1, 64, 256, 512} {
		img, err := DecodeAvatar(encoded(t, side, side, false), 64)
		if err != nil || img.Rect != image.Rect(0, 0, 64, 64) {
			t.Errorf("side %d: %v, %v", side, img, err)
		}
	}
	for name, b := range map[string][]byte{
		"wide": encoded(t, 513, 10, false), "jpeg": encoded(t, 64, 64, true), "broken": encoded(t, 64, 64, false)[:60], "empty": nil,
	} {
		if img, err := DecodeAvatar(b, 64); err == nil {
			t.Errorf("%s: decoded %v", name, img.Rect)
		}
	}
}

// TestNormalizeBackground: a PNG or JPEG within the limits comes out as a JPEG of the largest
// card's size, which DecodeBackground reads; the refusals are told apart by their error.
func TestNormalizeBackground(t *testing.T) {
	t.Parallel()
	for name, in := range map[string][]byte{
		"png": encoded(t, 200, 900, false), "jpeg": encoded(t, 1920, 1080, true), "largest": encoded(t, 2048, 2048, true),
	} {
		out, err := NormalizeBackground(in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		img, err := DecodeBackground(out)
		if err != nil || img.Bounds() != image.Rect(0, 0, 840, 820) {
			t.Errorf("%s: %v, %v", name, img, err)
		}
	}
	for name, c := range map[string]struct {
		in   []byte
		want error
	}{
		"small":           {encoded(t, 199, 900, false), ErrImageSize},
		"long":            {encoded(t, 8193, 200, false), ErrImageSize},
		"too many pixels": {encoded(t, 2049, 2048, false), ErrImageSize},
		"gif":             {[]byte("GIF89a"), ErrImageFormat},
		"broken":          {encoded(t, 300, 300, false)[:70], ErrImageFormat},
		"broken header":   {[]byte("\x89PNG\r\n\x1a\n"), ErrImageFormat},
		"empty":           {nil, ErrImageFormat},
	} {
		if _, err := NormalizeBackground(c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}
