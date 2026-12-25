// Package cardlook keeps how the server's cards look: the accent color, the background and the image
// uploaded for it (docs/cards.md). A shared package: levels' Cards page changes the look, and every
// feature that draws a card reads it, whatever the mode levels is in.
package cardlook

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/cardlook/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
)

// Look is how the server's cards look, as stored.
type Look struct {
	Accent     int // 0xRRGGBB
	Background card.Background
	// HasImage: an image was uploaded; ImageRev counts its changes.
	HasImage bool
	ImageRev int64
	// Version counts the saves of Accent and Background, 0 before the first.
	Version int64
}

// Default is the look of a server that hasn't chosen one.
func Default() Look { return Look{Accent: 0x6d7cff, Background: card.BackgroundGlow} }

// Theme is l as the drawer takes it, uploaded reading the uploaded background (Store.Image).
func (l Look) Theme(uploaded func(ctx context.Context) ([]byte, error)) card.Theme {
	return card.Theme{
		Accent:     color.RGBA{R: uint8(l.Accent >> 16), G: uint8(l.Accent >> 8), B: uint8(l.Accent), A: 0xff}, //nolint:gosec // the colour's bytes
		Background: l.Background, CustomID: l.ImageRev,
		Custom: func(ctx context.Context) (image.Image, error) {
			b, err := uploaded(ctx)
			if err != nil {
				return nil, err
			}
			return card.DecodeBackground(ctx, b)
		},
	}
}

// Draw draws in the look read gives (Store.Look): once more in the one stored then when the background
// was removed between reading the look and drawing.
func Draw(ctx context.Context, read func(ctx context.Context) (Look, error), draw func(l Look) ([]byte, error)) ([]byte, error) {
	look, err := read(ctx)
	if err != nil {
		return nil, err
	}
	b, err := draw(look)
	if !errors.Is(err, ErrNoImage) {
		return b, err
	}
	if look, err = read(ctx); err != nil {
		return nil, err
	}
	return draw(look)
}

// ErrNoImage is the uploaded background asked for when there is none.
var ErrNoImage = errors.New("no card image")

// ErrStale is a save on a look that isn't the stored one any more.
var ErrStale = errors.New("card look saved since")

// Store is the look in Postgres. Create it with New; it is safe for concurrent use.
type Store struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

// New returns guild's store.
func New(pool *pgxpool.Pool, guild snowflake.ID) *Store { return &Store{pool: pool, guild: guild} }

// Look is the server's look, Default when it never chose.
func (s *Store) Look(ctx context.Context) (Look, error) {
	var r queries.LookRow
	err := db.Read(ctx, s.pool, func(q db.DBTX) error {
		var err error
		r, err = queries.New().Look(ctx, q, db.ID64(s.guild))
		return err //nolint:wrapcheck // wrapped below
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Default(), nil
	}
	if err != nil {
		return Look{}, fmt.Errorf("read card look: %w", err)
	}
	return Look{
		Accent: int(r.Accent), Background: card.Background(r.Background), HasImage: r.HasImage, ImageRev: r.ImageRev, Version: r.Version,
	}, nil
}

// Image is the uploaded background's JPEG; ErrNoImage without one.
func (s *Store) Image(ctx context.Context) ([]byte, error) {
	var b []byte
	err := db.Read(ctx, s.pool, func(q db.DBTX) error {
		var err error
		b, err = queries.New().Image(ctx, q, db.ID64(s.guild))
		return err //nolint:wrapcheck // wrapped below
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoImage
	}
	if err != nil {
		return nil, fmt.Errorf("read card image: %w", err)
	}
	return b, nil
}

// Save sets the accent and the background, base being the look's version they were chosen on: ErrStale
// when it was saved since, ErrNoImage for custom without an image.
func (s *Store) Save(ctx context.Context, base int64, accent int, bg card.Background) error {
	var n int64
	var err error
	if bg == card.BackgroundCustom {
		n, err = queries.New().SaveCustomLook(ctx, s.pool, queries.SaveCustomLookParams{
			GuildID: db.ID64(s.guild), Accent: int32(accent), Base: base, //nolint:gosec // 0 to 0xffffff
		})
	} else {
		n, err = queries.New().SaveLook(ctx, s.pool, queries.SaveLookParams{
			GuildID: db.ID64(s.guild), Accent: int32(accent), Background: string(bg), Base: base, //nolint:gosec // 0 to 0xffffff
		})
	}
	if err != nil {
		return fmt.Errorf("save card look: %w", err)
	}
	if n > 0 {
		return nil
	}
	now, err := s.Look(ctx)
	if err != nil {
		return err
	}
	if now.Version == base { // so it was the image that was missing
		return ErrNoImage
	}
	return ErrStale
}

// SaveImage keeps b (card.NormalizeBackground's) as the uploaded background.
func (s *Store) SaveImage(ctx context.Context, b []byte) error {
	d := Default()
	if err := queries.New().SaveImage(ctx, s.pool, queries.SaveImageParams{
		GuildID: db.ID64(s.guild), Accent: int32(d.Accent), Background: string(d.Background), Image: b, //nolint:gosec // 0 to 0xffffff
	}); err != nil {
		return fmt.Errorf("save card image: %w", err)
	}
	return nil
}

// RemoveImage drops the uploaded background, cards using it going to the default one; false without one.
func (s *Store) RemoveImage(ctx context.Context) (bool, error) {
	n, err := queries.New().RemoveImage(ctx, s.pool, queries.RemoveImageParams{
		GuildID: db.ID64(s.guild), Builtin: string(Default().Background),
	})
	if err != nil {
		return false, fmt.Errorf("remove card image: %w", err)
	}
	return n > 0, nil
}
