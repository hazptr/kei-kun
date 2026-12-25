package levels

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/cardlook"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/people"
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
	if got := h.avatars.asked(); len(got) != 1 || got[0] != fmt.Sprintf("avatars/1/aa@%d", card.BoardAvatarPx) {
		t.Errorf("asked for %q", got)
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
	if th := draw(); th.Background != card.BackgroundGlow || th.Accent != rgbOf(cardlook.Default().Accent) {
		t.Errorf("default theme %+v", th)
	}
	img, err := card.NormalizeBackground(t.Context(), plainPNG(300))
	if err != nil {
		t.Fatal(err)
	}
	_ = h.cards.SaveImage(t.Context(), img)
	_ = h.cards.Save(t.Context(), 0, 0x0102ff, card.BackgroundCustom)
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
	_ = h.cards.SaveImage(t.Context(), plainPNG(300))
	_ = h.cards.Save(t.Context(), 0, 1, card.BackgroundCustom)
	h.avatars.onGet = func() { _, _ = h.cards.RemoveImage(t.Context()) } // between the look and the drawing
	v := RankView{Member: member1, Name: "n", Avatar: "avatars/1/aa"}
	if _, err := h.m.cards.rank(t.Context(), i18ntest.Catalog(t).Printer(), &v); err != nil {
		t.Fatal(err)
	}
	if _, _, themes := h.draw.take(); len(themes) != 1 || themes[0].Background != cardlook.Default().Background {
		t.Errorf("drawn in %+v", themes)
	}
	h.draw.fail(cardlook.ErrNoImage)
	if _, err := h.m.cards.rank(t.Context(), i18ntest.Catalog(t).Printer(), &v); !errors.Is(err, cardlook.ErrNoImage) {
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
