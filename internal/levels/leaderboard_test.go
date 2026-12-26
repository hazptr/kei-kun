package levels

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/goldentest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// boardCall is one /leaderboard: by whom, in which channel with which permissions, in which
// client locale, leaderboard_answers Public or not.
type boardCall struct {
	by     snowflake.ID
	ch     snowflake.ID
	perms  discord.Permissions
	locale string
	public bool
	fail   bool // every response fails, as a lost interaction would
}

// noMentions fails unless am pings nobody.
func noMentions(t *testing.T, am *discord.AllowedMentions) {
	t.Helper()
	if am == nil || len(am.Parse) != 0 || len(am.Users) != 0 || len(am.Roles) != 0 || am.RepliedUser {
		t.Errorf("allowed mentions = %+v, want none", am)
	}
}

// board sends c and returns its answer.
func (e *rankEnv) board(c boardCall) answered {
	e.t.Helper()
	if c.ch == 0 {
		c.ch = chanA
	}
	if c.locale == "" {
		c.locale = "en-US"
	}
	e.h.set.Change(func(s *Settings) { s.LeaderboardAnswers = answersIn(c.public) })
	payload := fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","channel_id":"%d",
		"channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},"app_permissions":"%d",
		"member":{"user":%s,"roles":[],"joined_at":"2026-01-01T00:00:00Z","permissions":"%d"},"locale":%q,
		"data":{"type":1,"id":"5","name":"leaderboard","options":[]}}`,
		discordtest.GuildID, c.ch, c.ch, discordtest.GuildID, postheretest.CanWrite, userJSON(c.by, false), c.perms, c.locale)
	return e.slash(payload, c.fail)
}

// boardPress is a press of a page button, or a pick in its menu: by whom, its custom ID, on an
// ephemeral message or a public one, in which client locale.
type boardPress struct {
	by        snowflake.ID
	id        string
	pick      string // the menu's value; a button when ""
	ephemeral bool
	content   string // the message's text
	bare      bool   // the message has no image
	locale    string
	joined    string // the presser's joined_at: JSON, "" for this year
}

// press sends p and returns its answer: an update's when updated, else a new message's.
func (e *rankEnv) press(p boardPress) (a answered, updated bool) {
	e.t.Helper()
	ev, got := e.pressed(p)
	before := len(e.h.rest.Edits())
	e.host.OnEvent(ev)
	resp := got.All()
	if len(resp) != 1 {
		e.t.Fatalf("responses = %+v, want one", resp)
	}
	return e.answerSince(resp[0], e.h.rest.Edits()[before:]), resp[0].Type == discord.InteractionResponseTypeDeferredUpdateMessage
}

// pressed is p as Discord sends it, and what will have been answered.
func (e *rankEnv) pressed(p boardPress) (*events.InteractionCreate, *discordtest.Responses) {
	if p.locale == "" {
		p.locale = "en-US"
	}
	data := fmt.Sprintf(`{"component_type":2,"custom_id":%q}`, p.id)
	if p.pick != "" {
		data = fmt.Sprintf(`{"component_type":3,"custom_id":%q,"values":[%q]}`, p.id, p.pick)
	}
	files := `[{"id":"8","filename":"leaderboard.png","size":3,"url":"https://cdn.discordapp.com/x","proxy_url":"https://cdn.discordapp.com/x"}]`
	if p.bare {
		files = "[]"
	}
	flags := 0
	if p.ephemeral {
		flags = int(discord.MessageFlagEphemeral)
	}
	return discordtest.Interaction(e.h.client, fmt.Sprintf(`{"type":3,"id":"1","application_id":"2","token":"t",
		"guild_id":"%d","channel_id":"%d","channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},
		"member":{"user":%s,"roles":[],"joined_at":%s,"permissions":"%d"},"locale":%q,
		"message":{"id":"9","channel_id":"%d","type":20,"content":%q,"flags":%d,"attachments":%s,"timestamp":"2026-12-13T00:00:00Z",
			"author":{"id":"1","username":"kei-kun","bot":true},
			"components":[{"type":1,"components":[{"type":2,"style":2,"label":"Next","custom_id":%q}]}]},
		"data":%s}`,
		discordtest.GuildID, chanA, chanA, discordtest.GuildID, userJSON(p.by, false), cmp.Or(p.joined, `"2026-01-01T00:00:00Z"`), permSend, p.locale, chanA, p.content, flags, files,
		p.id, data))
}

// page is a leaderboard page as shown.
type page struct {
	title      string
	ranks      []int
	users      []snowflake.ID
	levels     []int
	xp         []int64
	prev, next discord.ButtonComponent
	other      discord.ButtonComponent // leads to the other leaderboard
}

func atoi(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(strings.ReplaceAll(s, ",", ""), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// pageOf reads an English page: the card's rows, each described in the alt text and offered in
// the menu, and the two buttons.
func pageOf(t *testing.T, a answered) page {
	t.Helper()
	if a.board == nil {
		t.Fatalf("answer %+v, want a leaderboard", a)
	}
	pg := page{title: a.board.Title}
	lines, options := strings.Split(a.alt, "\n"), menu(t, a.comps)
	if lines[0] != pg.title || len(lines) != 1+len(a.board.Rows) || len(options) != len(a.board.Rows) {
		t.Fatalf("alt %q, %d menu entries for %d rows", a.alt, len(options), len(a.board.Rows))
	}
	for i := range a.board.Rows {
		r := &a.board.Rows[i]
		user := snowflake.ID(r.Seed)
		pg.ranks = append(pg.ranks, int(atoi(t, r.Place)))
		pg.users = append(pg.users, user)
		pg.levels = append(pg.levels, int(atoi(t, r.Level)))
		pg.xp = append(pg.xp, atoi(t, r.XP))
		if want := fmt.Sprintf("#%s %s: Level %s, %s XP", r.Place, r.Name, r.Level, r.XP); lines[1+i] != want {
			t.Errorf("row %d described as %q, want %q", i, lines[1+i], want)
		}
		if options[i].Value != user.String() || options[i].Label != "#"+r.Place+" "+r.Name {
			t.Errorf("menu entry %d is %+v, want %s %s", i, options[i], r.Place, r.Name)
		}
	}
	pg.prev, pg.next, pg.other = buttons(t, a.comps)
	return pg
}

// menu are the entries of a page's menu of members.
func menu(t *testing.T, comps []discord.LayoutComponent) []discord.StringSelectMenuOption {
	t.Helper()
	if len(comps) != 2 {
		t.Fatalf("components %+v, want two rows", comps)
	}
	row, ok := comps[0].(discord.ActionRowComponent)
	if !ok || len(row.Components) != 1 {
		t.Fatalf("components %+v, want a menu", comps)
	}
	m, ok := row.Components[0].(discord.StringSelectMenuComponent)
	if !ok || m.CustomID != "/levels/lb-member" {
		t.Fatalf("components %+v, want a menu", comps)
	}
	return m.Options
}

// buttons are a page's Previous and Next buttons and the one to the other leaderboard, on a private one
// before Post here.
func buttons(t *testing.T, comps []discord.LayoutComponent) (prev, next, other discord.ButtonComponent) {
	t.Helper()
	if len(comps) != 2 {
		t.Fatalf("components %+v, want two rows", comps)
	}
	row, ok := comps[1].(discord.ActionRowComponent)
	if !ok || len(row.Components) != 3 && (len(row.Components) != 4 || postheretest.Button(comps[1:]) == "") {
		t.Fatalf("components %+v, want three buttons, or Post here fourth", comps)
	}
	prev, ok1 := row.Components[0].(discord.ButtonComponent)
	next, ok2 := row.Components[1].(discord.ButtonComponent)
	other, ok3 := row.Components[2].(discord.ButtonComponent)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("components %+v, want three buttons", comps)
	}
	if len(prev.CustomID) > 100 || len(next.CustomID) > 100 || len(other.CustomID) > 100 {
		t.Errorf("custom IDs %q, %q, %q: longer than 100", prev.CustomID, next.CustomID, other.CustomID)
	}
	return prev, next, other
}

// turn is the page a press turned to.
func (e *rankEnv) turn(p boardPress) page {
	e.t.Helper()
	a, updated := e.press(p)
	if !updated {
		e.t.Fatalf("press answered %+v, want an update", a)
	}
	return pageOf(e.t, a)
}

// boardMember is the i-th seeded member (from 0).
func boardMember(i int) snowflake.ID { return snowflake.ID(1215000000000010000 + i) }

// seedBoard stores xps[i] for boardMember(i) in guild, plus a member who left at the top, a row at
// 0 XP and another guild's row, none of which show.
func seedBoard(t *testing.T, pool *pgxpool.Pool, xps []int64) {
	t.Helper()
	g := db.ID64(discordtest.GuildID)
	for i, xp := range xps {
		if _, err := pool.Exec(t.Context(), `INSERT INTO xp (guild_id, user_id, xp, messages) VALUES ($1, $2, $3, 1)`,
			g, db.ID64(boardMember(i)), xp); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO xp (guild_id, user_id, xp, messages, left_at) VALUES
		($1, $2, 1000000, 1, now()), ($1, $3, 0, 1, NULL), ($4, $5, 1000000, 1, NULL)`,
		g, db.ID64(boardMember(900)), db.ID64(boardMember(901)), db.ID64(otherGuild), db.ID64(boardMember(902))); err != nil {
		t.Fatal(err)
	}
}

// tieXP are 27 members: 8 distinct, a tie of 15 at 500 XP (ordinals 9 to 23, across both page
// boundaries), 4 distinct. Their ranks are tieRanks.
func tieXP() (xps []int64, ranks []int) {
	for i := range 8 {
		xps, ranks = append(xps, int64(1000-10*i)), append(ranks, i+1)
	}
	for range 15 {
		xps, ranks = append(xps, 500), append(ranks, 9)
	}
	for i := range 4 {
		xps, ranks = append(xps, int64(400-100*i)), append(ranks, 24+i)
	}
	return xps, ranks
}

// TestLeaderboardPages: over Postgres, the first page and Next through to the last give every
// member their standard competition rank (a tie of 15 spanning both page boundaries), Previous
// from inside the tie gives the same ranks as Next did, Previous to the top shows the first
// page with Previous disabled, the last page has Next disabled; members who left, rows at 0 XP and
// another guild's rows don't show; no REST call is made.
func TestLeaderboardPages(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	xps, want := tieXP()
	seedBoard(t, pool, xps)
	h := pgModule(t, pool, discordtest.GuildID, newClock())
	e := newRankEnv(t, h)
	done := h.rest.Forbid(t, discordtest.Allow(discordtest.MethodUpdateInteractionResponse, "the deferred answer"))

	mc := e.board(boardCall{by: member1, perms: permSend})
	if !mc.ephemeral {
		t.Error("answer not ephemeral")
	}
	pages := []page{pageOf(t, mc)}
	if pages[0].title != "Leaderboard" || !pages[0].prev.Disabled || pages[0].next.Disabled {
		t.Fatalf("first page %+v: want the heading, Previous disabled, Next enabled", pages[0])
	}
	for !pages[len(pages)-1].next.Disabled {
		if len(pages) > 5 {
			t.Fatal("no last page")
		}
		pages = append(pages, e.turn(boardPress{by: member1, id: pages[len(pages)-1].next.CustomID, ephemeral: true}))
	}
	var ranks []int
	var users []snowflake.ID
	for i, pg := range pages {
		if pg.prev.Disabled != (i == 0) {
			t.Errorf("page %d: Previous disabled %v", i+1, pg.prev.Disabled)
		}
		ranks, users = append(ranks, pg.ranks...), append(users, pg.users...)
		for j := range pg.xp {
			if pg.levels[j] != Level(pg.xp[j]) {
				t.Errorf("page %d row %d: level %d for %d XP", i+1, j, pg.levels[j], pg.xp[j])
			}
		}
	}
	if len(pages) != 3 || fmt.Sprint(ranks) != fmt.Sprint(want) {
		t.Fatalf("%d pages, ranks %v; want 3 pages, %v", len(pages), ranks, want)
	}
	for i, u := range users {
		if u != boardMember(i) { // the tie by user ID
			t.Fatalf("row %d: member %d, want %d", i, u, boardMember(i))
		}
	}

	// Previous from the last page starts inside the tie: the same ranks as Next gave.
	back := e.turn(boardPress{by: member1, id: pages[2].prev.CustomID, ephemeral: true})
	if fmt.Sprint(back.ranks) != fmt.Sprint(pages[1].ranks) || fmt.Sprint(back.users) != fmt.Sprint(pages[1].users) ||
		back.prev.Disabled || back.next.Disabled {
		t.Errorf("Previous to page 2: %+v, want %+v with both buttons", back, pages[1])
	}
	top := e.turn(boardPress{by: member1, id: back.prev.CustomID, ephemeral: true})
	if fmt.Sprint(top.ranks) != fmt.Sprint(pages[0].ranks) || !top.prev.Disabled || top.next.Disabled {
		t.Errorf("Previous to page 1: %+v, want %+v, Previous disabled", top, pages[0])
	}
	if top.next.CustomID != pages[0].next.CustomID {
		t.Errorf("page 1 by Previous: Next %q, want %q as from the top", top.next.CustomID, pages[0].next.CustomID)
	}
	done()
}

// TestLeaderboardStale: a cursor gone stale finds the nearest page: Next from a last page
// whose rows have since left shows the new last page (Next disabled), Previous with fewer than
// ten rows above it now shows the first page, and with no member on the leaderboard the message
// says so and loses its buttons. A press after a restart (a new module over the same database)
// works from the custom ID alone.
func TestLeaderboardStale(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	xps, _ := tieXP()
	seedBoard(t, pool, xps)
	clk := newClock()
	e := newRankEnv(t, pgModule(t, pool, discordtest.GuildID, clk))
	first := e.board(boardCall{by: member1, perms: permSend})
	p1 := pageOf(t, first)
	p2 := e.turn(boardPress{by: member1, id: p1.next.CustomID, ephemeral: true})

	// The restart: a new module and host over the same rows.
	e = newRankEnv(t, pgModule(t, pool, discordtest.GuildID, clk))
	p3 := e.turn(boardPress{by: member1, id: p2.next.CustomID, ephemeral: true})
	if len(p3.users) != 7 || !p3.next.Disabled {
		t.Fatalf("page 3 after a restart: %+v, want 7 rows, the last page", p3)
	}

	// Every member past the 15th leaves: Next from page 2 (its last row the 20th) finds no row
	// after it and shows the new last page, ranks 6 to 9 (ordinals 6 to 15).
	if _, err := pool.Exec(t.Context(), `UPDATE xp SET left_at = now() WHERE guild_id = $1 AND user_id >= $2`,
		db.ID64(discordtest.GuildID), db.ID64(boardMember(15))); err != nil {
		t.Fatal(err)
	}
	last := e.turn(boardPress{by: member1, id: p2.next.CustomID, ephemeral: true})
	if fmt.Sprint(last.ranks) != "[6 7 8 9 9 9 9 9 9 9]" || last.users[0] != boardMember(5) || !last.next.Disabled ||
		last.prev.Disabled {
		t.Errorf("past the end: %+v, want the last page, members 6 to 15", last)
	}
	// Members 0 to 7 leave: Previous from page 2 now has 2 rows above it, and shows the first page.
	if _, err := pool.Exec(t.Context(), `UPDATE xp SET left_at = now() WHERE guild_id = $1 AND user_id < $2`,
		db.ID64(discordtest.GuildID), db.ID64(boardMember(8))); err != nil {
		t.Fatal(err)
	}
	top := e.turn(boardPress{by: member1, id: p2.prev.CustomID, ephemeral: true})
	if fmt.Sprint(top.ranks) != "[1 1 1 1 1 1 1]" || top.users[0] != boardMember(8) || !top.prev.Disabled || !top.next.Disabled {
		t.Errorf("above the top: %+v, want the first page of the 7 left", top)
	}
	// Everyone leaves.
	if _, err := pool.Exec(t.Context(), `UPDATE xp SET left_at = now() WHERE guild_id = $1`, db.ID64(discordtest.GuildID)); err != nil {
		t.Fatal(err)
	}
	r, updated := e.press(boardPress{by: member1, id: p2.next.CustomID, ephemeral: true})
	if !updated || r.content != "No one has XP yet." || r.board != nil || r.comps == nil || len(r.comps) != 0 {
		t.Errorf("empty leaderboard: %+v, want the empty text and no buttons", r)
	}
	if mc := e.board(boardCall{by: member1, perms: permSend, public: true}); mc.content != "No one has XP yet." || !mc.ephemeral {
		t.Errorf("empty /leaderboard: %+v, want ephemeral empty text", mc)
	}
}

// TestLeaderboardRefusals: a press by anyone but the invoker is refused ephemerally and changes
// nothing; levels off answers Off. to the command and to a press; a malformed custom ID is an
// error the host answers.
func TestLeaderboardRefusals(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().Now, maxHeld)
	for i := range 12 {
		h.db.setXP(boardMember(i), int64(100+i))
	}
	e := newRankEnv(t, h)
	mc := e.board(boardCall{by: member1, perms: permSend, public: true})
	if mc.ephemeral {
		t.Fatalf("public: %+v, want it posted", mc)
	}
	pg := pageOf(t, mc)
	if pg.ranks[0] != 1 || pg.users[0] != boardMember(11) {
		t.Errorf("first row %d #%d, want member 11 #1", pg.users[0], pg.ranks[0])
	}
	r, updated := e.press(boardPress{by: member2, id: pg.next.CustomID})
	if updated || r.content != "Not allowed." || !r.ephemeral {
		t.Errorf("another member's press: %+v, want ephemeral Not allowed.", r)
	}
	if p2 := e.turn(boardPress{by: member1, id: pg.next.CustomID}); fmt.Sprint(p2.ranks) != "[11 12]" {
		t.Errorf("page 2: ranks %v, want [11 12]", p2.ranks)
	}
	for _, id := range []string{
		"/levels/lb/x/1/1/1/1/1",                // direction
		"/levels/lb/n/0/1/1/1/1",                // invoker 0
		"/levels/lb/n/1/0/1/1/1",                // no XP
		"/levels/lb/n/1/gjdgxs1/1/1/1",          // past MaxXP
		"/levels/lb/n/1/1/1/2/1",                // rank past ordinal
		"/levels/lb/n/1/1/1/1/!",                // not base 36
		"/levels/lb/n/1/1/1/1/1z1z1z1z1z1z1z1z", // too large
		"/levels/week/0/n/1/1/1/1/1",            // no week
		"/levels/week/zzzzzzz/n/1/1/1/1/1",      // too late a week
		"/levels/this-week/0",                   // invoker 0
		"/levels/all-time/!",                    // not base 36
	} {
		if r, updated := e.press(boardPress{by: member1, id: id}); updated || !r.ephemeral || r.content == "" {
			t.Errorf("%s: %+v, want the host's error", id, r)
		}
	}
}

// TestLeaderboardCustomID: at the largest values a custom ID stays within Discord's 100
// characters and reads back as written, on both leaderboards.
func TestLeaderboardCustomID(t *testing.T) {
	t.Parallel()
	maxID := snowflake.ID(math.MaxUint64)
	e := lbEntry{lbRow: lbRow{user: maxID, xp: MaxXP}, rank: math.MaxInt64, ordinal: math.MaxInt64}
	for _, w := range []week{0, math.MaxInt32} {
		pattern := lbPattern
		if w != 0 {
			pattern = weekPattern
		}
		for _, dir := range []string{lbNext, lbPrev} {
			id := lbID(w, dir, maxID, e)
			if len(id) > 100 {
				t.Errorf("%q: %d characters, want ≤ 100", id, len(id))
			}
			names, parts := strings.Split(pattern, "/"), strings.Split(strings.TrimPrefix(id, "/levels"), "/")
			if len(parts) != len(names) || parts[1] != names[1] {
				t.Fatalf("%q doesn't fit %q", id, pattern)
			}
			vars := map[string]string{}
			for i, name := range names[2:] {
				vars[strings.Trim(name, "{}")] = parts[i+2]
			}
			c, err := parseCursor(vars)
			if err != nil {
				t.Fatal(err)
			}
			if want := (lbCursor{week: w, next: dir == lbNext, invoker: maxID, xp: MaxXP, user: maxID, rank: math.MaxInt64, ordinal: math.MaxInt64}); c != want {
				t.Errorf("%q read back as %+v", id, c)
			}
		}
	}
}

// TestReadPagePlaces: over the fake, every Next and Previous from every row gives each row its
// rank and ordinal as counted from the top, through ties of every length.
func TestReadPagePlaces(t *testing.T) {
	t.Parallel()
	rows, ranks := make(fakeBoard, 0, 95), make([]int64, 0, 95)
	xp, rank := int64(10_000), int64(1)
	for i := range 95 {
		if i%7 != 0 && i%3 != 0 { // runs of ties of several lengths
			xp -= int64(1 + i%4)
			rank = int64(i + 1)
		}
		rows, ranks = append(rows, lbRow{user: boardMember(i), xp: xp}), append(ranks, rank)
	}
	check := func(name string, pg lbPage, from int) {
		t.Helper()
		for j, e := range pg.rows {
			i := from + j
			if e.user != rows[i].user || e.rank != ranks[i] || e.ordinal != int64(i+1) {
				t.Fatalf("%s: row %d = %+v, want member %d rank %d ordinal %d", name, j, e, rows[i].user, ranks[i], i+1)
			}
		}
	}
	for i, r := range rows {
		c := &lbCursor{next: true, xp: r.xp, user: r.user, rank: ranks[i], ordinal: int64(i + 1)}
		pg, err := readPage(t.Context(), rows, c)
		if err != nil {
			t.Fatal(err)
		}
		if i == len(rows)-1 { // past the end: the last page
			check("next from the last", pg, len(rows)-lbPageSize)
			continue
		}
		check(fmt.Sprintf("next from %d", i), pg, i+1)
		if pg.more != (i+1+lbPageSize < len(rows)) {
			t.Errorf("next from %d: more %v", i, pg.more)
		}
		c.next = false
		if pg, err = readPage(t.Context(), rows, c); err != nil {
			t.Fatal(err)
		}
		if i < lbPageSize {
			check(fmt.Sprintf("previous from %d", i), pg, 0)
		} else {
			check(fmt.Sprintf("previous from %d", i), pg, i-lbPageSize)
		}
	}
}

// TestLeaderboardPublic: a public leaderboard goes in the channel in the server's locale, its
// presses update it in the server's locale whatever the member's; an ephemeral one and its
// presses are in the member's. The cooldown is /rank's too: a public /rank then a public
// /leaderboard within 15 s comes ephemerally with Post here; a member who can't send gets
// it so too; a public answer whose post fails gives its slot back.
func TestLeaderboardPublic(t *testing.T) {
	t.Parallel()
	cat := i18ntest.Translated(t, "de", map[string]string{
		"levels.lb.title": "Bestenliste",
		"levels.lb.next":  "Weiter",
	})
	shared := i18ntest.NewSharedLocale("en")
	clk := newClock()
	h := newHarness(t, enabled(), clk.Now, maxHeld)
	h.m.locales = i18n.NewLocales(cat, shared)
	for i := range 12 {
		h.db.setXP(boardMember(i), int64(100+i))
	}
	e := newRankEnv(t, h)
	mc := e.board(boardCall{by: member1, perms: permSend, locale: "de"})
	pg := pageOf(t, mc)
	if mc.board.Title != "Bestenliste" || pg.next.Label != "Weiter" || !mc.ephemeral {
		t.Errorf("ephemeral in de: %q, %q", mc.board.Title, pg.next.Label)
	}
	r, _ := e.press(boardPress{by: member1, id: pg.next.CustomID, ephemeral: true, locale: "de"})
	if r.board == nil || r.board.Title != "Bestenliste" {
		t.Errorf("ephemeral press in de: %+v, want German", r)
	}
	mc = e.board(boardCall{by: member1, perms: permSend, locale: "de", public: true})
	if mc.board.Title != "Leaderboard" || mc.ephemeral {
		t.Errorf("public, member de, server en: %+v, want English, posted", mc)
	}
	pg = pageOf(t, mc)
	if r, _ := e.press(boardPress{by: member1, id: pg.next.CustomID, locale: "de"}); r.board == nil ||
		r.board.Title != "Leaderboard" {
		t.Errorf("public press, member de: %+v, want English", r)
	}

	// The limit, shared with /rank.
	clk.Advance(time.Minute)
	if rk := e.run(rankCall{by: member1, perms: permSend, public: true, target: boardMember(0), member: true}); rk.ephemeral {
		t.Fatalf("public /rank: %+v, want posted", rk)
	}
	clk.Advance(10 * time.Second)
	mc = e.board(boardCall{by: member1, perms: permSend, public: true})
	if !mc.ephemeral || mc.content != "" || mc.board == nil || postheretest.Button(mc.comps) == "" {
		t.Errorf("within 15 s of /rank: %+v, want ephemeral with the button", mc)
	}
	if mc := e.board(boardCall{by: member1, perms: discord.PermissionViewChannel, public: true, ch: chanB}); !mc.ephemeral ||
		mc.content != "" || mc.board == nil || postheretest.Button(mc.comps) == "" {
		t.Errorf("no send: %+v, want ephemeral with the button", mc)
	}
	if mc := e.board(boardCall{by: member2, perms: permSend, public: true, ch: chanB, fail: true}); mc.ephemeral {
		t.Fatalf("failing post: %+v, want a public attempt", mc)
	}
	if mc := e.board(boardCall{by: member2, perms: permSend, public: true, ch: chanB}); mc.ephemeral {
		t.Errorf("after a failed post: %+v, want public (the slot released)", mc)
	}
}

// TestLeaderboardPostHere: the button posts the page shown, with Previous, Next and the menu, which
// go on working for its caller; a turned private page keeps the button, a turned posted one the line
// that names who asked; the menu's card has a button for whoever picked.
func TestLeaderboardPostHere(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().Now, maxHeld)
	for i := range 22 {
		h.db.setXP(boardMember(i), int64(100+i))
	}
	e := newRankEnv(t, h)
	first := pageOf(t, e.board(boardCall{by: member1, perms: permSend}))
	second, _ := e.press(boardPress{by: member1, id: first.next.CustomID, ephemeral: true})
	if pg := pageOf(t, second); pg.ranks[0] != 11 || postheretest.Button(second.comps) == "" {
		t.Fatalf("second page %+v, want it with the button", pg)
	}
	if text := e.postHere(&second, member2); text != "Not allowed." {
		t.Errorf("another member's press: %q", text)
	}
	if text := e.postHere(&second, member1); text != "" {
		t.Fatalf("press answered %q", text)
	}
	posts := h.rest.Created()
	if len(posts) != 1 || len(posts[0].Files) != 1 || postheretest.Button(posts[0].Message.Components) != "" {
		t.Fatalf("posts %+v, want the page without the button", posts)
	}
	_, next, _ := buttons(t, posts[0].Message.Components)
	if n := len(menu(t, posts[0].Message.Components)); n != 10 {
		t.Errorf("%d entries in the menu, want 10", n)
	}
	line := posts[0].Message.Content
	third, updated := e.press(boardPress{by: member1, id: next.CustomID, content: line})
	if pg := pageOf(t, third); !updated || pg.ranks[0] != 21 || third.content != line || line == "" || postheretest.Button(third.comps) != "" {
		t.Errorf("turned: %+v, want the third page under %q without the button", third, line)
	}
	picked, _ := e.press(boardPress{by: member2, id: "/levels/lb-member", pick: boardMember(0).String(), content: line})
	if text := e.postHere(&picked, member1); text != "Not allowed." || !picked.ephemeral || picked.rank == nil {
		t.Errorf("picked: %+v, pressed by another %q, want a private card, only the picker's to post", picked, text)
	}
}

// TestLeaderboardGolden: a page's texts, description and controls in en and en-XA, against
// testdata/leaderboard.golden (GOLDEN_UPDATE=1 rewrites it): ranks with a tie, the largest
// numbers, the invoker's row marked, both buttons.
func TestLeaderboardGolden(t *testing.T) {
	t.Parallel()
	v := LeaderboardView{
		Invoker: member2,
		Rows: []LeaderboardRow{
			{Rank: 1, Member: member1, Name: "Top", Username: "top", Level: MaxLevel, XP: MaxXP, Total: MaxXP},
			{Rank: 2, Member: member2, Name: "Two\nlines", Username: "two", Level: 5, XP: 1234, Total: 1234},
			{Rank: 2, Member: member3, Name: "*Three*", Username: "three", Level: 5, XP: 1234, Total: 1234},
			{Rank: 4, Member: member4, Name: "Four", Username: "four", Level: 0, XP: 20, Total: 20},
		},
		PrevID: "/levels/lb/p/1/2/3/1/1", NextID: "/levels/lb/n/1/2/3/4/4", HasNext: true,
	}
	h := newHarness(t, enabled(), newClock().Now, maxHeld)
	var b strings.Builder
	for _, loc := range []struct {
		name string
		p    *i18n.Printer
	}{{"en", i18ntest.Catalog(t).Printer()}, {"en-XA", i18ntest.Pseudo(t)}} {
		f, err := h.m.cards.board(t.Context(), loc.p, &v)
		if err != nil {
			t.Fatal(err)
		}
		_, boards, _ := h.draw.take()
		fmt.Fprintf(&b, "%s\n%s\n%s\n%s\n", loc.name, f.Description, asJSON(t, boards[0]), asJSON(t, boardComponents(loc.p, &v)))
	}
	goldentest.Check(t, "leaderboard.golden", b.String())
}

// TestLeaderboardPseudo: every text of the command's answers, its pages and refusals comes from
// the catalog in en-XA; only the names (IDs here) are not.
func TestLeaderboardPseudo(t *testing.T) {
	t.Parallel()
	h := newHarnessIn(t, enabled(), newClock().Now, maxHeld, i18ntest.Pseudo(t))
	e := newRankEnv(t, h)
	texts := []string{e.board(boardCall{by: member1, perms: permSend}).content}
	for i := range 12 {
		h.db.setXP(boardMember(i), int64(100+i))
	}
	add := func(a answered) {
		texts = append(texts, a.content)
		if a.board == nil {
			return
		}
		prev, next, other := buttons(t, a.comps)
		texts = append(texts, prev.Label, next.Label, other.Label, a.board.Title, a.board.LevelHead, a.board.XPHead)
		texts = append(texts, strings.Split(a.alt, "\n")...)
		for _, o := range menu(t, a.comps) {
			texts = append(texts, o.Label)
		}
	}
	mc := e.board(boardCall{by: member1, perms: permSend})
	add(mc)
	_, next, _ := buttons(t, mc.comps)
	add(e.board(boardCall{by: member1, perms: permSend, public: true}))
	add(e.board(boardCall{by: member1, perms: permSend, public: true}))
	add(e.board(boardCall{by: member1, perms: discord.PermissionViewChannel, public: true, ch: chanB}))
	for _, by := range []snowflake.ID{member1, member2} {
		a, _ := e.press(boardPress{by: by, id: next.CustomID})
		add(a)
	}
	n := 0
	for _, text := range texts {
		if text == "" {
			continue
		}
		n++
		if !strings.ContainsRune(text, '⟦') {
			t.Errorf("%q not rendered by the pseudo-locale", text)
		}
		i18ntest.NoEnglish(t, text)
	}
	if n < 60 {
		t.Errorf("only %d texts checked", n)
	}
}

// TestLeaderboardPlan: the page reads (first, Next, Previous, last) read xp_rank_idx and never
// scan xp, under the custom plan and the generic one a reused prepared statement may get, at
// 50,000 members in the server (10,000 of them tied at 20 XP, ADR 0015 §9) plus 10,000 who
// left, and walk at most two pages' entries, inside the tie too. The position counts (Previous
// and the last page) read the index near the top under the custom plan, the one db.Read forces;
// lower down, and under a generic plan, Postgres may plan them as a sequential scan of xp, which
// is cheaper there (a third of the table or more above), so there each is bounded by one pass over
// the table. The same at 250,000 members: seeding takes under a second, so it
// runs in the ordinary suite rather than under test-scale.
func TestLeaderboardPlan(t *testing.T) {
	t.Parallel()
	for _, rows := range []int{50_000, 250_000} {
		t.Run(strconv.Itoa(rows), func(t *testing.T) {
			t.Parallel()
			leaderboardPlan(t, rows)
		})
	}
}

func leaderboardPlan(t *testing.T, rows int) {
	t.Helper()
	pool := testdb.Pool(t)
	const left, tie, tieXP = 10_000, 10_000, 20
	id := func(i int) int64 { return int64(1_000_000 + i) }
	testdb.Seed(t, pool, "xp", []string{"guild_id", "user_id", "xp", "messages", "left_at"}, rows+left, func(i int) []any {
		var at *time.Time
		if i >= rows {
			now := time.Now()
			at = &now
		}
		xp := int64(100 + (i*7919)%200_000)
		if i < tie {
			xp = tieXP
		}
		return []any{db.ID64(discordtest.GuildID), id(i), xp, int64(1), at}
	})
	g := db.ID64(discordtest.GuildID)
	page := int32(lbPageSize + 1)
	mid := id(tie / 2) // inside the tie
	type stmt struct {
		name string
		args []any
		// maxRead bounds the rows read under the custom plan; seqOK allows it a sequential scan.
		// The position count's generic plan is only bounded by the table.
		maxRead int64
		seqOK   bool
	}
	table := int64(2 * (rows + left)) // two counts, each at most the table once
	for _, s := range []stmt{
		{"leaderboardTop", []any{g, page}, int64(page), false},
		{"leaderboardAfter", []any{g, int64(tieXP), mid, page}, 2 * int64(page), false},
		{"leaderboardAfter", []any{g, int64(150_000), id(tie + 7), page}, 2 * int64(page), false},
		{"leaderboardBefore", []any{g, int64(tieXP), mid, page}, 2 * int64(page), false},
		{"leaderboardBefore", []any{g, int64(150_000), id(tie + 7), page}, 2 * int64(page), false},
		{"leaderboardBottom", []any{g, page}, int64(page), false},
		{"leaderboardOf", []any{g, []int64{mid, id(tie + 7)}, MaxXP + 1, int64(0), page}, int64(rows), true},
		{"leaderboardPosition", []any{g, int64(199_000), id(tie + 7)}, int64(rows / 50), false}, // the top: ~0.5% above
		{"leaderboardPosition", []any{g, int64(100_000), id(tie + 7)}, table, true},
		{"leaderboardPosition", []any{g, int64(tieXP), mid}, table, true},
	} {
		q := testdb.GeneratedQuery(t, s.name)
		err := db.Read(t.Context(), pool, func(tx db.DBTX) error {
			for _, explain := range []struct {
				name    string
				fn      func(testing.TB, db.DBTX, string, ...any) testdb.Plan
				generic bool
			}{{"custom", testdb.Explain, false}, {"generic", testdb.ExplainGeneric, true}} {
				p := explain.fn(t, tx, q, s.args...)
				seq, seqOK, maxRead := p.SeqScans("xp"), s.seqOK, s.maxRead
				if explain.generic && (s.name == "leaderboardPosition" || s.name == "leaderboardOf") {
					seqOK, maxRead = true, table
				}
				if seq != 0 && !seqOK {
					t.Errorf("%s %v, %s: sequential scan of xp in %s", s.name, s.args, explain.name, p.JSON)
				}
				if seq == 0 && !p.UsesIndex("xp_rank_idx") {
					t.Errorf("%s %v, %s: xp_rank_idx not used in %s", s.name, s.args, explain.name, p.JSON)
				}
				for _, n := range p.Nodes() {
					if n.Index != "" && n.Index != "xp_rank_idx" {
						t.Errorf("%s %v, %s: index %s used", s.name, s.args, explain.name, n.Index)
					}
				}
				if read := p.RowsRead("xp"); read > maxRead {
					t.Errorf("%s %v, %s: %d rows read, want ≤ %d: %s", s.name, s.args, explain.name, read, maxRead, p.JSON)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
