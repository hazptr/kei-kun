package levels

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/cardlook"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The custom IDs of the Style button and its menus: cards posted long ago carry them.
const (
	styleID      = "/levels/style"
	backgroundID = "/levels/style/background"
	colorID      = "/levels/style/color"
)

// customIDs are the custom IDs of the buttons and menus in rows, in order.
func customIDs(rows []discord.LayoutComponent) []string {
	var out []string
	for _, l := range rows {
		if row, ok := l.(discord.ActionRowComponent); ok {
			for _, c := range row.Components {
				if in, ok := c.(discord.InteractiveComponent); ok {
					out = append(out, in.GetCustomID())
				}
			}
		}
	}
	return out
}

// menusOf reads the menus under a card of one's own: each one's entries by label, the selected one in
// brackets.
func menusOf(t *testing.T, a answered) (backgrounds, colors string) {
	t.Helper()
	if ids := fmt.Sprint(customIDs(a.comps)); ids != fmt.Sprint([]string{backgroundID, colorID}) {
		t.Fatalf("controls %s, want the two menus", ids)
	}
	read := func(l discord.LayoutComponent) string {
		row, _ := l.(discord.ActionRowComponent)
		m, ok := row.Components[0].(discord.StringSelectMenuComponent)
		if !ok {
			t.Fatalf("%+v is no menu", l)
		}
		labels := make([]string, len(m.Options))
		for i, o := range m.Options {
			labels[i] = o.Label
			if o.Default {
				labels[i] = "[" + o.Label + "]"
			}
		}
		return strings.Join(labels, " ")
	}
	return read(a.comps[0]), read(a.comps[1])
}

// TestStyleLadder: what a member has at each level, and what the line above their card says comes next.
func TestStyleLadder(t *testing.T) {
	t.Parallel()
	p := i18ntest.Catalog(t).Printer()
	names := func(options []styleOption) string {
		out := make([]string, len(options))
		for i, o := range options {
			out[i] = o.name
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		level                     int
		backgrounds, colors, next string
	}{
		{0, " plain glow", " blue green red", "Next: Waves, Teal at level 1"},
		{1, " plain glow waves", " blue green red teal", "Next: Pink at level 2"},
		{2, " plain glow waves", " blue green red teal pink", "Next: Rings, Violet at level 3"},
		{3, " plain glow waves rings", " blue green red teal pink violet", "Next: Aurora, Lime at level 5"},
		{4, " plain glow waves rings", " blue green red teal pink violet", "Next: Aurora, Lime at level 5"},
		{5, " plain glow waves rings aurora", " blue green red teal pink violet lime", "Next: Dots at level 10"},
		{10, " plain glow waves rings aurora dots", " blue green red teal pink violet lime", "Next: Blossom at level 15"},
		{15, " plain glow waves rings aurora dots", " blue green red teal pink violet lime blossom", "Next: Lines at level 20"},
		{20, " plain glow waves rings aurora dots lines", " blue green red teal pink violet lime blossom", ""},
		{MaxLevel, " plain glow waves rings aurora dots lines", " blue green red teal pink violet lime blossom", ""},
	} {
		b, k := names(unlocked(styleBackgrounds(), c.level)), names(unlocked(styleColors(), c.level))
		if b != c.backgrounds || k != c.colors {
			t.Errorf("level %d: %q and %q, want %q and %q", c.level, b, k, c.backgrounds, c.colors)
		}
		if got := nextLine(p, c.level); got != c.next {
			t.Errorf("level %d: %q, want %q", c.level, got, c.next)
		}
	}
}

// TestStyleOver: a card is drawn in what the member picked and has at their level, else in the
// server's look, an uploaded image included.
func TestStyleOver(t *testing.T) {
	t.Parallel()
	server := cardlook.Look{Accent: 0x123456, Background: card.BackgroundCustom, HasImage: true, ImageRev: 3, Version: 2}
	with := func(bg card.Background, accent int) cardlook.Look {
		l := server
		l.Background, l.Accent = bg, accent
		return l
	}
	for _, c := range []struct {
		name  string
		style style
		level int
		want  cardlook.Look
	}{
		{"nothing picked", style{}, 50, server},
		{"a color on the server's image", style{color: "red"}, 0, with(card.BackgroundCustom, 0xff5a67)},
		{"a background in the server's color", style{background: "plain"}, 0, with(card.BackgroundPlain, 0x123456)},
		{"both", style{"lines", "blossom"}, 20, with(card.BackgroundLines, 0xffc2dc)},
		{"a lowered level", style{"lines", "blossom"}, 19, with(card.BackgroundCustom, 0xffc2dc)},
		{"lowered further", style{"lines", "blossom"}, 0, server},
		{"names of another version", style{"stars", "gold"}, MaxLevel, server},
		{"custom is no pick", style{background: "custom"}, MaxLevel, server},
	} {
		if got := c.style.over(server, c.level); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestStylePicker: Style answers whoever presses it, under a posted card of another member's too, with
// their own card and the menus of what they have. A pick is drawn at once and stays, on /rank whoever
// asks for them; the leaderboard keeps the server's look.
func TestStylePicker(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().Now, maxHeld)
	h.db.setXP(member1, Cum(5))
	h.db.setXP(member2, 40)
	e := newRankEnv(t, h)
	theme := func() card.Theme {
		t.Helper()
		_, _, themes := h.draw.take()
		if len(themes) != 1 {
			t.Fatalf("%d cards drawn, want one", len(themes))
		}
		return themes[0]
	}

	private := e.run(rankCall{by: member1, perms: permSend})
	if ids := customIDs(private.comps); len(ids) != 2 || ids[0] != styleID || ids[1] != postheretest.Button(private.comps) {
		t.Errorf("under a private card: %q, want Style and Post here", ids)
	}
	posted := e.run(rankCall{by: member1, perms: permSend, public: true})
	if ids := fmt.Sprint(customIDs(posted.comps)); ids != "["+styleID+"]" {
		t.Errorf("under a posted card: %s, want Style", ids)
	}

	a, updated := e.press(boardPress{by: member2, id: styleID})
	if updated || !a.ephemeral || rankOf(t, a).Total != "40 XP" || a.content != "Next: Waves, Teal at level 1" {
		t.Errorf("another member's press: %+v, want their own card, ephemeral", a)
	}
	if b, c := menusOf(t, a); b != "[Server background] Plain Glow" || c != "[Server color] Blue Green Red" {
		t.Errorf("menus %q and %q", b, c)
	}

	a, _ = e.press(boardPress{by: member1, id: styleID, ephemeral: true})
	if b, c := menusOf(t, a); b != "[Server background] Plain Glow Waves Rings Aurora" ||
		c != "[Server color] Blue Green Red Teal Pink Violet Lime" || a.content != "Next: Dots at level 10" {
		t.Errorf("level 5: %q and %q under %q", b, c, a.content)
	}
	a, updated = e.press(boardPress{by: member1, id: backgroundID, pick: "aurora", ephemeral: true})
	if b, c := menusOf(t, a); !updated || !strings.Contains(b, "[Aurora]") || !strings.Contains(c, "[Server color]") || a.rank == nil {
		t.Errorf("after a pick: %+v, want the card in place, Aurora selected", a)
	}
	a, _ = e.press(boardPress{by: member1, id: colorID, pick: "lime", ephemeral: true})
	if b, c := menusOf(t, a); !strings.Contains(b, "[Aurora]") || !strings.Contains(c, "[Lime]") {
		t.Errorf("after both: %q and %q", b, c)
	}

	h.cards.mu.Lock()
	h.cards.l.Background = card.BackgroundRings
	h.cards.mu.Unlock()
	drawn := func(target snowflake.ID) card.Theme {
		t.Helper()
		who := rankMember{}
		who.person.ID = target
		v, err := h.m.readRank(t.Context(), &who)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.m.cards.rank(t.Context(), i18ntest.Catalog(t).Printer(), &v); err != nil {
			t.Fatal(err)
		}
		return theme()
	}
	if th := drawn(member1); th.Background != card.BackgroundAurora || th.Accent != rgbOf(0xb5e33b) {
		t.Errorf("their card drawn in %+v, want Aurora and Lime", th)
	}
	if th := drawn(member2); th.Background != card.BackgroundRings || th.Accent != rgbOf(cardlook.Default().Accent) {
		t.Errorf("a card without picks drawn in %+v, want the server's look of now", th)
	}
	if _, err := h.m.cards.board(t.Context(), i18ntest.Catalog(t).Printer(), &LeaderboardView{Invoker: member1}); err != nil {
		t.Fatal(err)
	}
	if th := theme(); th.Background != card.BackgroundRings || th.Accent != rgbOf(cardlook.Default().Accent) {
		t.Errorf("the leaderboard drawn in %+v, want the server's look", th)
	}

	a, _ = e.press(boardPress{by: member1, id: backgroundID, pick: optServer, ephemeral: true})
	if b, c := menusOf(t, a); !strings.Contains(b, "[Server background]") || !strings.Contains(c, "[Lime]") {
		t.Errorf("back to the server's background: %q and %q", b, c)
	}
}

// TestStyleRefused: a menu opened before the level was lowered, a name no version has and a member
// without XP save nothing; the menus come back with what there is. A lowered level hides a pick, which
// is back with the level.
func TestStyleRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().Now, maxHeld)
	h.db.setXP(member1, Cum(10))
	e := newRankEnv(t, h)
	pick := func(id, name string) answered {
		a, updated := e.press(boardPress{by: member1, id: id, pick: name, ephemeral: true})
		if !updated {
			t.Errorf("%s: a new message, want the same one", name)
		}
		return a
	}
	pick(backgroundID, "dots")
	h.db.setXP(member1, Cum(5))
	const five = "[Server background] Plain Glow Waves Rings Aurora"
	if b, _ := menusOf(t, pick(colorID, "blossom")); b != five || h.db.styles[member1] != (style{background: "dots"}) {
		t.Errorf("a stale menu: %q, stored %+v", b, h.db.styles[member1])
	}
	for _, name := range []string{"lines", "stars", "custom", "Dots"} {
		if b, _ := menusOf(t, pick(backgroundID, name)); b != five || h.db.styles[member1].background != "dots" {
			t.Errorf("%s: %q, stored %+v", name, b, h.db.styles[member1])
		}
	}
	h.db.setXP(member1, Cum(10))
	if b, _ := menusOf(t, pick(colorID, "red")); !strings.HasSuffix(b, "[Dots]") {
		t.Errorf("the level back: %q, want Dots selected", b)
	}

	h.db.setXP(member1, 0)
	a := pick(backgroundID, "plain")
	if a.rank != nil || a.content != "No XP yet." || len(a.comps) != 0 || h.db.styles[member1].background != "dots" {
		t.Errorf("all XP taken: %+v, stored %+v", a, h.db.styles[member1])
	}
	if a, updated := e.press(boardPress{by: member3, id: styleID}); updated || !a.ephemeral || a.rank != nil || a.content != "No XP yet." {
		t.Errorf("Style without XP: %+v", a)
	}

	h.db.setXP(member1, 40)
	h.db.fail(faultBefore)
	if a, updated := e.press(boardPress{by: member1, id: colorID, pick: "blue", ephemeral: true}); updated || !a.ephemeral || a.rank != nil || a.content == "" {
		t.Errorf("a pick that isn't saved: %+v, want an error", a)
	}
}

// TestStyleQuickPicks: a pick made while the card of the one before is still being drawn waits for it, so
// the card sent last shows both picks.
func TestStyleQuickPicks(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, enabled(), newClock().Now, maxHeld)
		h.db.setXP(member1, Cum(5))
		e := newRankEnv(t, h)
		h.draw.hold = make(chan struct{})
		var wg sync.WaitGroup
		for _, p := range []boardPress{
			{by: member1, id: backgroundID, pick: "waves", ephemeral: true},
			{by: member1, id: backgroundID, pick: "aurora", ephemeral: true},
			{by: member1, id: colorID, pick: "lime", ephemeral: true},
		} {
			ev, _ := e.pressed(p)
			wg.Go(func() { e.host.OnEvent(ev) })
			synctest.Wait()
		}
		if got := h.db.styles[member1]; got != (style{"aurora", "lime"}) {
			t.Errorf("stored while the first is drawn: %+v, want all picks", got)
		}
		for want := 1; want <= 3; want++ {
			h.draw.hold <- struct{}{}
			synctest.Wait()
			if got := len(h.rest.Edits()); got != want {
				t.Fatalf("%d cards sent after %d were drawn", got, want)
			}
		}
		wg.Wait()
		_, _, themes := h.draw.take()
		for i, th := range themes {
			if i > 0 && (th.Background != card.BackgroundAurora || th.Accent != rgbOf(0xb5e33b)) {
				t.Errorf("card %d drawn in %+v, want Aurora and Lime", i+1, th)
			}
		}
		if b, c := menusOf(t, answered{comps: *h.rest.Edits()[2].Components}); !strings.Contains(b, "[Aurora]") || !strings.Contains(c, "[Lime]") {
			t.Errorf("the last card's menus: %q and %q", b, c)
		}
	})
}

// TestStylePseudo: the picker's own texts come from the catalog in en-XA.
func TestStylePseudo(t *testing.T) {
	t.Parallel()
	h := newHarnessIn(t, enabled(), newClock().Now, maxHeld, i18ntest.Pseudo(t))
	p := i18ntest.Pseudo(t)
	h.db.setXP(member1, Cum(2))
	a, _ := newRankEnv(t, h).press(boardPress{by: member1, id: styleID})
	i18ntest.NoEnglish(t, a.content)
	i18ntest.NoEnglish(t, p.Text(msgStyleButton()), p.Text(msgStyleBackground()), p.Text(msgStyleColor()))
	for _, o := range append(styleBackgrounds(), styleColors()...) {
		i18ntest.NoEnglish(t, p.Text(o.label))
	}
}

// storedStyle is user's row: their XP, messages and picks, NULL as "-".
func storedStyle(t *testing.T, pool *pgxpool.Pool, user snowflake.ID) (xp, messages int64, look string) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT xp, messages, COALESCE(background, '-') || ' ' || COALESCE(color, '-') FROM xp WHERE guild_id = $1 AND user_id = $2`,
		db.ID64(discordtest.GuildID), db.ID64(user)).Scan(&xp, &messages, &look); err != nil {
		t.Fatal(err)
	}
	return xp, messages, look
}

// TestStyleBeforeFirstSave: a member whose first XP is still in memory picks a look: it is kept, and the
// save adds their XP to the row the pick made, once. A member who leaves with such a row is marked.
func TestStyleBeforeFirstSave(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := pgModule(t, pool, discordtest.GuildID, newClock())
	h.set.update(func(s *Settings) { s.XPMin, s.XPMax = award1, award1 })
	e := newRankEnv(t, h)
	h.say(t, member1, chanA)
	a, _ := e.press(boardPress{by: member1, id: backgroundID, pick: "glow", ephemeral: true})
	if b, _ := menusOf(t, a); b != "Server background Plain [Glow]" {
		t.Errorf("menu %q, want Glow selected", b)
	}
	if xp, n, look := storedStyle(t, pool, member1); xp != 0 || n != 0 || look != "glow -" {
		t.Errorf("before the save: %d XP, %d messages, %q", xp, n, look)
	}
	e.press(boardPress{by: member1, id: colorID, pick: "red", ephemeral: true})
	if a := e.run(rankCall{by: member2, perms: permSend, target: member1, member: true}); rankOf(t, a).Total != fmt.Sprintf("%d XP", award1) || a.rank.Place != "" {
		t.Errorf("their card: %+v, want the unsaved award, not ranked", a.rank)
	}
	h.flushed(t)
	if xp, n, look := storedStyle(t, pool, member1); xp != award1 || n != 1 || look != "glow red" {
		t.Errorf("after the save: %d XP, %d messages, %q", xp, n, look)
	}
	e.press(boardPress{by: member1, id: colorID, pick: optServer, ephemeral: true})
	if _, _, look := storedStyle(t, pool, member1); look != "glow -" {
		t.Errorf("back to the server's color: %q", look)
	}

	h.say(t, member2, chanA)
	e.press(boardPress{by: member2, id: colorID, pick: "blue", ephemeral: true})
	if n, err := h.m.members.markLeft(t.Context(), []snowflake.ID{member2}); err != nil || n != 1 {
		t.Errorf("left: %d rows, %v", n, err)
	}
}

// TestStyleKept: /xp, leaving, coming back and other servers leave a pick alone, and a pick leaves the
// week and the XP alone.
func TestStyleKept(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	h := changeHarness(t, pool)
	putWeek(t, pool, member1, weekRow{5000, sundaysWeek(), 1220})
	exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp) VALUES ($1, $2, 7)`, db.ID64(otherGuild), db.ID64(member1))
	s := pgStyles{pool: pool, guild: discordtest.GuildID}
	if got, err := s.pickBackground(t.Context(), member1, "waves"); err != nil || got != (style{background: "waves"}) {
		t.Errorf("background: %+v, %v", got, err)
	}
	if got, err := s.pickColor(t.Context(), member1, "teal"); err != nil || got != (style{"waves", "teal"}) {
		t.Errorf("color: %+v, %v", got, err)
	}
	if got := storedWeek(t, pool, member1); got != (weekRow{5000, sundaysWeek(), 1220}) {
		t.Errorf("after the picks: %+v", got)
	}
	h.change(t, edit(member1, XPRemove, 5000))
	h.change(t, edit(member1, XPAdd, 300))
	if xp, _, look := storedStyle(t, pool, member1); xp != 300 || look != "waves teal" {
		t.Errorf("after /xp: %d XP, %q", xp, look)
	}
	kept := func(after string) {
		t.Helper()
		if _, _, look := storedStyle(t, pool, member1); look != "waves teal" {
			t.Errorf("after %s: %q", after, look)
		}
	}
	left := func() {
		t.Helper()
		if n, err := h.m.members.markLeft(t.Context(), []snowflake.ID{member1}); err != nil || n != 1 {
			t.Errorf("left: %d rows, %v", n, err)
		}
		kept("leaving")
	}
	left()
	if _, err := h.m.members.rejoin(t.Context(), member1); err != nil {
		t.Error(err)
	}
	kept("rejoining")
	left()
	if n, _, err := h.m.members.markBack(t.Context(), []snowflake.ID{member1}); err != nil || n != 1 {
		t.Errorf("back: %d rows, %v", n, err)
	}
	kept("the check that finds them back")
	var other *string
	if err := pool.QueryRow(t.Context(), `SELECT background FROM xp WHERE guild_id = $1`, db.ID64(otherGuild)).Scan(&other); err != nil || other != nil {
		t.Errorf("another server's row: %v, %v", other, err)
	}
	if row, ok, err := (pgRank{pool: pool, guild: discordtest.GuildID}).rank(t.Context(), member1, sundaysWeek()); err != nil || !ok || row.style != (style{"waves", "teal"}) {
		t.Errorf("read: %+v, %v, %v", row, ok, err)
	}
}

// TestStyleImport: the import changes a member's XP and leaves their pick alone. In a server of its own,
// as importOf says.
func TestStyleImport(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	guild := snowflake.ID(1215000000000000060)
	exec(t, pool, `INSERT INTO xp (guild_id, user_id, xp, background, color) VALUES ($1, $2, 9, 'waves', 'teal')`, db.ID64(guild), db.ID64(impMember))
	if rep := importOf(t, pool, guild, amariDoc(guild, "", amari(0, 1655)), ImportOptions{Actor: staffUser}); !rep.Written || rep.Change != 1 {
		t.Errorf("import %+v, want one changed", rep)
	}
	var look string
	if err := pool.QueryRow(t.Context(), `SELECT background || ' ' || color FROM xp WHERE guild_id = $1`, db.ID64(guild)).Scan(&look); err != nil || look != "waves teal" {
		t.Errorf("after the import: %q, %v", look, err)
	}
}

// TestStyleRace: members pick while they chat, saves fail or land without an answer, and staff give XP:
// every pick answered is the one stored, and the XP is exact.
func TestStyleRace(t *testing.T) {
	t.Parallel()
	pool, clk := testdb.Pool(t), newClock()
	h, other := pgModule(t, pool, discordtest.GuildID, clk), pgModule(t, pool, discordtest.GuildID, clk)
	h.set.update(func(s *Settings) { s.XPMin, s.XPMax, s.Cooldown = award1, award1, 0 })
	saves := 0 // the one saving goroutine's
	h.m.db = &flakyFlush{
		flushDB: h.m.db,
		before: func() error {
			saves++
			if saves%5 == 0 {
				return errDown
			}
			return nil
		},
		after: func() error {
			if saves%3 == 0 {
				return errDown
			}
			return nil
		},
	}
	users := []snowflake.ID{member1, member2, member3}
	const rounds, gifts = 19, 5 // the last picks are the first of each three
	var wg sync.WaitGroup
	for _, u := range users {
		wg.Go(func() {
			for range rounds {
				h.say(t, u, chanA)
			}
		})
		wg.Go(func() {
			for range gifts {
				if _, err := other.m.changeXP(t.Context(), edit(u, XPAdd, 7)); err != nil {
					t.Error(err)
				}
			}
		})
		picks := func(save func(context.Context, snowflake.ID, string) (style, error), names []string, of func(style) string) {
			for i := range rounds {
				name := names[i%len(names)]
				if got, err := save(t.Context(), u, name); err != nil || of(got) != name {
					t.Errorf("picked %q: %+v, %v", name, got, err)
				}
			}
		}
		wg.Go(func() {
			picks(h.m.styles.pickBackground, []string{"glow", "", "plain"}, func(s style) string { return s.background })
		})
		wg.Go(func() {
			picks(h.m.styles.pickColor, []string{"red", "", "blue"}, func(s style) string { return s.color })
		})
	}
	wg.Go(func() {
		for range rounds {
			h.flushed(t)
		}
	})
	wg.Wait()
	for h.m.kept != nil || h.m.buf.unsavedMembers() > 0 {
		h.flushed(t)
	}
	for _, u := range users {
		if xp, n, look := storedStyle(t, pool, u); xp != rounds*award1+gifts*7 || n != rounds || look != "glow red" {
			t.Errorf("%d XP, %d messages, %q; want %d, %d and the last picks", xp, n, look, rounds*award1+gifts*7, rounds)
		}
	}
}
