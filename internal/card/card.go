// Package card draws the bot's cards as PNG images (docs/cards.md): a member's rank card, a
// leaderboard page and a quoted message. It is pure drawing: texts come rendered, avatars and the background decoded; no
// Discord, database, network or clock. A shared package: main builds one Renderer and hands it to every
// feature that draws, so the fonts are read once and Concurrent holds for all of them together.
//
// Layout is in card units, 420 to a card's width: a phone shows an image about 400 pixels wide,
// so a unit is about a pixel there and 12 is the smallest text. Scale pixels are drawn per unit.
package card

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"sync"
)

const (
	// Scale is the pixels per card unit.
	Scale = 2
	// cardWidth is every card's width in card units.
	cardWidth = 420
	// Concurrent is how many cards are drawn at once; the others wait.
	Concurrent = 2
	// keptBackgrounds is how many bytes of drawn backgrounds are kept: four leaderboards' (2.6 MiB
	// each), or nine to eleven rank cards' (0.9 MiB, 1.1 with badges), or some of both.
	keptBackgrounds = 11 << 20
)

func pixels(units float64) int { return int(units * Scale) }

// Theme is a card's appearance.
type Theme struct {
	Accent     color.RGBA
	Background Background
	// Custom loads BackgroundCustom's image, asked only when it isn't kept drawn; CustomID tells
	// it from an earlier one.
	Custom   func(ctx context.Context) (image.Image, error)
	CustomID int64
}

// Person is a member as a card names them.
type Person struct {
	Name string
	// Username is drawn when no font has any of Name's characters.
	Username string
	// Avatar is a square of the size AvatarPx gives; nil draws the name's first letter.
	Avatar *image.RGBA
	// Seed picks the letter's colour.
	Seed uint64
}

// Renderer draws cards, Concurrent at a time. Create it with NewRenderer; it is safe for
// concurrent use.
type Renderer struct {
	painters chan *painter
	fonts    *fontSet
	encoder  png.Encoder

	mu          sync.Mutex
	backgrounds []keptBackground // the last used last
}

// painter is what drawing one card needs to itself.
type painter struct {
	text *typesetter
	pen  pen
}

// NewRenderer returns a renderer; fonts are read when first drawn from.
func NewRenderer() *Renderer {
	r := &Renderer{
		painters: make(chan *painter, Concurrent), fonts: newFontSet(),
		encoder: png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: &encoderPool{}},
	}
	for range Concurrent {
		r.painters <- &painter{text: newTypesetter(r.fonts)}
	}
	return r
}

// encoderPool keeps the PNG encoder's buffers between cards.
type encoderPool struct{ p sync.Pool }

// Get implements png.EncoderBufferPool.
func (e *encoderPool) Get() *png.EncoderBuffer {
	b, _ := e.p.Get().(*png.EncoderBuffer)
	return b
}

// Put implements png.EncoderBufferPool.
func (e *encoderPool) Put(b *png.EncoderBuffer) { e.p.Put(b) }

// painter waits for a painter within ctx; release gives it back.
func (r *Renderer) painter(ctx context.Context) (*painter, error) {
	select {
	case p := <-r.painters:
		return p, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait to draw: %w", ctx.Err())
	}
}

func (r *Renderer) release(p *painter) { r.painters <- p }

// render draws a card of h units on t's background and encodes it. It waits for a painter within
// ctx; draw is given the canvas.
func (r *Renderer) render(ctx context.Context, h float64, t *Theme, draw func(*brush)) ([]byte, error) {
	p, err := r.painter(ctx)
	if err != nil {
		return nil, err
	}
	defer r.release(p)
	return r.paint(ctx, p, h, h, t, draw)
}

// paint is render with p, on the top of a background of under units.
func (r *Renderer) paint(ctx context.Context, p *painter, h, under float64, t *Theme, draw func(*brush)) ([]byte, error) {
	bg, err := r.background(ctx, t, under)
	if err != nil {
		return nil, err
	}
	c := &canvas{img: image.NewRGBA(image.Rect(0, 0, pixels(cardWidth), pixels(h))), scale: Scale, pen: &p.pen}
	c.paste(bg)
	b := &brush{canvas: c, text: p.text}
	draw(b)
	if b.err != nil {
		return nil, b.err
	}
	var out bytes.Buffer
	if err := r.encoder.Encode(&out, c.img); err != nil {
		return nil, fmt.Errorf("encode card: %w", err)
	}
	return out.Bytes(), nil
}

// backgroundKey is what a drawn background depends on.
type backgroundKey struct {
	kind   Background
	accent color.RGBA
	custom int64
	w, h   int
}

type keptBackground struct {
	key backgroundKey
	img *image.RGBA
}

// background returns t's background for a card of h units, from the kept ones when it was drawn
// lately. A rank card has its own with badges and without. A leaderboard's is drawn at a full page's
// height whatever the page's.
func (r *Renderer) background(ctx context.Context, t *Theme, h float64) (*image.RGBA, error) {
	if h > rankHeight && h != badgedHeight {
		h = boardMaxHeight
	}
	k := backgroundKey{kind: t.Background, accent: t.Accent, w: pixels(cardWidth), h: pixels(h)}
	if t.Background == BackgroundCustom {
		k.custom = t.CustomID
		k.accent = color.RGBA{}
	}
	if img, ok := r.kept(k); ok {
		return img, nil
	}
	var img *image.RGBA
	if t.Background == BackgroundCustom {
		src, err := t.Custom(ctx)
		if err != nil {
			return nil, fmt.Errorf("load background: %w", err)
		}
		img = custom(src, k.w, k.h)
	} else {
		img = builtin(t.Background, t.Accent, k.w, k.h, Scale)
	}
	r.keep(k, img)
	return img, nil
}

// kept returns the background kept under k, now the last used.
func (r *Renderer) kept(k backgroundKey) (*image.RGBA, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, b := range r.backgrounds {
		if b.key == k {
			r.backgrounds = append(append(r.backgrounds[:i:i], r.backgrounds[i+1:]...), b)
			return b.img, true
		}
	}
	return nil, false
}

func (r *Renderer) keep(k backgroundKey, img *image.RGBA) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.backgrounds = append(r.backgrounds, keptBackground{key: k, img: img})
	size, drop := 0, 0
	for i := len(r.backgrounds) - 1; i >= 0; i-- { // the last used first
		if size += len(r.backgrounds[i].img.Pix); size > keptBackgrounds {
			drop = i + 1
			break
		}
	}
	r.backgrounds = slices.Delete(r.backgrounds, 0, drop) // clears the places left, freeing the images
}
