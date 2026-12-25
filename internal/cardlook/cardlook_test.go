package cardlook

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"testing"

	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestStore: the look over Postgres: the defaults without a row, custom refused without an
// image, a save on an outdated look refused, saves and uploads kept apart, every image a new revision, and removing the image in use
// going back to the default background. Another server's row doesn't show.
func TestStore(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	c, other := New(pool, discordtest.GuildID), New(pool, discordtest.GuildID+1)
	ctx := t.Context()
	want := func(name string, l Look) {
		t.Helper()
		if got, err := c.Look(ctx); err != nil || got != l {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, l)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	want("no row", Default())
	if err := c.Save(ctx, 0, 1, card.BackgroundCustom); !errors.Is(err, ErrNoImage) {
		t.Errorf("custom without a row: %v", err)
	}
	must(c.Save(ctx, 0, 0xffffff, card.BackgroundWaves))
	want("saved", Look{Accent: 0xffffff, Background: card.BackgroundWaves, Version: 1})
	for _, bg := range []card.Background{card.BackgroundRings, card.BackgroundCustom} {
		if err := c.Save(ctx, 0, 1, bg); !errors.Is(err, ErrStale) {
			t.Errorf("%s on an outdated look: %v", bg, err)
		}
	}
	if err := c.Save(ctx, 1, 1, card.BackgroundCustom); !errors.Is(err, ErrNoImage) {
		t.Errorf("custom without an image: %v", err)
	}
	if _, err := c.Image(ctx); !errors.Is(err, ErrNoImage) {
		t.Errorf("no image: %v", err)
	}
	if removed, err := c.RemoveImage(ctx); err != nil || removed {
		t.Errorf("removed %v, %v without an image", removed, err)
	}
	must(c.SaveImage(ctx, []byte("one")))
	want("uploaded", Look{Accent: 0xffffff, Background: card.BackgroundWaves, HasImage: true, ImageRev: 1, Version: 1})
	if err := c.Save(ctx, 0, 1, card.BackgroundCustom); !errors.Is(err, ErrStale) {
		t.Errorf("the image on an outdated look: %v", err)
	}
	must(c.Save(ctx, 1, 0, card.BackgroundCustom))
	must(c.SaveImage(ctx, []byte("two")))
	want("custom", Look{Background: card.BackgroundCustom, HasImage: true, ImageRev: 2, Version: 2})
	if b, err := c.Image(ctx); err != nil || !bytes.Equal(b, []byte("two")) {
		t.Errorf("image %q, %v", b, err)
	}
	if l, err := other.Look(ctx); err != nil || l != Default() {
		t.Errorf("another server: %+v, %v", l, err)
	}
	if removed, err := c.RemoveImage(ctx); err != nil || !removed {
		t.Errorf("removed %v, %v", removed, err)
	}
	want("removed", Look{Background: Default().Background, ImageRev: 3, Version: 2})
	must(other.SaveImage(ctx, []byte("first")))
	if l, err := other.Look(ctx); err != nil || l != (Look{Accent: Default().Accent, Background: Default().Background, HasImage: true, ImageRev: 1}) {
		t.Errorf("an image first: %+v, %v", l, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE level_cards SET background = 'custom' WHERE guild_id = $1`, db.ID64(discordtest.GuildID)); err == nil {
		t.Error("custom stored without an image")
	}
}

// TestDraw: a card in the server's look, the uploaded image read for it, with nothing but the store. When the
// image is removed after its look was read, the card is drawn in the look stored then.
func TestDraw(t *testing.T) {
	t.Parallel()
	s, r := New(testdb.Pool(t), discordtest.GuildID), card.NewRenderer()
	var file bytes.Buffer
	if err := png.Encode(&file, image.NewGray(image.Rect(0, 0, 300, 300))); err != nil {
		t.Fatal(err)
	}
	b, err := card.NormalizeBackground(t.Context(), file.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.SaveImage(t.Context(), b), s.Save(t.Context(), 0, 0x0102ff, card.BackgroundCustom)); err != nil {
		t.Fatal(err)
	}
	for _, remove := range []bool{false, true} {
		var in []Look
		b, err := Draw(t.Context(), s.Look, func(l Look) ([]byte, error) {
			in = append(in, l)
			if remove {
				if _, err := s.RemoveImage(t.Context()); err != nil {
					t.Error(err)
				}
				r = card.NewRenderer() // which has no background kept
			}
			return r.Rank(t.Context(), l.Theme(s.Image), &card.Rank{Person: card.Person{Name: "Marlowe"}, Level: "Level 1"})
		})
		if err != nil || !bytes.HasPrefix(b, []byte("\x89PNG")) {
			t.Fatalf("removed %v: %d bytes, %v", remove, len(b), err)
		}
		if last := in[len(in)-1].Background; !remove && (len(in) != 1 || last != card.BackgroundCustom) ||
			remove && (len(in) != 2 || last != Default().Background) {
			t.Errorf("removed %v: drawn in %+v", remove, in)
		}
	}
	if th := (Look{Accent: 0x0102ff}).Theme(nil); th.Accent.R != 1 || th.Accent.G != 2 || th.Accent.B != 0xff || th.Accent.A != 0xff {
		t.Errorf("accent %v", th.Accent)
	}
}
