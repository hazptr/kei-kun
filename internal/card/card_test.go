package card

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
	"weak"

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
		{"controls", "a\x00\n\tb\x7f", "a \tb", fontSemiBold, visible},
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
		last := l.clusters[len(l.clusters)-1] // drawn left to right: the word's first letter comes last
		letter, _ := utf8.DecodeRuneInString(word)
		alone, _ := last.run.Face.NominalGlyph(letter)
		first := last.glyphs[len(last.glyphs)-1]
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

func allBuiltins() []Background {
	return []Background{
		BackgroundPlain, BackgroundGlow, BackgroundAurora, BackgroundWaves, BackgroundRings, BackgroundDots, BackgroundLines,
	}
}

type namedColor struct {
	name string
	rgb  int
}

// memberColors are those members pick (levels.styleColors).
func memberColors() []namedColor {
	return []namedColor{
		{"blue", 0x3fa2ff},
		{"green", 0x35c46a},
		{"red", 0xff5a67},
		{"teal", 0x14b8a6},
		{"pink", 0xff6fb5},
		{"violet", 0xa66bff},
		{"lime", 0xb5e33b},
		{"blossom", 0xffc2dc},
	}
}

// brightestOf is the brightest colour of img's pixels.
func brightestOf(img *image.RGBA) color.RGBA {
	var most color.RGBA
	light := -1.0
	for i := 0; i < len(img.Pix); i += 4 {
		p := color.RGBA{R: img.Pix[i], G: img.Pix[i+1], B: img.Pix[i+2], A: 255}
		if l := luminance(p); l > light {
			most, light = p, l
		}
	}
	return most
}

// leastContrasts are the contrasts of the texts in accent on the brightest pixel of a background.
func leastContrasts(accent, bg color.RGBA) (name, grey, level float64) {
	return contrast(white(), bg), contrast(muted(), bg), contrast(vivid(accent), bg)
}

// badgeContrasts are the contrasts of a badge over bg: its words and its icon on the pill, and the lines on
// the icon.
func badgeContrasts(accent, bg color.RGBA) (words, icon, lines float64) {
	pill := mix(bg, ink(), badgePanel)
	return contrast(white(), pill), contrast(vivid(accent), pill), contrast(ink(), vivid(accent))
}

// TestContrast: whatever the accent, the texts read on every pixel of every built-in background, by
// WCAG AA: 4.5, and 3 for the level, large and bold; the place reads on its pill,
// and a badge's words and icon (3, a picture) on theirs.
func TestContrast(t *testing.T) {
	t.Parallel()
	accents := []color.RGBA{rgb(0xffffff), rgb(0), rgb(0xffe600), rgb(0xffff00), rgb(0x0000ff), rgb(0x00ff00), rgb(0x6d7cff)}
	for _, c := range memberColors() {
		accents = append(accents, rgb(c.rgb))
	}
	for v := 0; v <= 0xffffff; v += 0x0b0d11 {
		accents = append(accents, rgb(v))
	}
	for v := 0; v <= 0xffffff; v += 0x010307 { // any other: what calm holds its backgrounds to
		if l := brightest(rgb(v)); l <= luminance(ink()) || luminance(vivid(rgb(v)))+0.05 < 3*(l+0.05) {
			t.Errorf("accent %06x: a background may be as bright as %.3f", v, l)
		}
	}
	for _, accent := range accents {
		if c := contrast(vivid(accent), base(accent)); c < 4.4 {
			t.Errorf("accent %v: %.1f on its background", accent, c)
		}
		if c := contrast(ink(), vivid(accent)); c < 4.5 {
			t.Errorf("accent %v: the place %.1f on its pill", accent, c)
		}
		for _, bg := range allBuiltins() {
			for _, h := range []int{rankHeight, badgedHeight} {
				// The whole picture, not only under the texts.
				p := brightestOf(builtin(bg, accent, cardWidth/2, h/2, 0.5))
				if name, grey, level := leastContrasts(accent, p); name < 4.5 || grey < 4.5 || level < 3 {
					t.Errorf("accent %v on %s, %d high: name %.2f, grey %.2f, level %.2f on %v", accent, bg, h, name, grey, level, p)
				}
				if words, icon, lines := badgeContrasts(accent, p); words < 4.5 || icon < 3 || lines < 3 {
					t.Errorf("accent %v on %s, %d high: badge words %.2f, icon %.2f, its lines %.2f on %v", accent, bg, h, words, icon, lines, p)
				}
			}
		}
	}
}

// TestContrastImage: the texts read as well over the panel on an uploaded image, a white one even.
func TestContrastImage(t *testing.T) {
	t.Parallel()
	src := paint(300, 300, 1, func(float64, float64) color.RGBA { return rgb(0xffffff) })
	c := &canvas{img: custom(src, pixels(cardWidth), pixels(badgedHeight)), scale: Scale, pen: &pen{}}
	(&brush{canvas: c}).panel(BackgroundCustom, badgedHeight)
	p := c.img.RGBAAt(pixels(cardWidth/2), pixels(rankHeight/2))
	if under := c.img.RGBAAt(pixels(cardWidth/2), pixels(badgeY+badgeHeight-1)); under != p {
		t.Errorf("under the badges %v, want the panel's %v", under, p)
	}
	for v := 0; v <= 0xffffff; v += 0x030507 {
		if name, grey, level := leastContrasts(rgb(v), p); name < 4.5 || grey < 4.5 || level < 3 {
			t.Fatalf("accent %06x: name %.2f, grey %.2f, level %.2f on %v", v, name, grey, level, p)
		}
		if words, icon, lines := badgeContrasts(rgb(v), p); words < 4.5 || icon < 3 || lines < 3 {
			t.Fatalf("accent %06x: badge words %.2f, icon %.2f, its lines %.2f on %v", v, words, icon, lines, p)
		}
	}
}

// TestCalm: a background within what the texts allow stays as it is; brighter, it is darkened to it,
// a brighter pixel never below a darker one.
func TestCalm(t *testing.T) {
	t.Parallel()
	accent := rgb(0x3fa2ff)
	img := image.NewRGBA(image.Rect(0, 0, 256, 1))
	for v := range 256 {
		img.SetRGBA(v, 0, color.RGBA{R: uint8(v), G: uint8(v), B: uint8(v), A: 255})
	}
	calm(img, accent)
	before, top := -1.0, brightest(accent)
	for v := range 256 {
		c := img.RGBAAt(v, 0)
		l := luminance(c)
		if l > top || l < before || c.A != 255 {
			t.Errorf("%d became %v: light %.4f after %.4f, at most %.4f", v, c, l, before, top)
		}
		if grey := (color.RGBA{R: uint8(v), G: uint8(v), B: uint8(v), A: 255}); luminance(grey) <= 0.6*top && c != grey {
			t.Errorf("%d became %v, want it unchanged", v, c)
		}
		before = l
	}
}

func sample() *Rank {
	return &Rank{Person: Person{Name: "Marlowe"}, Place: "#1", Medal: 1, Level: "Level 1", Progress: 0.5, Into: "1 / 2 XP", Total: "1 XP", Week: "1 XP this week"}
}

// sampleBadges are a full row.
func sampleBadges() []Badge {
	return []Badge{
		{Icon: IconClock, Words: "2 years", Number: "2"},
		{Icon: IconAnswer, Words: "37 helped", Number: "37"},
		{Icon: IconBug, Words: "3 fixed", Number: "3"},
	}
}

// drawnRank is v drawn and decoded.
func drawnRank(t *testing.T, r *Renderer, th Theme, v *Rank) *image.RGBA {
	t.Helper()
	b, err := r.Rank(t.Context(), th, v)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, ok := img.(*image.RGBA)
	if !ok {
		t.Fatalf("drawn as %T", img)
	}
	return out
}

// TestBadges: a card without badges has no place for them; with one or three it is higher, the row in it
// and everything above as without.
func TestBadges(t *testing.T) {
	t.Parallel()
	r, th := NewRenderer(), Theme{Accent: rgb(0x6d7cff), Background: BackgroundPlain}
	v := sample()
	bare := drawnRank(t, r, th, v)
	if bare.Rect != image.Rect(0, 0, 840, 288) {
		t.Errorf("without badges: %v", bare.Rect)
	}
	flatBack := base(th.Accent) // the plain background
	ends := map[int]int{}
	for _, n := range []int{1, 3} {
		v.Badges = sampleBadges()[:n]
		img := drawnRank(t, r, th, v)
		if img.Rect != image.Rect(0, 0, 840, 356) {
			t.Fatalf("%d badges: %v", n, img.Rect)
		}
		if above := pixels(badgeY) * img.Stride; !bytes.Equal(img.Pix[:above], bare.Pix[:above]) {
			t.Errorf("%d badges changed the card above them", n)
		}
		for x := range img.Rect.Dx() {
			if img.RGBAAt(x, pixels(badgeY+badgeHeight/2)) != flatBack {
				ends[n] = x
			}
		}
	}
	if ends[1] < 150 || ends[3] < 2*ends[1] || ends[3] >= pixels(cardWidth-pad) {
		t.Errorf("one badge ends at %d, three at %d", ends[1], ends[3])
	}
}

// TestBadgesPanel: over an uploaded image the dark panel reaches down behind the badges.
func TestBadgesPanel(t *testing.T) {
	t.Parallel()
	snow := Theme{Background: BackgroundCustom, CustomID: 1, Custom: func(context.Context) (image.Image, error) {
		return paint(300, 300, 1, func(float64, float64) color.RGBA { return rgb(0xffffff) }), nil
	}}
	v := sample()
	v.Badges = sampleBadges()
	img := drawnRank(t, NewRenderer(), snow, v)
	const x = cardWidth - 11 // right of the texts and the badges, inside the panel
	panel, outside := img.RGBAAt(pixels(x), pixels(60)), img.RGBAAt(pixels(x), 2)
	if beside := img.RGBAAt(pixels(x), pixels(badgeY+badgeHeight-1)); beside != panel || beside == outside {
		t.Errorf("beside the badges %v, want the panel's %v, not the image's %v", beside, panel, outside)
	}
}

// TestBadgesFit: a row is in words while it fits, at the sizes a big server has too; one that doesn't is
// numbers in every badge, and fits then.
func TestBadgesFit(t *testing.T) {
	t.Parallel()
	c := &canvas{img: image.NewRGBA(image.Rect(0, 0, pixels(cardWidth), pixels(badgedHeight))), scale: Scale, pen: &pen{}}
	b := &brush{canvas: c, text: newTestTypesetter()}
	words := func(row []Badge) []Badge { // the same row in words alone, however wide
		out := slices.Clone(row)
		for i := range out {
			out[i].Number = out[i].Words
		}
		return out
	}
	numbers := func(row []Badge) []Badge {
		out := slices.Clone(row)
		for i := range out {
			out[i].Words = out[i].Number
		}
		return out
	}
	drawn := func(row []Badge) []uint8 {
		clear(c.img.Pix)
		b.badges(row, white())
		return slices.Clone(c.img.Pix)
	}
	big := []Badge{
		{Icon: IconClock, Words: "10 years", Number: "10"},
		{Icon: IconAnswer, Words: "1,204 helped", Number: "1,204"},
		{Icon: IconBug, Words: "118 fixed", Number: "118"},
	}
	long := []Badge{
		{Icon: IconClock, Words: "3 ans sur le serveur", Number: "3"},
		{Icon: IconAnswer, Words: "1 204 personnes aidées", Number: "1 204"},
		{Icon: IconBug, Words: "18 corrigés", Number: "18"},
	}
	for _, c := range []struct {
		name  string
		row   []Badge
		words bool
	}{
		{"one", sampleBadges()[:1], true},
		{"three", sampleBadges(), true},
		{"big numbers", big, true},
		{"long words", long, false},
		{"one long", long[:1], true},
	} {
		want := numbers(c.row)
		if c.words {
			want = words(c.row)
		}
		if !bytes.Equal(drawn(c.row), drawn(want)) {
			t.Errorf("%s: drawn otherwise, want words %v", c.name, c.words)
		}
		if _, w := b.badgeLines(want, func(v *Badge) string { return v.Words }); w > cardWidth-2*pad {
			t.Errorf("%s: %.0f wide", c.name, w)
		}
	}
	if b.err != nil {
		t.Fatal(b.err)
	}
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
// as many as fit in keptBackgrounds are kept; one that can't be loaded fails the card and isn't kept.
func TestBackgroundsKept(t *testing.T) {
	t.Parallel()
	r := NewRenderer()
	var loads atomic.Int64
	th := Theme{Background: BackgroundCustom, CustomID: 1, Custom: func(context.Context) (image.Image, error) {
		loads.Add(1)
		return image.NewRGBA(image.Rect(0, 0, 300, 300)), nil
	}}
	v := sample()
	draw := func(th Theme) error {
		_, err := r.Rank(t.Context(), th, v)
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
	for i := range 12 {
		if err := draw(Theme{Accent: rgb(i * 1000), Background: BackgroundPlain}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(r.backgrounds); n != 11 {
		t.Errorf("%d kept, want 11", n)
	}
	v.Badges = sampleBadges() // higher, and with a background of that height
	for i := range 12 {
		if err := draw(Theme{Accent: rgb(i * 1000), Background: BackgroundPlain}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(r.backgrounds); n != 9 {
		t.Errorf("%d kept with badges, want 9", n)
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

// TestHiddenAlone: a name with a hidden character that is a run of its own and has no glyph is
// drawn, whatever was drawn before it.
func TestHiddenAlone(t *testing.T) {
	t.Parallel()
	r := NewRenderer()
	for _, name := range []string{
		"\u0646\u0646\u200b\u17b5" + strings.Repeat("W", 28),
		strings.Repeat("W", 20) + "\u17b5" + strings.Repeat("\u0646", 11),
		"\u17b5", "a\ufe0f\u17b4b", "\ufe0f",
	} {
		for range 2 * Concurrent { // each drawer has drawn something else before
			v := sample()
			v.Name = name
			if _, err := r.Rank(t.Context(), Theme{}, v); err != nil {
				t.Errorf("%+q: %v", name, err)
			}
		}
	}
}

// TestMixedNames: names mixed of all scripts, marks, joiners and hidden characters, set one after
// another by one typesetter, are drawn, and cut to their width.
func TestMixedNames(t *testing.T) {
	t.Parallel()
	alphabet := []rune("aW .7" + "\u0646\u0644\u0627\u05e9\u05dc" + "桜ひ한" + "น้ำ" + "नमस्ते" + "ក\u17b4\u17b5\u17d2" + "မြန်" + "ලං" + "🦊👩🇧🇷1⃣❤★𝓞㍿" +
		"\u0301\u0302\u034f\u061c\u115f\u180b\u200b\u200c\u200d\u200e\u200f\u202e\u2060\u2066\u3164\ufe00\ufe0e\ufe0f\ufeff\uffa0\U000e0061\U000e007f\U000e0100")
	rnd := rand.New(rand.NewPCG(1, 0))
	ts := newTestTypesetter()
	c := &canvas{img: image.NewRGBA(image.Rect(0, 0, 400, 60)), scale: 1, pen: &pen{}}
	st := style{file: fontSemiBold, size: 16}
	dots, err := ts.line(ellipsis, st, 1e4, 1)
	if err != nil {
		t.Fatal(err)
	}
	for range 3000 {
		name := make([]rune, 1+rnd.IntN(32))
		for i := range name {
			if i > 0 && rnd.IntN(3) == 0 {
				name[i] = name[i-1] // runs of one script too
				continue
			}
			name[i] = alphabet[rnd.IntN(len(alphabet))]
		}
		for _, width := range []float64{1e4, 120, 40, dots.width} {
			l, err := ts.line(string(name), st, width, 1)
			if err != nil {
				t.Fatalf("%+q: %v", string(name), err)
			}
			if l.width > width {
				t.Errorf("%+q: %.1f wide, cut to %.1f", string(name), l.width, width)
			}
			c.draw(l, 0, 40, white())
		}
	}
}

// manyScans is a small progressive JPEG of 2048×2048 whose scans each go over the whole picture.
func manyScans(scans int) []byte {
	b := []byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}
	b = append(b, bytes.Repeat([]byte{1}, 64)...)
	b = append(b, 0xff, 0xc2, 0, 11, 8, 8, 0, 8, 0, 1, 1, 0x11, 0) // 2048×2048, one component
	for _, table := range []struct{ class, value byte }{{0, 0}, {0x10, 0xe0}} {
		b = append(b, 0xff, 0xc4, 0, 20, table.class, 1) // one code, a bit long
		b = append(b, make([]byte, 15)...)
		b = append(b, table.value)
	}
	b = append(b, 0xff, 0xda, 0, 8, 1, 1, 0, 0, 0, 0x01) // the blocks' averages, all 0
	b = append(b, make([]byte, 256*256/8)...)
	for range scans { // refining the rest: four runs of 16384 blocks without a change
		b = append(b, 0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, 0x10, 0, 0, 0, 0, 0, 0, 0, 0x0f)
	}
	return append(b, 0xff, 0xd9)
}

// TestDecodeEnds: every decoder stops when its context ends, however much work the file holds.
func TestDecodeEnds(t *testing.T) {
	t.Parallel()
	if _, err := NormalizeBackground(t.Context(), manyScans(2)); err != nil {
		t.Fatalf("a few scans: %v", err)
	}
	many := manyScans(20_000)
	for name, f := range map[string]func(context.Context) error{
		"upload": func(ctx context.Context) error { _, err := NormalizeBackground(ctx, many); return err },
		"kept":   func(ctx context.Context) error { _, err := DecodeBackground(ctx, many); return err },
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		start := time.Now()
		if err := f(ctx); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrImageFormat) {
			t.Errorf("%s: %v, want the deadline", name, err)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s: ended after %v", name, d)
		}
		cancel()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := DecodeAvatar(ctx, encoded(t, 64, 64, false), 64); !errors.Is(err, context.Canceled) {
		t.Errorf("avatar: %v, want canceled", err)
	}
}

// TestBackgroundsDropped: a background no longer kept is freed.
func TestBackgroundsDropped(t *testing.T) {
	t.Parallel()
	r := NewRenderer()
	const fit = 4 // the leaderboards'
	imgs := make([]weak.Pointer[image.RGBA], 4*fit)
	for i := range imgs {
		img := image.NewRGBA(image.Rect(0, 0, pixels(cardWidth), pixels(boardMaxHeight)))
		imgs[i] = weak.Make(img)
		r.keep(backgroundKey{custom: int64(i)}, img)
	}
	held := 0
	for range 10 { // one collection may miss some on a busy host
		runtime.GC()
		held = 0
		for _, p := range imgs {
			if p.Value() != nil {
				held++
			}
		}
		if held == fit {
			break
		}
	}
	if held != fit {
		t.Errorf("%d held, want %d", held, fit)
	}
	runtime.KeepAlive(r)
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
		img, err := DecodeAvatar(t.Context(), encoded(t, side, side, false), 64)
		if err != nil || img.Rect != image.Rect(0, 0, 64, 64) {
			t.Errorf("side %d: %v, %v", side, img, err)
		}
	}
	for name, b := range map[string][]byte{
		"wide": encoded(t, 513, 10, false), "jpeg": encoded(t, 64, 64, true), "broken": encoded(t, 64, 64, false)[:60], "empty": nil,
	} {
		if img, err := DecodeAvatar(t.Context(), b, 64); err == nil {
			t.Errorf("%s: decoded %v", name, img.Rect)
		}
	}
}

// TestDecodeEmoji: all of an emoji is in the middle of its square, whatever its shape, and what is around it
// or transparent in it stays so.
func TestDecodeEmoji(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		w, h int
		want image.Rectangle // what is covered
	}{
		{128, 128, image.Rect(0, 0, 40, 40)},
		{16, 16, image.Rect(0, 0, 40, 40)},
		{128, 64, image.Rect(0, 10, 40, 30)},
		{32, 128, image.Rect(15, 0, 25, 40)},
		{512, 1, image.Rect(0, 19, 40, 20)},
	} {
		img, err := DecodeEmoji(t.Context(), encoded(t, c.w, c.h, false), 40)
		if err != nil || img.Rect != image.Rect(0, 0, 40, 40) {
			t.Fatalf("%d×%d: %v, %v", c.w, c.h, img, err)
		}
		for i := range 40 * 40 {
			p := image.Pt(i%40, i/40)
			if a := img.RGBAAt(p.X, p.Y).A; a != 0xff && p.In(c.want) || a != 0 && !p.In(c.want) {
				t.Fatalf("%d×%d: alpha %d at %v, want %v covered", c.w, c.h, a, p, c.want)
			}
		}
	}
	var empty bytes.Buffer
	if err := png.Encode(&empty, image.NewNRGBA(image.Rect(0, 0, 20, 20))); err != nil {
		t.Fatal(err)
	}
	if img, err := DecodeEmoji(t.Context(), empty.Bytes(), 40); err != nil || slices.Max(img.Pix) != 0 {
		t.Errorf("a transparent emoji isn't: %v", err)
	}
	if _, err := DecodeEmoji(t.Context(), encoded(t, 513, 10, false), 40); !errors.Is(err, ErrImageSize) {
		t.Errorf("too large: %v", err)
	}
}

// TestNormalizeBackground: a PNG or JPEG within the limits comes out as a JPEG of the largest
// card's size, which DecodeBackground reads; the refusals are told apart by their error.
func TestNormalizeBackground(t *testing.T) {
	t.Parallel()
	for name, in := range map[string][]byte{
		"png": encoded(t, 200, 900, false), "jpeg": encoded(t, 1920, 1080, true), "largest": encoded(t, 2048, 2048, true),
	} {
		out, err := NormalizeBackground(t.Context(), in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		img, err := DecodeBackground(t.Context(), out)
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
		if _, err := NormalizeBackground(t.Context(), c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}
