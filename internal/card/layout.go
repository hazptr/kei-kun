package card

import (
	"context"
	"image/color"
	"strings"
	"unicode"

	"github.com/hazptr/kei-kun/internal/msgtext"
)

// Rank is a member's rank card. Texts are drawn as given.
type Rank struct {
	Person
	Place string // "#12", "" when not ranked
	// Medal is 1 to 3 for the first three places, 0 for the others.
	Medal int
	Level string // "Level 45"
	// Progress is how far through the level the member is, 0 to 1, and Into the same in words.
	Progress float64
	Into     string
	Total    string // "1,234,567 XP"
	Week     string // "1,240 XP this week", "" for none
	// Role is the member's reward role, "" for none, and RoleColor its colour (0xRRGGBB, 0 for
	// none).
	Role      string
	RoleColor int
	// Badges are the row under it, at most three; without any the card has none and is lower.
	Badges []Badge
}

// Row is one member on the leaderboard.
type Row struct {
	Person
	Place    string
	Medal    int
	Level    string
	XP       string
	Progress float64
	// Self marks the row of the member who asked.
	Self bool
}

// Board is a leaderboard page of 1 to MaxRows rows.
type Board struct {
	Title string
	// LevelHead and XPHead name the two columns of numbers.
	LevelHead, XPHead string
	Rows              []Row
}

// MaxRows is the most rows a page has.
const MaxRows = 10

// The cards' measures, in card units.
const (
	pad = 16

	rankHeight     = 144
	badgedHeight   = 178 // with badges
	rankAvatar     = 88  // its picture's diameter
	rankAvatarX    = pad + 4 + rankAvatar/2
	boardAvatar    = 24
	medalAvatar    = 32
	boardHead      = 34
	rowHeight      = 34
	medalHeight    = 44
	boardFoot      = 6
	rowInset       = 10 // a row's panel from the card's sides
	rowGap         = 4  // between two rows, inside their height
	boardMaxHeight = boardHead + 3*medalHeight + (MaxRows-3)*rowHeight + boardFoot
)

// AvatarPx is the side in pixels of the avatars drawn on a rank card, and BoardAvatarPx on a
// leaderboard.
const (
	AvatarPx      = rankAvatar * Scale
	BoardAvatarPx = medalAvatar * Scale
)

// brush draws a card's parts. The first error (a font that can't be read) stays in err: what is
// drawn after it is lost with the card.
type brush struct {
	*canvas
	text *typesetter
	err  error
}

func (b *brush) fail(err error) {
	if b.err == nil {
		b.err = err
	}
}

func white() color.RGBA { return rgb(0xf4f5f8) }

// muted is the secondary text's grey, 7:1 on the plain background.
func muted() color.RGBA { return rgb(0xb4b8c5) }

// medals are gold, silver and bronze.
func medal(n int) color.RGBA {
	return [...]color.RGBA{rgb(0xf7c948), rgb(0xcfd6e4), rgb(0xe59a62)}[n-1]
}

// align is where a text sits at its x.
type align int

const (
	left align = iota
	right
	center
)

// set sets s in st, cut to maxWidth.
func (b *brush) set(s string, st style, maxWidth float64) line {
	l, err := b.text.line(s, st, maxWidth, b.scale)
	if err != nil {
		b.fail(err)
	}
	return l
}

// put sets s in st and draws it at x, y (the baseline), returning its width.
func (b *brush) put(s string, st style, a align, x, y, maxWidth float64, col color.RGBA) float64 {
	l := b.set(s, st, maxWidth)
	switch a {
	case right:
		x -= l.width
	case center:
		x -= l.width / 2
	case left:
	}
	b.draw(l, x, y, col)
	return l.width
}

// name is the text p goes by on a card: their name, or their username when the name would show
// nothing.
func (b *brush) name(p *Person) string {
	d, err := b.text.resolve(p.Name, fontSemiBold)
	if err != nil {
		b.fail(err)
	}
	if d.visible {
		return p.Name
	}
	return p.Username
}

// avatar draws p's avatar in a circle of diameter d, or the first letter of name on a colour of
// their own.
func (b *brush) avatar(p *Person, name string, cx, cy, d float64) {
	if p.Avatar != nil {
		b.picture(cx, cy, d/2, p.Avatar)
		return
	}
	hue := float64(p.Seed * 0x9e3779b97f4a7c15 >> 40 % 360)
	bg := fromHSL(hue, 0.5, 0.42)
	b.round(cx-d/2, cy-d/2, d, d, d/2, flat(bg))
	st := style{file: fontDisplay, size: d * 0.46}
	b.put(b.initial(name), st, center, cx, cy+st.size*0.36, d, white())
}

// initial is the first letter or digit of name in capitals, else its first character.
func (b *brush) initial(name string) string {
	first := ""
	rs := []rune(name)
	b.text.clusters.Init(rs)
	for it := b.text.clusters.GraphemeIterator(); it.Next(); {
		g := it.Grapheme().Text
		if unicode.In(g[0], unicode.L, unicode.N) {
			return strings.ToUpper(string(g))
		}
		if first == "" && !msgtext.Blank(g[0]) {
			first = string(g)
		}
	}
	return first
}

// bar draws a progress bar, its filled part from accent to its neighbour.
func (b *brush) bar(x, y, w, h, progress float64, from, to color.RGBA) {
	b.round(x, y, w, h, h/2, flat(alpha(rgb(0xffffff), 0.14)))
	if progress <= 0 {
		return
	}
	fill := max(w*min(progress, 1), h) // never less than a dot
	b.round(x, y, fill, h, h/2, ramp{x0: int(x * b.scale), x1: int((x + w) * b.scale), from: from, to: to})
}

// Rank draws a rank card.
func (r *Renderer) Rank(ctx context.Context, t Theme, v *Rank) ([]byte, error) {
	h := float64(rankHeight)
	if len(v.Badges) > 0 {
		h = badgedHeight
	}
	return r.render(ctx, h, &t, func(b *brush) { b.rank(&t, v, h) })
}

// rank draws a rank card of h units; badges only add to its height, below the rest.
func (b *brush) rank(t *Theme, v *Rank, h float64) {
	accent := vivid(t.Accent)
	b.panel(t.Background, h)
	name := b.name(&v.Person)
	const cx, cy = rankAvatarX, rankHeight / 2
	edge := accent
	if v.Medal > 0 {
		edge = medal(v.Medal)
	}
	b.avatar(&v.Person, name, cx, cy, rankAvatar)
	b.ring(cx, cy, rankAvatar/2+4, 2.5, flat(edge))
	b.place(v.Place, cx, cy+rankAvatar/2, edge)
	const x, x1 = cx + rankAvatar/2 + 20, float64(cardWidth - pad - 2)
	b.rankText(v, name, accent, x, x1)
	b.bar(x, 96, x1-x, 11, v.Progress, accent, beside(t.Accent))
	if len(v.Badges) > 0 {
		b.badges(v.Badges, accent)
	}
}

// panel darkens the middle of a rank card of h units over the operator's image.
func (b *brush) panel(bg Background, h float64) {
	if bg == BackgroundCustom {
		b.round(6, 6, cardWidth-12, h-12, 10, flat(alpha(ink(), panelOf(bg))))
	}
}

// rankText draws the lines right of the avatar.
func (b *brush) rankText(v *Rank, name string, accent color.RGBA, x, x1 float64) {
	y := 47.0
	if v.Role != "" {
		y = 36
	}
	b.fit(name, x, y, x1-x)
	if v.Role != "" {
		dot := muted()
		if v.RoleColor != 0 {
			dot = legible(rgb(v.RoleColor), ink(), 3)
		}
		b.round(x, y+10.5, 8, 8, 4, flat(dot))
		b.put(v.Role, style{file: fontMedium, size: 13}, left, x+13, y+19, x1-x-13, muted())
	}
	small := style{file: fontMedium, size: 12.5}
	w := b.put(v.Level, style{file: fontDisplay, size: 21}, left, x, 87, x1-x, accent)
	b.put(v.Into, style{file: fontSemiBold, size: 13, tabular: true}, right, x1, 87, x1-x-w-8, white())
	w = b.put(v.Total, small, left, x, 125, x1-x, muted())
	b.put(v.Week, small, right, x1, 125, x1-x-w-8, muted())
}

// fit draws a name at the largest of three sizes it fits in, cut at the smallest.
func (b *brush) fit(name string, x, y, maxWidth float64) {
	st := style{file: fontSemiBold}
	for _, st.size = range []float64{22, 19, 16.5} {
		if l := b.set(name, st, 1e4); l.width <= maxWidth {
			b.draw(l, x, y, white())
			return
		}
	}
	b.put(name, st, left, x, y, maxWidth, white())
}

// place draws s in a pill centred on cx, cy.
func (b *brush) place(s string, cx, cy float64, col color.RGBA) {
	if s == "" {
		return
	}
	l := b.set(s, style{file: fontDisplay, size: 14.5}, 110)
	const h = 23
	w := max(l.width+18, 34)
	b.round(cx-w/2-3, cy-h/2-3, w+6, h+6, h, flat(ink()))
	b.round(cx-w/2, cy-h/2, w, h, h, flat(col))
	b.draw(l, cx-l.width/2, cy+5.2, ink())
}

// Board draws a leaderboard page.
func (r *Renderer) Board(ctx context.Context, t Theme, v *Board) ([]byte, error) {
	h := float64(boardHead + boardFoot)
	for i := range v.Rows {
		h += rowSize(&v.Rows[i])
	}
	return r.render(ctx, h, &t, func(b *brush) { b.board(&t, v) })
}

func rowSize(r *Row) float64 {
	if r.Medal > 0 {
		return medalHeight
	}
	return rowHeight
}

func (b *brush) board(t *Theme, v *Board) {
	cols := b.columns(v)
	head, headCol := style{file: fontMedium, size: 12}, muted()
	if t.Background == BackgroundCustom { // no panel under it
		headCol = white()
	}
	b.put(v.XPHead, head, right, cols.end, 24, 90, headCol)
	w := b.put(v.LevelHead, head, right, cols.level, 24, 90, headCol)
	b.put(v.Title, style{file: fontDisplay, size: 17}, left, pad, 24.5, cols.level-w-pad-12, white())
	y := float64(boardHead)
	for i := range v.Rows {
		b.row(t, &v.Rows[i], y, cols)
		y += rowSize(&v.Rows[i])
	}
}

// columns are where a page's texts sit: the middle of the places, the middle of the avatars, the
// left end of the names, the right ends of the levels and the XP.
type columns struct{ place, avatar, name, level, end float64 }

// xpStyle and levelStyle set a row's numbers.
func xpStyle() style    { return style{file: fontSemiBold, size: 13.5, tabular: true} }
func levelStyle() style { return style{file: fontSemiBold, size: 13.5, tabular: true} }

// columns measures the page: the places and the XP are as wide as the widest of them.
func (b *brush) columns(v *Board) columns {
	places, xp := 0.0, 0.0
	for i := range v.Rows {
		r := &v.Rows[i]
		places = max(places, b.set(r.Place, placeStyle(r), 90).width)
		xp = max(xp, b.set(r.XP, xpStyle(), 130).width)
	}
	c := columns{end: cardWidth - rowInset - 12, place: rowInset + 10 + places/2}
	c.avatar = rowInset + 20 + places + medalAvatar/2
	c.name = c.avatar + medalAvatar/2 + 9
	c.level = c.end - max(xp, 24) - 16
	return c
}

func placeStyle(r *Row) style {
	if r.Medal > 0 {
		return style{file: fontDisplay, size: 17}
	}
	return style{file: fontSemiBold, size: 13, tabular: true}
}

// row draws one member's row at y: a panel, the place, the avatar, the name, level and XP over a
// thin progress bar.
func (b *brush) row(t *Theme, r *Row, y float64, cols columns) {
	from, to := vivid(t.Accent), beside(t.Accent)
	h, d, size := rowSize(r)-rowGap, float64(boardAvatar), 14.0
	panel, placeCol := alpha(ink(), panelOf(t.Background)), muted()
	levelCol := from
	if r.Medal > 0 {
		m := medal(r.Medal)
		d, size, placeCol, levelCol = medalAvatar, 15.5, m, m
		panel = alpha(mix(ink(), m, 0.2), 0.82)
		from, to = m, mix(m, white(), 0.35)
	}
	if r.Self {
		panel = alpha(mix(ink(), vivid(t.Accent), 0.36), 0.88)
	}
	b.round(rowInset, y, cardWidth-2*rowInset, h, 8, flat(panel))
	mid := y + h/2
	ps := placeStyle(r)
	b.put(r.Place, ps, center, cols.place, mid+ps.size*0.36, 90, placeCol)
	name := b.name(&r.Person)
	b.avatar(&r.Person, name, cols.avatar, mid, d)
	if r.Medal > 0 {
		b.ring(cols.avatar, mid, d/2+2, 1.5, flat(placeCol))
	}
	y = mid + 2.5 // the baseline
	b.put(r.XP, xpStyle(), right, cols.end, y, 130, white())
	w := b.put(r.Level, levelStyle(), right, cols.level, y, 90, levelCol)
	b.put(name, style{file: fontSemiBold, size: size}, left, cols.name, y, cols.level-w-12-cols.name, white())
	b.bar(cols.name, mid+8, cols.end-cols.name, 3.5, r.Progress, from, to)
}
