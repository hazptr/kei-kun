package card

import (
	"context"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// face draws a generated avatar: two tones and a round head, different per seed.
func genAvatar(seed float64, px int) *image.RGBA {
	a, c := fromHSL(seed*47, 0.6, 0.55), fromHSL(seed*47+150, 0.55, 0.3)
	return paint(px, px, float64(px)/100, func(x, y float64) color.RGBA {
		b := mix(a, c, (x+y)/200)
		if math.Hypot(x-50, y-42) < 20 || math.Hypot(x-50, y-105) < 38 {
			return mix(b, rgb(0xffffff), 0.75)
		}
		return b
	})
}

func save(t *testing.T, name string, b []byte, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	t.Logf("%s: %d KiB", name, len(b)/1024)
	if err := os.WriteFile(filepath.Join(os.Getenv("CARD_SAMPLES"), name+".png"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSamples writes the sample cards to the directory CARD_SAMPLES names.
func TestSamples(t *testing.T) {
	t.Parallel()
	if os.Getenv("CARD_SAMPLES") == "" {
		t.Skip("CARD_SAMPLES not set")
	}
	r := NewRenderer()
	ctx := t.Context()
	th := Theme{Accent: rgb(0x6d7cff), Background: BackgroundGlow}
	p := func(name string, seed float64) Person {
		p := Person{Name: name, Username: "sample_user", Seed: uint64(seed * 7919)}
		if seed > 0 {
			p.Avatar = genAvatar(seed, AvatarPx)
		}
		return p
	}
	ranks := map[string]Rank{
		"rank-typical":    {Person: p("Marlowe", 1), Place: "#12", Level: "Level 45", Progress: 0.39, Into: "4,821 / 12,475 XP", Total: "165,071 XP", Week: "1,240 XP this week", Role: "Regular", RoleColor: 0x2ecc71},
		"rank-first":      {Person: p("Juniper Vale", 2), Place: "#1", Medal: 1, Level: "Level 92", Progress: 0.81, Into: "38,204 / 47,020 XP", Total: "1,482,664 XP", Week: "12,480 XP this week", Role: "Veteran", RoleColor: 0xe67e22},
		"rank-long":       {Person: p("Bartholomew Wintergreen-Ashworth", 3), Place: "#12,345", Level: "Level 7", Progress: 0.5, Into: "350 / 695 XP", Total: "1,825 XP", Role: "A role with quite a long name for a reward, really", RoleColor: 0x9b59b6},
		"rank-cjk":        {Person: p("桜庭ひなた 한별", 4), Place: "#3", Medal: 3, Level: "Level 61", Progress: 0.12, Into: "2,701 / 21,755 XP", Total: "462,316 XP", Week: "940 XP this week", Role: "常連さん", RoleColor: 0xff7eb6},
		"rank-arabic":     {Person: p("نور الهدى", 5), Place: "#48", Level: "Level 23", Progress: 0.66, Into: "2,576 / 3,895 XP", Total: "28,551 XP", Role: "عضو نشط", RoleColor: 0x1abc9c},
		"rank-emoji":      {Person: p("🦊 Pip ❤️‍🔥 👩‍🚀 🇧🇷 1️⃣", 0), Place: "#207", Level: "Level 14", Progress: 0.93, Into: "1,674 / 1,780 XP", Total: "9,969 XP", Week: "60 XP this week"},
		"rank-zero":       {Person: p("Wren", 0), Level: "Level 0", Progress: 0.2, Into: "20 / 100 XP", Total: "20 XP", Week: "20 XP this week"},
		"rank-idle":       {Person: p("Rowan", 9), Place: "#31", Level: "Level 48", Progress: 0.57, Into: "7,980 / 14,020 XP", Total: "196,480 XP", Role: "Regular", RoleColor: 0x2ecc71},
		"rank-idle-plain": {Person: p("Rowan", 9), Place: "#31", Level: "Level 48", Progress: 0.57, Into: "7,980 / 14,020 XP", Total: "196,480 XP"},
		"rank-max":        {Person: p("𝓞𝓻𝓲𝓸𝓷 ★", 8), Place: "#1", Medal: 1, Level: "Level 838", Progress: 1, Into: "Max level", Total: "1,000,000,000 XP", Week: "1,000,000,000 XP this week", Role: "Legend", RoleColor: 0xf1c40f},
	}
	for name, v := range ranks {
		b, err := r.Rank(ctx, th, &v)
		save(t, name, b, err)
	}
	badges := func(name string, bg Background, accent int, row ...Badge) {
		v := ranks[name]
		v.Badges = row
		b, err := r.Rank(ctx, Theme{Accent: rgb(accent), Background: bg}, &v)
		save(t, "badges-"+strconv.Itoa(len(row))+"-"+strings.TrimPrefix(name, "rank-")+"-"+string(bg), b, err)
	}
	all := sampleBadges()
	badges("rank-zero", BackgroundGlow, 0x6d7cff)
	badges("rank-idle-plain", BackgroundGlow, 0x6d7cff, all[0])
	badges("rank-emoji", BackgroundAurora, 0xb5e33b, all[0])
	badges("rank-typical", BackgroundWaves, 0x3498db, Badge{IconBug, "1 fixed", "1"})
	badges("rank-idle", BackgroundRings, 0x6d7cff, Badge{IconClock, "2 years", "2"}, Badge{IconBug, "3 fixed", "3"})
	badges("rank-first", BackgroundLines, 0xa66bff, Badge{IconClock, "10 years", "10"}, Badge{IconAnswer, "1,204 helped", "1,204"}, Badge{IconBug, "118 fixed", "118"})
	badges("rank-long", BackgroundDots, 0xff6fb5, all...)
	badges("rank-cjk", BackgroundWaves, 0x14b8a6, Badge{IconClock, "3 ans sur le serveur", "3"}, Badge{IconAnswer, "1 204 personnes aidées", "1 204"}, Badge{IconBug, "18 corrigés", "18"})
	typical := ranks["rank-typical"]
	for _, bg := range allBuiltins() {
		b, err := r.Rank(ctx, Theme{Accent: th.Accent, Background: bg}, &typical)
		save(t, "bg-"+string(bg), b, err)
	}
	for n, c := range map[string]int{"red": 0xff4d5e, "teal": 0x14b8a6, "black": 0, "yellow": 0xffe600} {
		b, err := r.Rank(ctx, Theme{Accent: rgb(c), Background: BackgroundAurora}, &typical)
		save(t, "accent-"+n, b, err)
	}
	page := Board{Title: "Leaderboard", LevelHead: "Level", XPHead: "XP", Rows: []Row{
		{Person: p("Juniper Vale", 2), Place: "1", Medal: 1, Level: "92", XP: "1,482,664", Progress: 0.81},
		{Person: p("桜庭ひなた", 4), Place: "2", Medal: 2, Level: "88", XP: "1,301,020", Progress: 0.33},
		{Person: p("𝓞𝓻𝓲𝓸𝓷 ★", 8), Place: "3", Medal: 3, Level: "80", XP: "984,310", Progress: 0.6},
		{Person: p("Bartholomew Wintergreen-Ashworth", 3), Place: "4", Level: "71", XP: "702,118", Progress: 0.12},
		{Person: p("نور الهدى", 5), Place: "5", Level: "66", XP: "566,942", Progress: 0.7},
		{Person: p("Marlowe", 1), Place: "6", Level: "45", XP: "165,071", Progress: 0.39, Self: true},
		{Person: p("🦊 Pip", 0), Place: "7", Level: "41", XP: "139,870", Progress: 0.95},
		{Person: p("Дмитрий", 11), Place: "7", Level: "41", XP: "139,870", Progress: 0.95},
		{Person: p("น้ำฝน ใจดี", 12), Place: "9", Level: "38", XP: "112,400", Progress: 0.05},
		{Person: p("Z̸̡̢̛͓̳̟͇̆̎̓͘͝a̷̧̛̮̲͚͒͋̌̑͜l̶͉̃g̴̝̎o", 0), Place: "10", Level: "35", XP: "90,551", Progress: 0.5},
	}}
	b, err := r.Board(ctx, th, &page)
	save(t, "board-first", b, err)
	three := Board{Title: page.Title, LevelHead: "Level", XPHead: "XP", Rows: []Row{page.Rows[3], page.Rows[5], page.Rows[8]}}
	for i := range three.Rows {
		three.Rows[i].Place = []string{"12,341", "12,342", "12,343"}[i]
		three.Rows[i].XP, three.Rows[i].Level = "20", "0"
	}
	b, err = r.Board(ctx, th, &three)
	save(t, "board-three", b, err)
	week := Board{Title: "This week", LevelHead: page.LevelHead, XPHead: page.XPHead}
	for i, from := range []int{5, 0, 8, 1, 6, 3, 9, 4, 7, 2} {
		r := page.Rows[from]
		r.Place, r.Medal = strconv.Itoa(i+1), 0
		if i < 3 {
			r.Medal = i + 1
		}
		r.XP = []string{"4,820", "4,115", "3,960", "2,480", "1,240", "980", "615", "340", "60", "20"}[i]
		week.Rows = append(week.Rows, r)
	}
	b, err = r.Board(ctx, th, &week)
	save(t, "board-week", b, err)
	big := page
	big.Rows = append([]Row(nil), page.Rows...)
	for i := range big.Rows {
		big.Rows[i].XP, big.Rows[i].Level = "1,000,000,000", "838"
	}
	b, err = r.Board(ctx, Theme{Accent: rgb(0x14b8a6), Background: BackgroundWaves}, &big)
	save(t, "board-max", b, err)
	// A bright sunset over hills.
	photo := paint(1600, 1000, 1, func(x, y float64) color.RGBA {
		sky := mix(rgb(0x4a90d9), rgb(0xffd9a0), min(y/620, 1))
		if d := math.Hypot(x-1150, y-430); d < 90 {
			sky = rgb(0xfffbe8)
		}
		for i, top := range []float64{520, 640, 780} {
			if y > top+60*math.Sin(x/(170-30*float64(i))+float64(i)*2)+20*math.Sin(x/37) {
				sky = mix(rgb(0x7fae8c), rgb(0x1d4a3a), float64(i)/2)
			}
		}
		return sky
	})
	cu := Theme{Accent: rgb(0xff4d5e), Background: BackgroundCustom, Custom: func(context.Context) (image.Image, error) { return photo, nil }, CustomID: 1}
	b, err = r.Board(ctx, cu, &page)
	save(t, "board-custom", b, err)
	b, err = r.Rank(ctx, cu, &typical)
	save(t, "rank-custom", b, err)
	badged := typical
	badged.Badges = all
	snow := cu
	snow.CustomID, snow.Custom = 2, func(context.Context) (image.Image, error) {
		return paint(300, 300, 1, func(float64, float64) color.RGBA { return rgb(0xffffff) }), nil
	}
	for _, c := range append([]namedColor{{"server", 0x6d7cff}}, memberColors()...) {
		looks := map[string]Theme{"image": cu, "white-image": snow}
		for _, bg := range allBuiltins() {
			looks[string(bg)] = Theme{Background: bg}
		}
		for name, look := range looks {
			look.Accent = rgb(c.rgb)
			b, err = r.Rank(ctx, look, &typical)
			save(t, "style-"+name+"-"+c.name, b, err)
			b, err = r.Rank(ctx, look, &badged)
			save(t, "badged-"+name+"-"+c.name, b, err)
		}
	}
}

func benchAvatar(b *testing.B) *image.RGBA { b.Helper(); return genAvatar(3, BoardAvatarPx) }

func BenchmarkRank(b *testing.B) {
	for n := range 4 {
		b.Run(strconv.Itoa(n)+" badges", func(b *testing.B) { benchmarkRank(b, sampleBadges()[:n]) })
	}
}

func benchmarkRank(b *testing.B, badges []Badge) {
	b.Helper()
	r := NewRenderer()
	th := Theme{Accent: rgb(0x6d7cff), Background: BackgroundGlow}
	v := Rank{Person: Person{Name: "Juniper Vale", Avatar: genAvatar(2, AvatarPx)}, Place: "#1", Medal: 1, Level: "Level 92", Progress: 0.8, Into: "38,204 / 47,020 XP", Total: "1,482,664 XP", Week: "9,310 XP this week", Role: "Veteran", Badges: badges}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := r.Rank(b.Context(), th, &v); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBoard(b *testing.B) {
	r := NewRenderer()
	th := Theme{Accent: rgb(0x6d7cff), Background: BackgroundGlow}
	v := Board{Title: "Leaderboard", LevelHead: "Level", XPHead: "XP"}
	for i := range MaxRows {
		v.Rows = append(v.Rows, Row{Person: Person{Name: "桜庭ひなた Vale", Avatar: benchAvatar(b)}, Place: "12", Medal: max(0, 3-i), Level: "88", XP: "1,482,664", Progress: 0.7})
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := r.Board(b.Context(), th, &v); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBackground: what the first rank card on a background takes besides.
func BenchmarkBackground(b *testing.B) {
	for _, bg := range allBuiltins() {
		b.Run(string(bg), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				builtin(bg, rgb(0x6d7cff), pixels(cardWidth), pixels(badgedHeight), Scale)
			}
		})
	}
}
