package card

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"slices"

	"github.com/disgoorg/snowflake/v2"
	ot "github.com/go-text/typesetting/font/opentype"

	"github.com/hazptr/kei-kun/internal/msgtext"
)

// Quote is what a member wrote, with their name under it. Unlike a name, the text is drawn as it is or
// not at all.
type Quote struct {
	Person // Username is drawn always, whatever the name
	Text   msgtext.Text
	// Emoji are the pictures of Text's custom emoji, squares of about EmojiPx; one without is drawn as its
	// name.
	Emoji map[snowflake.ID]*image.RGBA
}

// The refusals of a text.
var (
	// ErrNoText: nothing of it would show, or only spoilers.
	ErrNoText = errors.New("no text to draw")
	// ErrNoFont: a letter, number, sign or mark that crosses one out has no font, and without it the text would say
	// something else.
	ErrNoFont = errors.New("no font for the text")
)

// A quote's measures, in card units.
const (
	quoteMaxHeight = boardMaxHeight
	quoteSide      = 22 // the text from the card's sides
	quoteTop       = 18
	quoteGap       = 16 // between the text and the member
	quoteAvatar    = 36
	quoteBottom    = 20
	quoteFoot      = quoteGap + quoteAvatar + quoteBottom
	quoteWidth     = cardWidth - 2*quoteSide
	quoteInset     = 14 // of quoted lines, for the bar beside them
	quoteNameX     = quoteSide + quoteAvatar + 13
)

// QuoteAvatarPx is the side in pixels of the avatar drawn on a quote, and EmojiPx that of its largest
// custom emoji.
const (
	QuoteAvatarPx = quoteAvatar * Scale
	EmojiPx       = 68
)

// quoteSize is a size a text is tried at and the height it may have then, in card units: a short text is
// large, and a longer one gets smaller before the card gets higher.
type quoteSize struct{ size, height float64 }

// quoteSizes are tried in order; at the last the text is cut.
func quoteSizes() []quoteSize {
	return []quoteSize{
		{28, 4 * 28 * lineHeight},
		{24, 5 * 24 * lineHeight},
		{20, 8 * 20 * lineHeight},
		{16, quoteMaxHeight - quoteTop - quoteFoot},
	}
}

const (
	// quotePx is the pixels per em a quote's text is shaped at: once, for all sizes.
	quotePx = 64
	// lineHeight is that of most scripts and tallHeight of those whose marks stack, in ems, and blankHeight
	// a blank line's.
	lineHeight, tallHeight, blankHeight = 1.35, 1.6, 0.6
	// balanced is the most lines a text has to be broken into even ones.
	balanced = 3
	// quoteLines is more lines of text than fit at the smallest size.
	quoteLines = 16
)

func quoteStyle() style { return style{file: fontSemiBold} }

// Drawable reports whether text can be drawn: ErrNoText or ErrNoFont when it can't. It needs the
// fonts alone, so it waits for no card being drawn.
func (r *Renderer) Drawable(text msgtext.Text) error {
	return newTypesetter(r.fonts).drawable(text)
}

func (t *typesetter) drawable(text msgtext.Text) error {
	visible := false
	for _, p := range text {
		d, err := t.paragraph(p, nil)
		if err != nil {
			return err
		}
		if d.missing {
			return ErrNoFont
		}
		visible = visible || d.visible
	}
	if !visible {
		return ErrNoText
	}
	return nil
}

// Quote draws a quote; the errors are Drawable's too, and ErrNoText for a text that starts with one letter wider
// than the card, made of many joined ones.
func (r *Renderer) Quote(ctx context.Context, t Theme, v *Quote) ([]byte, error) {
	p, err := r.painter(ctx)
	if err != nil {
		return nil, err
	}
	defer r.release(p)
	err = p.text.drawable(v.Text)
	if err != nil {
		return nil, err
	}
	l, err := p.text.quote(v)
	if err != nil {
		return nil, err
	}
	h := math.Ceil(quoteTop + l.height + quoteFoot)
	return r.paint(ctx, p, h, quoteBackground(h), &t, func(b *brush) { b.quote(&t, v, &l, h) })
}

// quoteBackground is the height of the background a quote of h units is drawn on: of those the other
// cards have, the least that covers it.
func quoteBackground(h float64) float64 {
	for _, other := range []float64{rankHeight, badgedHeight} {
		if h <= other {
			return other
		}
	}
	return boardMaxHeight
}

// paragraph finds the fonts of p: its emoji are things where there is a picture, else their names, and
// spoilers are bars.
func (t *typesetter) paragraph(p msgtext.Paragraph, pictures map[snowflake.ID]*image.RGBA) (drawn, error) {
	d := drawn{things: map[int]thing{}}
	add := func(th thing, struck bool) {
		d.things[len(d.text)] = th
		d.text = append(d.text, object)
		d.faces = append(d.faces, nil)
		d.struck = append(d.struck, struck)
	}
	for _, s := range p.Spans {
		if s.Covered > 0 {
			for range s.Covered {
				add(thing{}, false)
			}
			continue
		}
		if img := pictures[s.Emoji]; s.Emoji != 0 && img != nil {
			d.visible = true
			add(thing{picture: img}, s.Struck)
			continue
		}
		if err := t.find(&d, []rune(s.Text), quoteStyle().file, s.Struck); err != nil {
			return drawn{}, err
		}
	}
	return d, nil
}

// quoteLine is a line of a quote's text, or a blank one.
type quoteLine struct {
	text   *setText // nil for a blank line
	part   part
	quoted bool
	right  bool // the bar of a quoted line is right of it
	dots   bool
	y      float64 // its top, from the text's
	height float64
}

// quoteText is a quote's text broken into lines.
type quoteText struct {
	size   float64
	lines  []quoteLine
	height float64
}

// quote sets v's text at the largest size it fits a card in, at the smallest cut to what does.
func (t *typesetter) quote(v *Quote) (quoteText, error) {
	set, more, err := t.quoteSet(v)
	if err != nil {
		return quoteText{}, err
	}
	var l quoteText
	var most float64
	for _, s := range quoteSizes() {
		var fits bool
		most = s.height
		if l, fits = layQuote(set, s.size, quoteWidth); fits && l.height <= most && !more {
			l.balance(set)
			return l, nil
		}
	}
	l.crop(most)
	if !slices.ContainsFunc(l.lines, func(ln quoteLine) bool { return ln.part.to > ln.part.from }) {
		return quoteText{}, ErrNoText // a letter wider than the card
	}
	return l, nil
}

// quoteSet shapes the lines of v's text, as many as a card can hold; more: there are others.
func (t *typesetter) quoteSet(v *Quote) (set []quoteLine, more bool, err error) {
	texts, right := 0, false
	for i, p := range v.Text {
		if texts == quoteLines {
			return set, true, nil
		}
		d, err := t.paragraph(p, v.Emoji)
		if err != nil {
			return nil, false, err
		}
		ln := quoteLine{quoted: p.Quoted}
		if len(d.text) > 0 {
			if ln.text, err = t.set(&d, quoteStyle(), quotePx); err != nil {
				return nil, false, err
			}
			texts++
		}
		if i == 0 || !v.Text[i-1].Quoted { // one side for lines quoted together
			right = ln.text != nil && ln.text.rtl
		}
		ln.right = p.Quoted && right
		set = append(set, ln)
	}
	return set, false, nil
}

// room is how wide ln may be in width card units, in the pixels it is shaped at.
func (ln *quoteLine) room(size, width float64) float64 {
	if ln.quoted {
		width -= quoteInset
	}
	return width / size * quotePx
}

// layQuote breaks set at size into lines of width card units; false when something is wider.
func layQuote(set []quoteLine, size, width float64) (quoteText, bool) {
	l, fits := quoteText{size: size}, true
	for _, ln := range set {
		if ln.text == nil {
			ln.height = blankHeight * size
			l.add(ln)
			continue
		}
		room := ln.room(size, width)
		for _, ln.part = range ln.text.wrap(room) {
			ln.height = lineHeight * size
			for _, c := range ln.text.clusters[ln.part.from:ln.part.to] {
				if c.tall {
					ln.height = tallHeight * size
				}
			}
			fits = fits && ln.text.width(ln.part) <= room
			l.add(ln)
		}
	}
	return l, fits
}

func (l *quoteText) add(ln quoteLine) {
	ln.y = l.height
	l.lines = append(l.lines, ln)
	l.height += ln.height
}

// balance breaks a text of few lines anew into lines about as long as each other: in the least width
// that gives as many, with no word broken that wasn't.
func (l *quoteText) balance(set []quoteLine) {
	if len(l.lines) > balanced || len(l.lines) == len(set) {
		return
	}
	broken := l.broken()
	low, high := 0.0, float64(quoteWidth)
	for high-low > 1 {
		mid := (low + high) / 2
		if n, fits := layQuote(set, l.size, mid); fits && len(n.lines) == len(l.lines) && n.broken() <= broken {
			*l, high = n, mid
		} else {
			low = mid
		}
	}
}

// broken is how many lines start inside a word.
func (l *quoteText) broken() int {
	n := 0
	for i := range l.lines {
		if ln := &l.lines[i]; ln.text != nil && ln.part.from > 0 && ln.text.clusters[ln.part.from].before != breakAtWord {
			n++
		}
	}
	return n
}

// crop leaves the lines that fit in most card units, the last with an ellipsis.
func (l *quoteText) crop(most float64) {
	n := 0
	for n < len(l.lines) && l.lines[n].y+l.lines[n].height <= most {
		n++
	}
	for n > 1 && l.lines[n-1].text == nil {
		n--
	}
	l.lines = l.lines[:n]
	if n == 0 {
		return
	}
	last := &l.lines[n-1]
	l.height = last.y + last.height
	if last.text == nil {
		return
	}
	last.dots = true
	whole := last.part
	last.part = last.text.cut(whole, last.room(l.size, quoteWidth))
	// Rather after a word, unless that takes much of the line.
	for at := last.part.to; at > (whole.from+last.part.to)/2; at-- {
		if at == len(last.text.clusters) || last.text.clusters[at].before == breakAtWord {
			last.part.to = at
			break
		}
	}
}

// quote draws a quote of h units.
func (b *brush) quote(t *Theme, v *Quote, l *quoteText, h float64) {
	b.panel(t.Background, h)
	b.member(t, v, h)
	pictures := map[*image.RGBA]*image.RGBA{}
	for i := range l.lines {
		b.quoteLine(l, i, pictures)
	}
}

// member draws who is quoted at the card's foot, and a quotation mark where their names leave room.
func (b *brush) member(t *Theme, v *Quote, h float64) {
	accent := vivid(t.Accent)
	name := b.name(&v.Person)
	cy := h - quoteBottom - quoteAvatar/2
	b.avatar(&v.Person, name, quoteSide+quoteAvatar/2, cy, quoteAvatar)
	b.ring(quoteSide+quoteAvatar/2, cy, quoteAvatar/2+4, 2, flat(accent))
	const room = cardWidth - quoteSide - quoteNameX
	names := b.set(name, style{file: fontSemiBold, size: 15}, room)
	// The username is who they are, so it is never cut.
	st := style{file: fontMedium, size: 12.5}
	user := b.set("@"+v.Username, st, 1e4)
	if user.width > room {
		st.size = math.Floor(st.size*room/user.width*Scale) / Scale // the shaper takes whole pixels
		user = b.set("@"+v.Username, st, 1e4)
	}
	if max(names.width, user.width) < room-2*quoteMark {
		b.mark(cardWidth-quoteSide, cy, flat(alpha(accent, 0.35)))
	}
	b.draw(names, quoteNameX, cy-2, white())
	b.draw(user, quoteNameX, cy+14, muted())
}

// quoteMark is the height of the quotation mark.
const quoteMark = 34

// mark draws an opening quotation mark that ends at x1 on the right, its middle at cy.
func (b *brush) mark(x1, cy float64, src source) {
	const r = quoteMark / 3.0 // of the round part
	for _, x := range []float64{x1 - 3.3*r, x1 - r} {
		y := cy + quoteMark/2 - r
		b.path.reset()
		for _, s := range []ot.Segment{ // round, with a tail up to the right
			seg(ot.SegmentOpMoveTo, x-r, y-0.05*r),
			seg(ot.SegmentOpCubeTo, x-r, y-1.15*r, x-0.35*r, y-1.85*r, x+0.7*r, y-2*r),
			seg(ot.SegmentOpLineTo, x+0.85*r, y-1.6*r),
			seg(ot.SegmentOpCubeTo, x+0.25*r, y-1.4*r, x-0.05*r, y-1.2*r, x-0.05*r, y-r),
			seg(ot.SegmentOpCubeTo, x+0.55*r, y-r, x+r, y-0.55*r, x+r, y),
			seg(ot.SegmentOpCubeTo, x+r, y+0.55*r, x+0.55*r, y+r, x, y+r),
			seg(ot.SegmentOpCubeTo, x-0.55*r, y+r, x-r, y+0.55*r, x-r, y-0.05*r),
		} {
			b.path.add(s, transform{sx: b.scale, sy: b.scale})
		}
		b.fill(src)
	}
}

// quoteLine draws the line at i of l.
func (b *brush) quoteLine(l *quoteText, i int, pictures map[*image.RGBA]*image.RGBA) {
	ln := &l.lines[i]
	top := quoteTop + ln.y
	from, to, col := float64(quoteSide), float64(cardWidth-quoteSide), white()
	if ln.quoted {
		col = muted()
		x := from
		if ln.right {
			x = to - 3
			to -= quoteInset
		} else {
			from += quoteInset
		}
		b.round(x, top+0.08*l.size, 3, l.barEnd(i)-0.16*l.size, 1.5, flat(col))
	}
	if ln.text == nil {
		return
	}
	t := ln.text.line(ln.part, l.size, b.scale, ln.dots)
	x, y := from, top+ln.height/2+0.36*l.size
	if ln.text.rtl {
		x = to - t.width
	}
	b.draw(t, x, y, col)
	b.things(t, x, y, l.size, col, pictures)
}

// barEnd is how far the bar beside the quoted line at i reaches down: to the end of the last line quoted
// with it, for the first of them; no further than its own for the others, whose bar is under that one.
func (l *quoteText) barEnd(i int) float64 {
	end := l.lines[i].height
	if i > 0 && l.lines[i-1].quoted {
		return end
	}
	for _, ln := range l.lines[i+1:] {
		if !ln.quoted {
			break
		}
		end += ln.height
	}
	return end
}

// things draws what stands in l between its characters: pictures, the bars over spoilers, and the lines
// through struck text.
func (b *brush) things(l line, x, y, size float64, col color.RGBA, pictures map[*image.RGBA]*image.RGBA) {
	// span is a run of clusters that share a bar or line.
	span := func(is func(*cluster) bool, draw func(x, w float64)) {
		at, from := x, x
		for i := range l.clusters {
			c := &l.clusters[i]
			if !is(c) {
				if at > from {
					draw(from, at-from)
				}
				from = at + c.width*l.zoom/b.scale
			}
			at += c.width * l.zoom / b.scale
		}
		if at > from {
			draw(from, at-from)
		}
	}
	span(func(c *cluster) bool { return c.run == nil && c.thing.picture == nil }, func(x, w float64) {
		b.round(x, y-0.86*size, w, 1.12*size, 0.16*size, flat(covering()))
	})
	at := x
	for i := range l.clusters {
		c := &l.clusters[i]
		if c.thing.picture != nil {
			b.inline(c.thing.picture, at+(pictureWidth-pictureSide)/2*size, y-0.95*size, pictureSide*size, pictures)
		}
		at += c.width * l.zoom / b.scale
	}
	span(func(c *cluster) bool { return c.struck }, func(x, w float64) {
		b.round(x, y-0.33*size, w, 0.08*size, 0, flat(col))
	})
}

// covering is a spoiler's bar: apart from every background and brighter than none of the texts.
func covering() color.RGBA { return rgb(0x565a72) }

// inline draws img as a square of side units with its corner at x, y; scaled keeps the pictures of a
// card at that size.
func (b *brush) inline(img *image.RGBA, x, y, side float64, scaled map[*image.RGBA]*image.RGBA) {
	small, ok := scaled[img]
	if !ok {
		small = fit(img, int(math.Round(side*b.scale)))
		scaled[img] = small
	}
	at := image.Pt(int(math.Round(x*b.scale)), int(math.Round(y*b.scale)))
	draw.Draw(b.img, small.Rect.Add(at), small, image.Point{}, draw.Over)
}
