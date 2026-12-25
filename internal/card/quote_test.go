package card

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// seen is text in the order it is drawn in.
func seen(text []rune, level []uint8) []int {
	at := make([]int, len(text))
	for i := range at {
		at[i] = i
	}
	visual(at, func(i *int) uint8 { return level[*i] })
	return at
}

// TestLevels: numbers and foreign words in right-to-left text and the other way round, brackets and signs,
// by the order they are seen in. Capitals stand for Hebrew letters.
func TestLevels(t *testing.T) {
	t.Parallel()
	hebrew := func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r - 'A' + 0x5d0
		}
		return r
	}
	for _, c := range []struct{ in, want string }{
		{"plain (text) 12", "plain (text) 12"},
		{"ABC", "CBA"},
		{"x AB 123 y", "x 123 BA y"},
		{"x AB cd 123 y", "x BA cd 123 y"},
		{"x AB (CD) y", "x )DC( BA y"},
		{"x (AB) y", "x (BA) y"},
		{"AB 12 CD", "DC 12 BA"},
		{"AB cd 12 EF", "FE cd 12 BA"},
		{"AB 100%!", "!100% BA"},
		{"AB 8:30.", ".8:30 BA"},
		{"AB (cd) EF", "FE )cd( BA"},
		{"AB cd!", "!cd BA"},
		{"AB cd!\u200e", "cd!\u200e BA"},
		{"AB-24", "24-BA"},
		{"we \u202eevol\u202c this", "we \u202e\u202clove this"},
		{"we \u202eevol this", "we \u202esiht love"},
		{"a \u202dAB\u202c b", "a \u202dAB\u202c b"},
		{"a \u2067b, AB\u2069, c", "a \u2067BA ,b\u2069, c"},
		{"\u2068AB\u2069 cd", "\u2068BA\u2069 cd"},
		{"\u2068ab\u2069 CD", "DC \u2069ab\u2068"},
		{"A\u0301\u0302", "\u0302\u0301A"},
		{"\u2069AB, cd!", "!cd ,BA\u2069"},
		{"ab A\u0301 (\u2067B", "ab \u0301A (\u2067B"},
		{"A \u202ab\u202c(c)", "b\u202c(c)\u202a A"},
		{"a A\tB", "a A\tB"},
	} {
		in := []rune(strings.Map(hebrew, c.in))
		got, shown := "", []rune(c.in)
		for _, i := range seen(in, levels(in, rightToLeft(classes(in)))) {
			got += string(shown[i])
		}
		if got != c.want {
			t.Errorf("%q shows as %q, want %q", c.in, got, c.want)
		}
	}
}

// TestLevelsUnicode: cases of Unicode's BidiCharacterTest 15.0, one or more for every rule: the characters, the
// line's direction (2: by its first letter) and the one found, the levels (x: any) and the order. All 91,707 of
// one paragraph came out right when this was written.
func TestLevelsUnicode(t *testing.T) {
	t.Parallel()
	for _, c := range []string{
		"061C 0020 0031 002D 0032;0;0;1 1 2 1 2;4 3 2 1 0",
		"0627 202B 002A 202C 0020 0031 002D 0032;0;0;1 x 1 x 1 2 2 2;5 6 7 4 2 0",
		"062A 0031 002F 0032;2;1;1 2 2 2;1 2 3 0",
		"0025 0661 0028 0662 0029;2;0;0 2 1 2 1;0 4 3 2 1",
		"0661 002D 0031;0;0;2 0 0;0 1 2",
		"0061 0028 0031 0029;1;1;2 2 2 2;0 1 2 3",
		"0028 0061 0029 0031;1;1;1 2 1 2;3 2 1 0",
		"05D0 0028 0031 0029;0;0;1 1 2 1;3 2 1 0",
		"0061 0028 0062 0029 0331;1;1;2 2 2 2 2;0 1 2 3 4",
		"05D0 0028 05D1 0029 0331;0;0;1 1 1 1 1;4 3 2 1 0",
		"0028 05D0 0029;0;0;0 1 0;0 1 2",
		"0061 0028 0661 0029;0;0;0 0 2 0;0 1 2 3",
		"05D0 0028 05D1;0;0;1 1 1;2 1 0",
		"05D0 202B 05D1 202C 0020 0031 0020 0032;0;0;1 x 1 x 1 2 1 2;7 6 5 4 2 0",
		"0061 0020 2329 0062 002E 0031 3009;1;1;2 2 2 2 2 2 2;0 1 2 3 4 5 6",
		"202A 0661 0028 05D0 0029;2;1;x 4 3 3 3;4 3 2 1",
		"202A 05D0 0028 05D1 202C 202D 0029;2;1;x 3 3 3 x x 2;3 2 1 6",
		"202B 0061 0028 0062 202C 202E 0029;2;0;x 2 2 2 x x 1;6 1 2 3",
		"202D 0028 202C 202A 05D0 0029 05D1;2;1;x 2 x x 3 3 3;1 6 5 4",
		"0061 0028 0062 005B 0063 2068 05D0 2069 0064 005D 0065 0029 0066;0;0;0 0 0 0 0 0 1 0 0 0 0 0 0;0 1 2 3 4 5 6 7 8 9 10 11 12",
		"05D0 2066 202A 2069 05D1;0;0;1 1 x 1 1;4 3 1 0",
		"0661 0009 0028 0662 0029;2;0;2 0 1 2 1;0 1 4 3 2",
	} {
		part := strings.Split(c, ";")
		hexes := strings.Fields(part[0])
		text := make([]rune, 0, len(hexes))
		for _, hex := range hexes {
			r, err := strconv.ParseUint(hex, 16, 32)
			if err != nil {
				t.Fatal(err)
			}
			text = append(text, rune(r))
		}
		rtl := part[1] == "1" || part[1] == "2" && rightToLeft(classes(text))
		level, want := levels(text, rtl), strings.Fields(part[3])
		var order []string
		for _, i := range seen(text, level) {
			if want[i] != "x" {
				order = append(order, strconv.Itoa(i))
				if got := strconv.Itoa(int(level[i])); got != want[i] {
					t.Errorf("%s: level %s at %d", c, got, i)
				}
			}
		}
		if got := strings.Join(order, " "); got != part[4] || rtl != (part[2] == "1") {
			t.Errorf("%s: order %s, right to left %v", c, got, rtl)
		}
	}
}

// TestNameOrder: a name of both directions is drawn in the order it reads.
func TestNameOrder(t *testing.T) {
	t.Parallel()
	ts := newTestTypesetter()
	l, err := ts.line("a \u05d0\u05d1 12", style{file: fontSemiBold, size: 20}, 400, 1)
	if err != nil {
		t.Fatal(err)
	}
	at := make([]int, 0, len(l.clusters))
	for _, c := range l.clusters {
		at = append(at, c.glyphs[0].TextIndex())
	}
	if want := []int{0, 1, 5, 6, 4, 3, 2}; !slices.Equal(at, want) {
		t.Errorf("drawn in the order %v, want %v", at, want)
	}
}

// laid is content set as a quote.
func laid(t *testing.T, ts *typesetter, content string) quoteText {
	t.Helper()
	l, err := ts.quote(quoteOf("Juniper", "juniper.reads", content))
	if err != nil {
		t.Fatalf("%.40q: %v", content, err)
	}
	return l
}

// check fails when l doesn't fit a card.
func (l *quoteText) check(t *testing.T, what string) {
	t.Helper()
	if h := quoteTop + l.height + quoteFoot; h > quoteMaxHeight || len(l.lines) == 0 {
		t.Errorf("%.40q: %d lines, %.0f high", what, len(l.lines), h)
	}
	for i := range l.lines {
		ln := &l.lines[i]
		if ln.text == nil {
			continue
		}
		if w := ln.text.line(ln.part, l.size, Scale, ln.dots).width; w > ln.room(l.size, quoteWidth)*l.size/quotePx+0.01 {
			t.Errorf("%.40q: line %d is %.1f wide", what, i, w)
		}
	}
}

// TestQuoteLayout: a longer text gets smaller, then higher, then cut; few lines are even; words break only
// when longer than a line, and never a letter from its marks.
func TestQuoteLayout(t *testing.T) {
	t.Parallel()
	ts := newTestTypesetter()
	for _, c := range []struct {
		name, in string
		size     float64
		lines    int
		broken   int // lines that start in a word
		dots     bool
	}{
		{"word", "no", 28, 1, 0, false},
		{"short", quoteShort, 28, 2, 0, false},
		{"middle", quoteMid, 20, 5, 0, false},
		{"long", quoteLong, 16, 14, 0, true},
		{"long word", "A" + strings.Repeat("ha", 90) + "!", 20, 6, 5, false},
		{"word longer than a line after another", "so " + strings.Repeat("ha", 20), 28, 3, 1, false},
		{"blank lines", "a\n\n\n\nb", 28, 3, 0, false},
		{"many lines", strings.Repeat("a\n", 100), 16, 14, 0, true},
		{"many blank lines", strings.Repeat("a\n\n", 100), 16, 19, 0, true},
		{"thai", "ว่าจะอ่านแค่ตอนเดียว รู้ตัวอีกทีก็เช้าแล้ว", 28, 2, 0, false},
		{"thai without spaces", strings.Repeat("ว่าจะอ่านแค่ตอนเดียว", 3), 28, 2, 1, false},
		{"a long spoiler", "so ||" + quoteMid + "|| then", 28, 3, 0, false},
	} {
		l := laid(t, ts, c.in)
		l.check(t, c.name)
		if n := len(l.lines); l.size != c.size || n != c.lines || l.broken() != c.broken || l.lines[n-1].dots != c.dots {
			t.Errorf("%s: size %.0f, %d lines, %d broken, dots %v; want %.0f, %d, %d, %v",
				c.name, l.size, n, l.broken(), l.lines[n-1].dots, c.size, c.lines, c.broken, c.dots)
		}
	}
	l := laid(t, ts, quoteShort)
	a, b := l.lines[0].text.width(l.lines[0].part), l.lines[1].text.width(l.lines[1].part)
	if a > 1.4*b || b > 1.4*a {
		t.Errorf("lines of %.0f and %.0f, want them about even", a, b)
	}
	for _, in := range []string{"เเเเเเเเเเ", "e\u0301", "क्षि", "ကြွေး", "👩‍🚀"} {
		for _, at := range laid(t, ts, strings.Repeat(in, 300/len([]rune(in)))).lines {
			if at.part.from > 0 && at.text.clusters[at.part.from].before == breakNever {
				t.Errorf("%q: broken inside a letter", in)
			}
		}
	}
}

// TestQuoteTooWide: a text of one letter wider than the card is refused, not drawn as an ellipsis.
func TestQuoteTooWide(t *testing.T) {
	t.Parallel()
	ts := newTestTypesetter()
	wide := strings.TrimSuffix(strings.Repeat("👩\u200d", 60), "\u200d")
	if _, err := ts.quote(quoteOf("J", "j", wide)); !errors.Is(err, ErrNoText) {
		t.Errorf("alone: %v", err)
	}
	l := laid(t, ts, "so "+wide)
	l.check(t, "after a word")
}

// TestQuotedSide: the bar beside quoted lines is on the side their text begins, one for all of them.
func TestQuotedSide(t *testing.T) {
	t.Parallel()
	ts := newTestTypesetter()
	l := laid(t, ts, "> \u05d0\n> \n> b\nc\n> d")
	got := make([]bool, 0, len(l.lines))
	for _, ln := range l.lines {
		got = append(got, ln.right)
	}
	if want := []bool{true, true, true, false, false}; !slices.Equal(got, want) {
		t.Errorf("right: %v, want %v", got, want)
	}
	if end := l.barEnd(0); end != l.lines[3].y {
		t.Errorf("the first bar ends at %.1f, want %.1f", end, l.lines[3].y)
	}
}

// TestDrawable: a letter, number or sign without a font refuses a text, an ornament or emoji doesn't; a
// text of nothing or spoilers alone is none. No drawer is needed to say so, and Quote says the same.
func TestDrawable(t *testing.T) {
	t.Parallel()
	r := NewRenderer()
	held := []*painter{<-r.painters, <-r.painters}
	cases := []struct {
		name, in string
		want     error
	}{
		{"latin", "hello", nil},
		{"everything", "Größe Łódź Ελλάδα мир نور שלום 桜 한 ไทย नमस्ते မြန် ខ្មែរ 5 ≠ 6 ≤ ∞ € ₹ ½ ① 🦊 ★", nil},
		{"faces", "(╯°□°)╯︵ ┻━┻ ʕ•ᴥ•ʔ ¯_(ツ)_ಠ_ಠ", nil},
		{"tibetan", "hello ཀ", ErrNoFont},
		{"ethiopic", "ሰላም", ErrNoFont},
		{"digit", "\u07c1", ErrNoFont},
		{"banned", "\U0001f44d\u20e0", ErrNoFont},
		{"banned letter", "a\u20e0", ErrNoFont},
		{"crossed out", "5\u20e5", ErrNoFont},
		{"banned under other marks", "a\u0301\u0302\u0303\u20e0", ErrNoFont},
		{"keycap", "5\ufe0f\u20e3", nil},
		{"struck", "no\u0336!\u0336 \U0001f44d\u0336", nil},
		{"not equal", "a =\u0338 b", nil},
		{"in a spoiler", "a ||ཀ||", nil},
		{"new emoji", "wow \U0001faea", nil},
		{"new emoji alone", "\U0001faea", ErrNoText},
		{"private use", "a \ue000", nil},
		{"spoiler alone", "||a||", ErrNoText},
		{"custom emoji", "<:cool:7>", nil},
		{"nothing", " \n\u3164\u200b", ErrNoText},
		{"direction marks", "\u200e\u200f", ErrNoText},
		{"stacked marks", "a" + strings.Repeat("\u0301", 50), nil},
	}
	for _, c := range cases {
		if err := r.Drawable(textOf(c.in)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	for _, p := range held {
		r.painters <- p
	}
	for _, c := range cases {
		if _, err := r.Quote(t.Context(), Theme{}, quoteOf("J", "j", c.in)); !errors.Is(err, c.want) {
			t.Errorf("%s: drawn with %v, want %v", c.name, err, c.want)
		}
	}
	if len(r.painters) != Concurrent {
		t.Error("a refused quote kept its drawer")
	}
}

// drawnQuote is v drawn and decoded.
func drawnQuote(t *testing.T, r *Renderer, th Theme, v *Quote) *image.RGBA {
	t.Helper()
	b, err := r.Quote(t.Context(), th, v)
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

// TestQuoteSpoilers: the picture is the same whatever a spoiler covers, and what is covered isn't in what
// is set, whatever is around it.
func TestQuoteSpoilers(t *testing.T) {
	t.Parallel()
	r := NewRenderer()
	a := drawnQuote(t, r, Theme{}, quoteOf("J", "j", "it was ||the baker|| all along"))
	b := drawnQuote(t, r, Theme{}, quoteOf("J", "j", "it was ||WWW WWWWW|| all along"))
	if !bytes.Equal(a.Pix, b.Pix) {
		t.Error("the picture tells what is covered")
	}
	const secret = "\u10d0\u10d1"
	ts := newTestTypesetter()
	parts := []string{"a", " ", "\n", "**", "*", "_", "~~", "> ", "- ", "[", "](https://x.example)", "https://x.example/", "<:cool:7>", "<@1>", "\u05d0", "\u202e", "||z||"}
	rnd := rand.New(rand.NewPCG(3, 0))
	for range 3000 {
		some := func(n int) string {
			s := ""
			for range rnd.IntN(n) {
				s += parts[rnd.IntN(len(parts))]
			}
			return s
		}
		in := some(8) + "||" + secret + strings.ReplaceAll(some(3), "|", "") + secret + "||" + some(8)
		for _, p := range textOf(in) {
			d, err := ts.paragraph(p, nil)
			if err != nil {
				t.Fatal(err)
			}
			if strings.ContainsAny(string(d.text), secret) {
				t.Fatalf("%q sets %q", in, string(d.text))
			}
		}
	}
}

// TestQuoteMember: the name is cut to the card and gives way to the username when nothing of it shows; the
// username is there whole at any length.
func TestQuoteMember(t *testing.T) {
	t.Parallel()
	r, th := NewRenderer(), Theme{Accent: rgb(0x6d7cff), Background: BackgroundPlain}
	flatBack := base(th.Accent)
	for _, c := range []struct{ name, user string }{
		{strings.Repeat("W", 40), strings.Repeat("m", 32)},
		{"\u3164", strings.Repeat("w", 32)},
		{"J", "j"},
	} {
		img := drawnQuote(t, r, th, quoteOf(c.name, c.user, "no"))
		edge := pixels(cardWidth - quoteSide + 1)
		for y := range img.Rect.Dy() {
			for x := edge; x < img.Rect.Dx(); x++ {
				if img.RGBAAt(x, y) != flatBack {
					t.Fatalf("%.5s @%.5s: drawn at %d, %d, past the edge", c.name, c.user, x, y)
				}
			}
		}
	}
	one := drawnQuote(t, r, th, quoteOf("J", strings.Repeat("m", 31)+"a", "no"))
	other := drawnQuote(t, r, th, quoteOf("J", strings.Repeat("m", 31)+"b", "no"))
	if bytes.Equal(one.Pix, other.Pix) {
		t.Error("usernames that differ at the end look the same")
	}
}

// TestQuoteEmoji: a custom emoji is its picture, and its name without one.
func TestQuoteEmoji(t *testing.T) {
	t.Parallel()
	ts := newTestTypesetter()
	v := quoteOf("J", "j", "a <:cool:7><:gone:8>")
	d, err := ts.paragraph(v.Text[0], v.Emoji)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(d.text); got != "a "+string(object)+":gone:" || d.things[2].picture != v.Emoji[7] {
		t.Errorf("set as %q with %v", got, d.things)
	}
	img := drawnQuote(t, NewRenderer(), Theme{Background: BackgroundPlain}, quoteOf("J", "j", "<:cool:7>"))
	if c := img.RGBAAt(pixels(quoteSide+18), pixels(quoteTop+13)); c.R < 200 || c.B > 120 {
		t.Errorf("%v where the emoji is yellow", c)
	}
}

// TestQuoteContrast: a quote's texts read on every pixel they may stand on, on every built-in background and
// a white uploaded image, at each height those have; a spoiler's bar stands out from all of them. (A
// quote less high is the top of it.)
func TestQuoteContrast(t *testing.T) {
	t.Parallel()
	const scale = 0.5
	px := func(v float64) int { return int(v * scale) }
	snow := paint(300, 300, 1, func(float64, float64) color.RGBA { return rgb(0xffffff) })
	check := func(bg Background, accent color.RGBA, back *image.RGBA, h float64) {
		c := &canvas{img: image.NewRGBA(back.Rect), scale: scale, pen: &pen{}}
		c.paste(back)
		(&brush{canvas: c}).panel(bg, h)
		texts := image.Rect(px(quoteSide), px(quoteTop), px(cardWidth-quoteSide), px(h-quoteBottom))
		var most color.RGBA
		for y := texts.Min.Y; y < texts.Max.Y; y++ {
			for x := texts.Min.X; x < texts.Max.X; x++ {
				if p := c.img.RGBAAt(x, y); luminance(p) > luminance(most) {
					most = p
				}
			}
		}
		if text, grey, bar := contrast(white(), most), contrast(muted(), most), contrast(covering(), most); text < 4.5 || grey < 4.5 || bar < 1.2 {
			t.Errorf("accent %v on %s, %.0f high: text %.2f, grey %.2f, bar %.2f on %v", accent, bg, h, text, grey, bar, most)
		}
	}
	for _, h := range []float64{rankHeight, badgedHeight, quoteMaxHeight} {
		check(BackgroundCustom, color.RGBA{}, custom(snow, px(cardWidth), px(h)), h)
		for _, accent := range []color.RGBA{rgb(0xffffff), rgb(0), rgb(0xffe600), rgb(0x00ff00), rgb(0x0000ff), rgb(0x6d7cff), rgb(0xff5a67), rgb(0x14b8a6)} {
			for _, bg := range allBuiltins() {
				check(bg, accent, builtin(bg, accent, px(cardWidth), px(h), scale), h)
			}
		}
	}
}

// hostile are parts that make the longest messages of the worst kinds.
func hostile() []string {
	return []string{
		"a ", "W", "i", "@", "(", "a\u0301\u0302\u0303\u0304", "\u0301", "👩‍🚀", "漢字かな", "الكتاب ", "ﷺ", "﷽", "𝓞", "한", "नमस्ते ", "ကြွေး",
		"<:cool:7>", "x||a|| ", "~~a~~ ", "a\n", "a\n\n", "> a\n", "> \u05d0 1 (a\n", "\u2068", "\u202ea", "\u2068\u05d0\u2069(", " ", "\u3164", "a" + strings.Repeat(" ", 99), "W\u200e", "ཀ",
	}
}

// longest is a message of part over and over, as long as Discord lets one be.
func longest(part string) string { return strings.Repeat(part, 4000/len([]rune(part))) }

// TestQuoteHostile: whatever fills 4,000 characters, the card has its bounds and is there soon.
func TestQuoteHostile(t *testing.T) {
	t.Parallel()
	r := NewRenderer()
	for _, part := range hostile() {
		v := quoteOf("Juniper", "juniper.reads", longest(part))
		start := time.Now()
		b, err := r.Quote(t.Context(), Theme{}, v)
		if d := time.Since(start); d > time.Minute { // under 0.1 s (BenchmarkQuote), but not on a busy machine with the race detector
			t.Errorf("%q over and over: %v", part, d)
		}
		if errors.Is(err, ErrNoText) || errors.Is(err, ErrNoFont) {
			continue
		}
		if err != nil {
			t.Fatalf("%q: %v", part, err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil || cfg.Width != pixels(cardWidth) || cfg.Height > pixels(quoteMaxHeight) || len(b) > 1<<20 {
			t.Errorf("%q: %d×%d, %d KiB, %v", part, cfg.Width, cfg.Height, len(b)>>10, err)
		}
		l := laid(t, newTypesetter(r.fonts), longest(part))
		l.check(t, part)
	}
}

// FuzzQuote: any message is drawn within the bounds or refused.
func FuzzQuote(f *testing.F) {
	for _, s := range quoteSamples() {
		f.Add(s.content)
	}
	fonts := newFontSet()
	f.Fuzz(func(t *testing.T, content string) {
		ts := newTypesetter(fonts)
		if len(content) > 4000 || ts.drawable(textOf(content)) != nil {
			return
		}
		l, err := ts.quote(quoteOf("J", "j", content))
		if errors.Is(err, ErrNoText) {
			return // one letter wider than the card
		}
		if err != nil {
			t.Fatal(err)
		}
		l.check(t, content)
	})
}

func BenchmarkQuote(b *testing.B) {
	r := NewRenderer()
	th := Theme{Accent: rgb(0x6d7cff), Background: BackgroundGlow}
	run := func(name, content string) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				v := quoteOf("Juniper", "juniper.reads", content)
				if err := r.Drawable(v.Text); err != nil {
					b.Skip(err)
				}
				if _, err := r.Quote(b.Context(), th, v); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	run("short", quoteShort)
	run("long", quoteLong)
	for _, part := range hostile() {
		run("4000 "+part, longest(part))
	}
}
