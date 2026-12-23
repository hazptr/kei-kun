package levels

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"net/http"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/levels/internal/card"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestRewardHeld: the reward role of the highest level the member holds, the higher role of two at
// one level; a role they don't hold or that is gone from the server doesn't count.
func TestRewardHeld(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	rewards, err := h.m.roles.rewards(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		held []snowflake.ID
		want snowflake.ID
	}{
		{nil, 0},
		{[]snowflake.ID{rFree}, 0},
		{[]snowflake.ID{rGone}, 0},
		{[]snowflake.ID{rLow, rLow2}, rLow2},
		{[]snowflake.ID{rLow2, rLow}, rLow2},
		{[]snowflake.ID{rMid, rLow, rGone}, rMid},
	} {
		role, ok := h.m.rewardHeld(rewards, c.held)
		if role.ID != c.want || ok != (c.want != 0) {
			t.Errorf("holding %v: %d, %v; want %d", c.held, role.ID, ok, c.want)
		}
	}
}

// TestLeaderboardNames: a row is named as people.Resolver names the member, with their username
// from the member cache behind it, and by ID when unknown; its avatar is fetched at the board's
// size, a member without one drawn without; the invoker's row is marked, the podium has medals.
func TestLeaderboardNames(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	for i, m := range []snowflake.ID{member1, member2, member3, member4} {
		h.db.setXP(m, int64(400-100*i))
	}
	h.people.set(people.Person{ID: member1, Name: "Marlowe", Avatar: "avatars/1/aa"})
	h.people.set(people.Person{ID: member2, Name: "Juniper Vale"})
	h.client.Caches.AddMember(discord.Member{GuildID: discordtest.GuildID, User: discord.User{ID: member1, Username: "marlowe_1"}})
	a := newRankEnv(t, h).board(boardCall{by: member2, perms: permSend})
	pg := pageOf(t, a)
	if fmt.Sprint(pg.users) != fmt.Sprint([]snowflake.ID{member1, member2, member3, member4}) {
		t.Fatalf("users %v", pg.users)
	}
	rows := a.board.Rows
	if rows[0].Name != "Marlowe" || rows[0].Username != "marlowe_1" || rows[0].Avatar == nil || rows[0].Self {
		t.Errorf("first row %+v", rows[0])
	}
	if rows[1].Name != "Juniper Vale" || rows[1].Avatar != nil || !rows[1].Self {
		t.Errorf("second row %+v, want the invoker's marked, without an avatar", rows[1])
	}
	if rows[2].Name != member3.String() {
		t.Errorf("an unknown member is %q, want the ID", rows[2].Name)
	}
	if rows[0].Medal != 1 || rows[1].Medal != 2 || rows[2].Medal != 3 || rows[3].Medal != 0 {
		t.Errorf("medals %d %d %d %d, want 1 2 3 0", rows[0].Medal, rows[1].Medal, rows[2].Medal, rows[3].Medal)
	}
	if got := h.cdn.asked(); len(got) != 1 || got[0] != "https://cdn.discordapp.com/avatars/1/aa.png?size=64" {
		t.Errorf("fetched %q", got)
	}
}

// TestLeaderboardMember: picking a member under a page answers whoever picked with that member's
// rank card under their mention, ephemeral, that mention alone allowed, leaving the page alone; from the
// cache with their reward role, else as people.Resolver knows them; one without XP says so, and a
// value that names no member is an error.
func TestLeaderboardMember(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	h.db.setXP(member1, 5000)
	h.db.setXP(member2, 300)
	h.client.Caches.AddMember(discord.Member{
		GuildID: discordtest.GuildID, User: discord.User{ID: member1, Username: "marlowe"}, RoleIDs: []snowflake.ID{rFree, rLow},
	})
	h.client.Caches.AddRole(discord.Role{ID: rLow, GuildID: discordtest.GuildID, Name: "Regular", Color: 0x2ecc71, Position: 1})
	h.people.set(people.Person{ID: member2, Name: "Juniper Vale", Left: true})
	e := newRankEnv(t, h)
	pick := func(id string) (answered, bool) {
		return e.press(boardPress{by: member5, id: "/levels/lb-member", pick: id})
	}
	a, updated := pick(member1.String())
	if updated || !a.ephemeral || a.content != discord.UserMention(member1) || a.mentioned != member1 {
		t.Errorf("answer %+v, want a new ephemeral message naming the member, their mention allowed", a)
	}
	if r := rankOf(t, a); r.Name != "marlowe" || r.Role != "Regular" || r.RoleColor != 0x2ecc71 || r.Total != "5,000 XP" ||
		!strings.HasSuffix(a.alt, ", role Regular") {
		t.Errorf("card %+v described as %q", r, a.alt)
	}
	if a, _ = pick(member2.String()); rankOf(t, a).Name != "Juniper Vale" || a.rank.Role != "" {
		t.Errorf("not cached: %+v", a.rank)
	}
	if a, _ = pick(member3.String()); a.rank != nil || a.content != "No XP yet." || !a.ephemeral || a.mentioned != 0 {
		t.Errorf("no XP: %+v", a)
	}
	for _, id := range []string{"0", "x"} {
		if a, _ = pick(id); a.rank != nil || !a.ephemeral || a.content == "" {
			t.Errorf("value %q: %+v, want the host's error", id, a)
		}
	}
}

// TestCardFails: a public card that can't be drawn, or whose edit fails, keeps the channel's slot:
// the error is in the channel. One whose deferral fails posted nothing and gives the slot back.
func TestCardFails(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		fail func(h *harness)
		free bool
	}{
		{"draw", func(h *harness) { h.draw.fail(errors.New("out of ink")) }, false},
		{"send", func(h *harness) { h.rest.Fail(discordtest.MethodUpdateInteractionResponse, errors.New("lost")) }, false},
		{"defer", nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, enabled(), newClock().now, maxHeld)
			h.db.setXP(member1, 300)
			h.db.setXP(member2, 300)
			e := newRankEnv(t, h)
			if c.fail != nil {
				c.fail(h)
			}
			if a := e.run(rankCall{by: member1, perms: permSend, public: true, fail: c.fail == nil}); a.rank != nil {
				t.Fatalf("answer %+v, want no card", a)
			}
			if a := e.run(rankCall{by: member2, perms: permSend, public: true}); a.ephemeral == c.free {
				t.Errorf("then %+v, want the channel free %v", a, c.free)
			}
		})
	}
}

// TestCardLook: a card is drawn in the stored look, a custom background read for it.
func TestCardLook(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	h.db.setXP(member1, 300)
	e := newRankEnv(t, h)
	draw := func() card.Theme {
		t.Helper()
		v := RankView{Member: member1, Name: "n"}
		if _, err := h.m.cards.rank(t.Context(), i18ntest.Catalog(t).Printer(), &v); err != nil {
			t.Fatal(err)
		}
		_, _, themes := h.draw.take()
		return themes[0]
	}
	if th := draw(); th.Background != card.BackgroundGlow || th.Accent != rgbOf(defaultAccent) {
		t.Errorf("default theme %+v", th)
	}
	img, err := card.NormalizeBackground(t.Context(), plainPNG(300))
	if err != nil {
		t.Fatal(err)
	}
	_ = h.cards.saveImage(t.Context(), img)
	_ = h.cards.saveLook(t.Context(), 0, 0x0102ff, card.BackgroundCustom)
	th := draw()
	if th.Background != card.BackgroundCustom || th.CustomID != 1 || th.Accent.R != 1 || th.Accent.G != 2 || th.Accent.B != 0xff {
		t.Errorf("custom theme %+v", th)
	}
	if a := e.run(rankCall{by: member1, perms: permSend}); a.rank == nil {
		t.Errorf("answer %+v on a custom background", a)
	}
}

// TestCardLookRemoved: a card whose background is removed after its look was read is drawn in the
// look stored then; one that stays without its image fails.
func TestCardLookRemoved(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	_ = h.cards.saveImage(t.Context(), plainPNG(300))
	_ = h.cards.saveLook(t.Context(), 0, 1, card.BackgroundCustom)
	h.cdn.serve = func(*http.Request) (*http.Response, error) { // between the look and the drawing
		_, _ = h.cards.removeImage(t.Context())
		return pngAnswer(plainPNG(64)), nil
	}
	v := RankView{Member: member1, Name: "n", Avatar: "avatars/1/aa"}
	if _, err := h.m.cards.rank(t.Context(), i18ntest.Catalog(t).Printer(), &v); err != nil {
		t.Fatal(err)
	}
	if _, _, themes := h.draw.take(); len(themes) != 1 || themes[0].Background != defaultBackground {
		t.Errorf("drawn in %+v", themes)
	}
	h.draw.fail(errNoCardImage)
	if _, err := h.m.cards.rank(t.Context(), i18ntest.Catalog(t).Printer(), &v); !errors.Is(err, errNoCardImage) {
		t.Errorf("without an image throughout: %v", err)
	}
}

// TestCardsReal: the whole way with the real renderer: a rank card and a page come out as PNGs of
// the cards' size.
func TestCardsReal(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	h.m.cards.draw = card.NewRenderer()
	p := i18ntest.Catalog(t).Printer()
	rv := RankView{Member: member1, Name: "Marlowe", Avatar: "avatars/1/aa", Level: 5, Need: 100, Into: 40, Rank: 3}
	bv := LeaderboardView{Rows: []LeaderboardRow{{Rank: 1, Member: member1, Name: "Marlowe", Level: 3, XP: 500}}}
	rank, err := h.m.cards.rank(t.Context(), p, &rv)
	if err != nil {
		t.Fatal(err)
	}
	board, err := h.m.cards.board(t.Context(), p, &bv)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []*discord.File{rank, board} {
		cfg, format, err := image.DecodeConfig(f.Reader)
		if err != nil || format != "png" || cfg.Width != 840 {
			t.Errorf("%s: %s of %d×%d, %v", f.Name, format, cfg.Width, cfg.Height, err)
		}
	}
}

// TestCardsPostgres: the look over Postgres: the defaults without a row, custom refused without an
// image, a save on an outdated look refused, saves and uploads kept apart, every image a new revision, and removing the image in use
// going back to the default background. Another server's row doesn't show.
func TestCardsPostgres(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	c, other := pgCards{pool: pool, guild: discordtest.GuildID}, pgCards{pool: pool, guild: otherGuild}
	ctx := t.Context()
	want := func(name string, l cardLook) {
		t.Helper()
		if got, err := c.look(ctx); err != nil || got != l {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, l)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	want("no row", defaultLook())
	if err := c.saveLook(ctx, 0, 1, card.BackgroundCustom); !errors.Is(err, errNoCardImage) {
		t.Errorf("custom without a row: %v", err)
	}
	must(c.saveLook(ctx, 0, 0xffffff, card.BackgroundWaves))
	want("saved", cardLook{accent: 0xffffff, background: card.BackgroundWaves, version: 1})
	for _, bg := range []card.Background{card.BackgroundRings, card.BackgroundCustom} {
		if err := c.saveLook(ctx, 0, 1, bg); !errors.Is(err, errStaleLook) {
			t.Errorf("%s on an outdated look: %v", bg, err)
		}
	}
	if err := c.saveLook(ctx, 1, 1, card.BackgroundCustom); !errors.Is(err, errNoCardImage) {
		t.Errorf("custom without an image: %v", err)
	}
	if _, err := c.image(ctx); !errors.Is(err, errNoCardImage) {
		t.Errorf("no image: %v", err)
	}
	if removed, err := c.removeImage(ctx); err != nil || removed {
		t.Errorf("removed %v, %v without an image", removed, err)
	}
	must(c.saveImage(ctx, []byte("one")))
	want("uploaded", cardLook{accent: 0xffffff, background: card.BackgroundWaves, hasImage: true, imageRev: 1, version: 1})
	if err := c.saveLook(ctx, 0, 1, card.BackgroundCustom); !errors.Is(err, errStaleLook) {
		t.Errorf("the image on an outdated look: %v", err)
	}
	must(c.saveLook(ctx, 1, 0, card.BackgroundCustom))
	must(c.saveImage(ctx, []byte("two")))
	want("custom", cardLook{background: card.BackgroundCustom, hasImage: true, imageRev: 2, version: 2})
	if b, err := c.image(ctx); err != nil || !bytes.Equal(b, []byte("two")) {
		t.Errorf("image %q, %v", b, err)
	}
	if l, err := other.look(ctx); err != nil || l != defaultLook() {
		t.Errorf("another server: %+v, %v", l, err)
	}
	if removed, err := c.removeImage(ctx); err != nil || !removed {
		t.Errorf("removed %v, %v", removed, err)
	}
	want("removed", cardLook{background: defaultBackground, imageRev: 3, version: 2})
	must(other.saveImage(ctx, []byte("first")))
	if l, err := other.look(ctx); err != nil || l != (cardLook{accent: defaultAccent, background: defaultBackground, hasImage: true, imageRev: 1}) {
		t.Errorf("an image first: %+v, %v", l, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE level_cards SET background = 'custom' WHERE guild_id = $1`, db.ID64(discordtest.GuildID)); err == nil {
		t.Error("custom stored without an image")
	}
}

// TestBackgroundNames: the backgrounds on the wire are the drawer's.
func TestBackgroundNames(t *testing.T) {
	t.Parallel()
	for wire, drawn := range map[CardBackground]card.Background{
		CardPlain: card.BackgroundPlain, CardGlow: card.BackgroundGlow, CardAurora: card.BackgroundAurora,
		CardWaves: card.BackgroundWaves, CardRings: card.BackgroundRings, CardCustom: card.BackgroundCustom,
	} {
		if string(wire) != string(drawn) {
			t.Errorf("%q on the wire, %q drawn", wire, drawn)
		}
	}
}
