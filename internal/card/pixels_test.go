package card

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"runtime"
	"testing"
)

// TestPixels: the cards come out the same to the pixel, so a change to the shared drawing code never
// shows on them unseen. After a change that should show, look at the samples (CARD_SAMPLES) and take
// over the sums. Of the pixels, not the files, which change with Go's compression. The sums are for the
// default GOAMD64: from v3 on the compiler fuses multiply and add, which rounds differently too.
func TestPixels(t *testing.T) {
	t.Parallel()
	if runtime.GOARCH != "amd64" {
		t.Skip("other processors round differently")
	}
	var file bytes.Buffer // not square, so it is cropped
	if err := png.Encode(&file, paint(200, 120, 1, func(x, y float64) color.RGBA { return fromHSL(x+y, 0.6, 0.5) })); err != nil {
		t.Fatal(err)
	}
	avatar := func(px int) *image.RGBA {
		img, err := DecodeAvatar(t.Context(), file.Bytes(), px)
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	photo := func(context.Context) (image.Image, error) {
		return paint(900, 500, 1, func(x, y float64) color.RGBA { return fromHSL(x/2, 0.7, y/500) }), nil
	}
	rank := func(name string, change func(*Rank)) *Rank {
		v := &Rank{
			Person: Person{Name: name, Username: "sample_user", Avatar: avatar(AvatarPx), Seed: 7}, Place: "#12", Level: "Level 45", Progress: 0.39,
			Into: "4,821 / 12,475 XP", Total: "165,071 XP", Week: "1,240 XP this week", Role: "Regular", RoleColor: 0x2ecc71,
		}
		change(v)
		return v
	}
	names := []string{
		"Juniper Vale", "桜庭ひなた 한별", "نور الهدى", "🦊 Pip 👩‍🚀 🇧🇷", "Bartholomew Wintergreen-Ashworth of Somewhere",
		"Дмитрий", "น้ำฝน ใจดี", "नमस्ते", "𝓞𝓻𝓲𝓸𝓷 ★", "Z̸̡̢̛͓a̷̧̛̮l̶͉̃g̴̝̎o",
	}
	board := func(rows int) *Board {
		v := &Board{Title: "Leaderboard", LevelHead: "Level", XPHead: "XP"}
		for i := range rows {
			r := Row{Person: Person{Name: names[i], Seed: uint64(i)}, Place: "7", Level: "41", XP: "139,870", Progress: float64(i) / 10, Self: i == 5}
			if i < 3 {
				r.Medal = i + 1
			}
			if i%2 == 0 {
				r.Avatar = avatar(BoardAvatarPx)
			}
			v.Rows = append(v.Rows, r)
		}
		return v
	}
	r := NewRenderer()
	theme := func(bg Background, accent int) Theme {
		return Theme{Background: bg, Accent: rgb(accent), Custom: photo, CustomID: 1}
	}
	for _, c := range []struct {
		name  string
		theme Theme
		rank  *Rank
		board *Board
		quote *Quote
		want  string
	}{
		{"rank", theme(BackgroundGlow, 0x6d7cff), rank("Marlowe", func(*Rank) {}), nil, nil, "f4e0708aed995075"},
		{"rank with little", theme(BackgroundPlain, 0xffe600), rank(names[1], func(v *Rank) { v.Avatar, v.Place, v.Week, v.Role = nil, "", "", "" }), nil, nil, "a9214d4296454fe8"},
		{"rank with badges", theme(BackgroundLines, 0xa66bff), rank(names[4], func(v *Rank) { v.Medal, v.Badges = 1, sampleBadges() }), nil, nil, "797bc377b3216f78"},
		{"rank on dots", theme(BackgroundDots, 0xff5a67), rank(names[3], func(v *Rank) { v.Badges = sampleBadges()[:1] }), nil, nil, "7fa4d2b56bf27537"},
		{"rank on an image", theme(BackgroundCustom, 0x14b8a6), rank(names[2], func(*Rank) {}), nil, nil, "e4d0f565ba027fc8"},
		{"full page", theme(BackgroundAurora, 0xb5e33b), nil, board(MaxRows), nil, "a8fa0f4b50f84886"},
		{"short page", theme(BackgroundWaves, 0x3fa2ff), nil, board(3), nil, "4ec3e893e8f15c3b"},
		{"page on rings", theme(BackgroundRings, 0xffc2dc), nil, board(6), nil, "5a2c3601a9fc5a6a"},
		{"page on an image", theme(BackgroundCustom, 0), nil, board(MaxRows), nil, "b5c7a25ec53a587f"},
		{"quote", theme(BackgroundGlow, 0x6d7cff), nil, nil, quoteOf("Juniper Vale", "sample_user", "It was ||the baker||, ~~twice~~ <:cool:7>"), "4dd79d14c09f9040"},
		{"long quote", theme(BackgroundDots, 0xb5e33b), nil, nil, quoteOf(names[2], "sample_user", "> \u05d0\u05d1 (12) no\n"+quoteLong), "283a04e1c1ae0925"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var b []byte
			var err error
			switch {
			case c.rank != nil:
				b, err = r.Rank(t.Context(), c.theme, c.rank)
			case c.board != nil:
				b, err = r.Board(t.Context(), c.theme, c.board)
			default:
				b, err = r.Quote(t.Context(), c.theme, c.quote)
			}
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			pixels := image.NewRGBA(img.Bounds())
			draw.Draw(pixels, pixels.Rect, img, image.Point{}, draw.Src)
			sum := sha256.Sum256(pixels.Pix)
			if got := hex.EncodeToString(sum[:8]); got != c.want {
				t.Errorf("%v: pixels %s, want %s", pixels.Rect.Max, got, c.want)
			}
		})
	}
}
