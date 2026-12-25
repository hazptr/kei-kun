package levels

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const (
	botUser  = snowflake.ID(1215000000000000301)
	stranger = snowflake.ID(1215000000000000302) // no row anywhere
	permSend = discord.PermissionSendMessages | discord.PermissionViewChannel
)

// rankCommand is the module as the host sees /rank, /leaderboard and /xp: its commands and the
// leaderboard's buttons, no jobs or other handlers.
type rankCommand struct{ m *Module }

func (r rankCommand) Name() string                 { return r.m.Name() }
func (r rankCommand) Commands() []core.Command     { return r.m.Commands() }
func (r rankCommand) Components(rt handler.Router) { r.m.Components(rt) }
func (r rankCommand) ComponentCaps() map[string]core.CapID {
	return r.m.ComponentCaps()
}

// rankEnv runs /rank through a real host.
type rankEnv struct {
	t *testing.T
	h *harness
	// host serves the commands.
	host *host.Host
}

// newRankEnv mounts h's commands on a host whose Staff is rStaff.
func newRankEnv(t *testing.T, h *harness) *rankEnv {
	t.Helper()
	hst := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID,
		Intents: gateway.IntentGuilds, Inline: true,
		Access:  accesstest.New(t, accesstest.Roles([]snowflake.ID{rStaff}, nil), accesstest.Declaring("levels", Capabilities(), Scopes())),
		Members: h.client.Caches,
	}, slog.New(slog.NewTextHandler(t.Output(), nil)))
	if err := hst.Register(rankCommand{m: h.m}); err != nil {
		t.Fatal(err)
	}
	if err := hst.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := hst.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return &rankEnv{t: t, h: h, host: hst}
}

// rankCall is one /rank: by whom, in which channel with which permissions, in which client
// locale, and its options.
type rankCall struct {
	by     snowflake.ID
	ch     snowflake.ID
	perms  discord.Permissions
	locale string
	target snowflake.ID // 0: no member option
	member bool         // the target is in the server (resolved as a member)
	bot    bool         // the target is a bot
	public bool         // rank_answers is Public
	fail   bool         // every response fails, as a lost interaction would
	joined string       // the target's joined_at, else the invoker's: JSON, "" for this year
}

// userJSON is a user's JSON: a display name with markdown, an avatar for member1.
func userJSON(id snowflake.ID, bot bool) string {
	avatar := "null"
	if id == member1 {
		avatar = `"a1b2c3"`
	}
	return fmt.Sprintf(`{"id":"%d","username":"user%d","global_name":"Some *One* %d","avatar":%s,"bot":%t}`,
		id, id%1000, id%1000, avatar, bot)
}

// run sends c and returns its answer.
func (e *rankEnv) run(c rankCall) answered {
	e.t.Helper()
	if c.ch == 0 {
		c.ch = chanA
	}
	if c.locale == "" {
		c.locale = "en-US"
	}
	joined := cmp.Or(c.joined, `"2026-01-01T00:00:00Z"`)
	opts, resolved := []string{}, `{}`
	if c.target != 0 {
		opts = append(opts, fmt.Sprintf(`{"type":6,"name":%q,"value":"%d"}`, optMember, c.target))
		members := ""
		if c.member {
			members = fmt.Sprintf(`,"members":{"%d":{"roles":[],"joined_at":%s,"permissions":"0"}}`, c.target, joined)
		}
		resolved = fmt.Sprintf(`{"users":{"%d":%s}%s}`, c.target, userJSON(c.target, c.bot), members)
	}
	e.h.set.update(func(s *Settings) { s.RankAnswers = answersIn(c.public) })
	payload := fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","channel_id":"%d",
		"channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},"app_permissions":"%d",
		"member":{"user":%s,"roles":[],"joined_at":%s,"permissions":"%d"},"locale":%q,
		"data":{"type":1,"id":"4","name":"rank","options":[%s],"resolved":%s}}`,
		discordtest.GuildID, c.ch, c.ch, discordtest.GuildID, postheretest.CanWrite, userJSON(c.by, false), joined, c.perms, c.locale,
		strings.Join(opts, ","), resolved)
	return e.slash(payload, c.fail)
}

// answersIn is the setting that answers in the channel, or only the member.
func answersIn(public bool) posthere.Answers {
	if public {
		return posthere.Public
	}
	return posthere.Private
}

// slash runs a command and returns its answer; fail loses its responses.
func (e *rankEnv) slash(payload string, fail bool) answered {
	e.t.Helper()
	ev, got := discordtest.Slash(e.h.client, payload)
	if fail {
		got.Fail(errors.New("interaction lost"))
	}
	before := len(e.h.rest.Edits())
	e.host.OnEvent(ev)
	resp := got.All()
	if len(resp) == 0 || (!fail && len(resp) != 1) {
		e.t.Fatalf("responses = %+v, want one", resp)
	}
	return e.answerSince(resp[0], e.h.rest.Edits()[before:])
}

// TestRankGolden: a rank card's texts and description in en and en-XA, against testdata/rank.golden
// (GOLDEN_UPDATE=1 rewrites it): ranked with a role and two badges, not ranked at level 0, at the cap, and with
// no XP this week, which isn't shown.
func TestRankGolden(t *testing.T) {
	t.Parallel()
	views := []RankView{
		{
			Member: member1, Name: "Some *One*", Username: "someone", Level: 5, XP: 1234, Into: 1234 - Cum(5), Need: Need(5),
			Rank: 2, Week: 240, Years: 2, Fixed: 3, Role: "Regular", RoleColor: 0x2ecc71,
		},
		{Member: member2, Name: "# plain\nname", Username: "plain", Level: 0, XP: 40, Into: 40, Need: Need(0), Week: 40},
		{
			Member: member3, Name: "top", Username: "top", Level: MaxLevel, XP: MaxXP, Into: MaxXP - Cum(MaxLevel),
			Need: Need(MaxLevel), Rank: 1, Week: 12_345, Fixed: 1,
		},
		{
			Member: member4, Name: "idle", Username: "idle", Level: 5, XP: 1234, Into: 1234 - Cum(5), Need: Need(5),
			Rank: 2, Role: "Regular", RoleColor: 0x2ecc71,
		},
	}
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	var b strings.Builder
	for _, loc := range []struct {
		name string
		p    *i18n.Printer
	}{{"en", i18ntest.Catalog(t).Printer()}, {"en-XA", i18ntest.Pseudo(t)}} {
		for i := range views {
			f, err := h.m.cards.rank(t.Context(), loc.p, &views[i])
			if err != nil {
				t.Fatal(err)
			}
			ranks, _, _ := h.draw.take()
			fmt.Fprintf(&b, "%s %s\n%s\n", loc.name, f.Description, asJSON(t, ranks[0]))
		}
	}
	golden(t, filepath.Join("testdata", "rank.golden"), b.String())
}

func asJSON(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// golden compares got with the file at p, or writes it with GOLDEN_UPDATE=1.
func golden(t *testing.T, p, got string) {
	t.Helper()
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s", p, got)
	}
}

// TestProgress: the bar is within 0 to 1, and full at the last level.
func TestProgress(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		level      int
		into, need int64
		want       float64
	}{{1, 0, 100, 0}, {1, 25, 100, 0.25}, {1, 100, 100, 1}, {1, 5, 0, 1}, {1, -1, 100, 0}, {MaxLevel, 1, 100, 1}} {
		if got := progress(c.level, c.into, c.need); got != c.want {
			t.Errorf("progress(%d, %d, %d) = %v, want %v", c.level, c.into, c.need, got, c.want)
		}
	}
}

// TestRankAnswers: the answers over the fake: unsaved XP added to the shown XP and this week's (the
// rank stays the stored one), a member with only unsaved XP not ranked, the invoker by default,
// a bot refused, a member with no XP, levels off; each ephemeral, pinging nobody.
func TestRankAnswers(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.db.setXP(member1, 300)
	h.db.setWeek(member1, weekOf(clk.now()), 40)
	h.db.setXP(member2, 500)
	e := newRankEnv(t, h)

	before := e.run(rankCall{by: member2, perms: permSend, target: member1, member: true})
	if got := rankOf(t, before).Total; got != "300 XP" {
		t.Fatalf("total %q, want the stored 300", got)
	}
	h.say(t, member1, chanA)
	got, ok := h.entry(member1)
	if !ok || got.xp == 0 {
		t.Fatal("no unsaved award")
	}
	mc := e.run(rankCall{by: member2, perms: permSend, target: member1, member: true})
	if !mc.ephemeral {
		t.Error("answer not ephemeral")
	}
	total := 300 + int64(got.xp)
	if v := rankOf(t, mc).Total; v != fmt.Sprint(total)+" XP" {
		t.Errorf("XP = %q, want stored plus unsaved %d", v, total)
	}
	if v := mc.rank.Week; v != fmt.Sprintf("%d XP this week", 40+got.xp) {
		t.Errorf("this week %q, want stored plus unsaved %d", v, 40+got.xp)
	}
	if v := mc.rank.Place; v != "#2" {
		t.Errorf("rank = %q, want #2", v)
	}
	if v := mc.rank.Level; v != fmt.Sprintf("Level %d", Level(total)) {
		t.Errorf("level = %q, want %d", v, Level(total))
	}
	if mc.rank.Name != "Some *One* 101" || mc.rank.Avatar == nil || mc.rank.Medal != 2 {
		t.Errorf("card %+v: want the name, the avatar and the second place's medal", mc.rank)
	}
	want := fmt.Sprintf("avatars/%d/a1b2c3@%d", member1, card.AvatarPx)
	if asked := h.avatars.asked(); len(asked) == 0 || slices.ContainsFunc(asked, func(a string) bool { return a != want }) {
		t.Errorf("asked for %q, want %q alone", asked, want)
	}

	// The invoker by default; one with only unsaved XP shows it, not ranked.
	h.say(t, member3, chanA)
	mc = e.run(rankCall{by: member3, perms: permSend})
	if rankOf(t, mc).Place != "" || !strings.Contains(mc.alt, "Not ranked") {
		t.Errorf("unsaved only: place %q, described %q, want not ranked", mc.rank.Place, mc.alt)
	}
	if mc.rank.Name != "Some *One* 103" || mc.rank.Avatar != nil {
		t.Errorf("card %+v: want the invoker, no avatar", mc.rank)
	}

	for _, c := range []struct {
		name string
		call rankCall
		want string
	}{
		{"bot", rankCall{by: member2, perms: permSend, target: botUser, member: true, bot: true}, "Bots earn no XP."},
		{"no row", rankCall{by: member2, perms: permSend, target: stranger, member: true}, "No XP yet."},
		{"no row, public", rankCall{by: member2, perms: permSend, target: stranger, member: true, public: true}, "No XP yet."},
	} {
		if mc := e.run(c.call); mc.content != c.want || !mc.ephemeral || mc.rank != nil {
			t.Errorf("%s: answer %+v, want ephemeral %q", c.name, mc, c.want)
		}
	}
}

// TestRankPublic: rank_answers Public puts the card in the channel without the button; while the
// cooldown runs, or where the member can't write, the same card comes privately with it, never an
// error; Private always does.
func TestRankPublic(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.db.setXP(member1, 300)
	h.db.setXP(member2, 200)
	e := newRankEnv(t, h)
	check := func(name string, a answered, public bool) {
		t.Helper()
		if a.rank == nil || a.content != "" || a.ephemeral == public || (postheretest.Button(a.comps) != "") == public {
			t.Errorf("%s: %+v, want the card, public %v, else with the button", name, a, public)
		}
	}
	call := rankCall{by: member1, perms: permSend}
	check("private", e.run(call), false)
	call.public = true
	denied := call
	denied.perms = discord.PermissionViewChannel
	check("can't write", e.run(denied), false)
	check("public", e.run(call), true)
	clk.add(2 * time.Second)
	other := call
	other.by = member2
	check("another member, same channel", e.run(other), false)
	other.ch = chanB
	check("another member and channel", e.run(other), true)
	clk.add(13 * time.Second)
	check("after 15 s", e.run(call), true)
}

// TestRankPostHere: the button posts the card that was shown, whatever the member's XP is by now,
// as the bot's message under who asked, and nobody else may press it.
func TestRankPostHere(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	h.db.setXP(member1, 300)
	e := newRankEnv(t, h)
	a := e.run(rankCall{by: member1, perms: permSend})
	h.db.setXP(member1, 9000)
	if text := e.postHere(&a, member2); text != "Not allowed." || len(h.rest.Created()) != 0 {
		t.Errorf("another member's press: %q, %d posts", text, len(h.rest.Created()))
	}
	if text := e.postHere(&a, member1); text != "" {
		t.Errorf("press answered %q", text)
	}
	posts := h.rest.Created()
	if len(posts) != 1 || posts[0].ChannelID != chanA || posts[0].Message.Content != "-# Asked by user101" ||
		len(posts[0].Files) != 1 || posts[0].Files[0].Content != "the card" || posts[0].Message.Files[0].Description != a.alt ||
		fmt.Sprint(customIDs(posts[0].Message.Components)) != "[/levels/style]" {
		t.Fatalf("posts %+v, want the shown card with its Style button", posts)
	}
	if ranks, _, _ := h.draw.take(); len(ranks) != 0 {
		t.Error("the press drew a new card")
	}
}

// postHere presses the Post here button of a as by; it returns the refusal, "" without one.
func (e *rankEnv) postHere(a *answered, by snowflake.ID) string {
	e.t.Helper()
	m := discord.Message{ID: 9, Content: a.content, Components: a.comps, Flags: discord.MessageFlagEphemeral, Attachments: []discord.Attachment{
		{ID: 1, Filename: "card.png", Description: &a.alt, URL: postheretest.FileURL("card.png")},
	}}
	e.h.files.Set(postheretest.FileURL("card.png"), "the card")
	ev, got := postheretest.Press(e.t, e.h.client, &postheretest.Click{
		Message: m, By: by, Channel: chanA, Perms: permSend, App: postheretest.CanWrite,
	})
	e.host.OnEvent(ev)
	text, err := postheretest.Refusal(got)
	if err != nil {
		return ""
	}
	return text
}

// TestRankPublicSendFails: a public answer whose post fails gives the channel's slot back, so the
// next public answer there goes out.
func TestRankPublicSendFails(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	h.db.setXP(member1, 300)
	e := newRankEnv(t, h)
	call := rankCall{by: member1, perms: permSend, public: true}
	failing := call
	failing.fail = true
	if mc := e.run(failing); mc.ephemeral {
		t.Fatalf("failing post: %+v, want a public attempt", mc)
	}
	if mc := e.run(call); mc.ephemeral || mc.content != "" {
		t.Errorf("after a failed post: %+v, want public (the slot released)", mc)
	}
	if mc := e.run(call); !mc.ephemeral {
		t.Errorf("after a posted answer: %+v, want the cooldown", mc)
	}
}

// TestRankMaxLevel: at the cap the answer shows a full bar and the top level, no next level.
func TestRankMaxLevel(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	h.db.setXP(member1, MaxXP)
	e := newRankEnv(t, h)
	mc := e.run(rankCall{by: member1, perms: permSend})
	if r := rankOf(t, mc); r.Into != "Max level" || r.Progress != 1 {
		t.Errorf("progress %q, %v, want a full bar", r.Into, r.Progress)
	}
	if v := mc.rank.Level; v != fmt.Sprintf("Level %d", MaxLevel) {
		t.Errorf("level = %q, want %d", v, MaxLevel)
	}
	if v := mc.rank.Total; v != "1,000,000,000 XP" {
		t.Errorf("XP = %q, want the cap", v)
	}
}

// TestFullYears: a year counts from its anniversary's second on, whatever the zone; a date of February 29
// has it on March 1; one still to come is none.
func TestFullYears(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		from, now string
		want      int
	}{
		{"2024-03-10T12:00:00Z", "2024-03-10T12:00:00Z", 0},
		{"2024-03-10T12:00:00Z", "2025-03-10T11:59:59Z", 0},
		{"2024-03-10T12:00:00Z", "2025-03-10T12:00:00Z", 1},
		{"2016-03-10T12:00:00Z", "2026-12-25T00:00:00Z", 10},
		{"2024-02-29T00:00:00Z", "2025-02-28T23:59:59Z", 0},
		{"2024-02-29T00:00:00Z", "2025-03-01T00:00:00Z", 1},
		{"2024-02-29T00:00:00Z", "2028-02-29T00:00:00Z", 4},
		{"2024-01-01T05:00:00+14:00", "2024-12-31T20:00:00Z", 1},
		{"2026-01-01T00:00:00Z", "2025-12-31T23:59:59Z", 0},
	} {
		from, err := time.Parse(time.RFC3339, c.from)
		if err != nil {
			t.Fatal(err)
		}
		now, err := time.Parse(time.RFC3339, c.now)
		if err != nil {
			t.Fatal(err)
		}
		if got := fullYears(from, now); got != c.want {
			t.Errorf("from %s to %s: %d, want %d", c.from, c.now, got, c.want)
		}
	}
}

// TestRankYears: the badge counts from the date the press brings, the member option's or the invoker's own,
// Style's too, or the member cache has for one picked under a leaderboard. There is none in the first year, after
// coming back, without a date, for a member who left, one whose row says so, or one not in the cache.
func TestRankYears(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.db.setXP(member1, 300)
	h.db.setXP(member2, 200)
	e := newRankEnv(t, h)
	check := func(name string, a answered, want string) {
		t.Helper()
		got := ""
		for _, b := range rankOf(t, a).Badges {
			got += b.Words + "/" + b.Number + ";"
		}
		if inAlt := strings.Contains(a.alt, " year"); got != want || inAlt != (want != "") {
			t.Errorf("%s: badges %q, described %q; want %q", name, got, a.alt, want)
		}
	}
	ago := func(years, days int) time.Time { return clk.now().AddDate(-years, 0, -days) }
	quoted := func(at time.Time) string { return at.Format(`"` + time.RFC3339 + `"`) }

	check("invoker", e.run(rankCall{by: member1, perms: permSend, joined: quoted(ago(3, 1))}), "3 years/3;")
	check("first year", e.run(rankCall{by: member1, perms: permSend, joined: quoted(ago(0, 360))}), "")
	check("no date", e.run(rankCall{by: member1, perms: permSend, joined: "null"}), "")
	other := rankCall{by: member2, perms: permSend, target: member1, member: true, joined: quoted(ago(1, 1))}
	check("another member", e.run(other), "1 year/1;")
	other.member = false
	check("another who left", e.run(other), "")

	pick := func() answered {
		a, _ := e.press(boardPress{by: member2, id: "/levels/lb-member", pick: member1.String()})
		return a
	}
	cached := func(joined *time.Time) {
		h.client.Caches.AddMember(discord.Member{GuildID: discordtest.GuildID, User: discord.User{ID: member1, Username: "m"}, JoinedAt: joined})
	}
	check("not cached", pick(), "")
	old, back := ago(2, 1), ago(0, 1)
	cached(&old)
	check("cached", pick(), "2 years/2;")
	style := func(joined string) answered {
		a, _ := e.press(boardPress{by: member1, id: "/levels/style", joined: joined})
		return a
	}
	check("Style, the cache holding another date", style(quoted(ago(4, 1))), "4 years/4;")
	check("Style without a date, the cache holding one", style("null"), "")
	cached(&back)
	check("back since", pick(), "")
	cached(nil)
	check("cached without a date", pick(), "")

	who := h.m.memberOf(discord.User{ID: member1}, &discord.Member{JoinedAt: &old})
	if y := h.m.rankView(&who, storedRank{xp: 300, left: true}, h.m.thisWeek()).Years; y != 0 {
		t.Errorf("a row marked left: %d years, want none", y)
	}
	if y := h.m.rankView(&who, storedRank{}, h.m.thisWeek()).Years; y != 2 {
		t.Errorf("no row yet: %d years, want 2", y)
	}
}

// TestRankFixed: the badge is after the years, for the member the card is of, on every card there is, also for one who
// left; none at 0. Without a count, failing or hanging, the card comes without it, after
// 2 s.
func TestRankFixed(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.db.setXP(member1, 300)
	h.db.setXP(member2, 200)
	h.reports.fixed = map[snowflake.ID]int{member1: 1204}
	e := newRankEnv(t, h)
	check := func(name string, a answered, icons []card.Icon, words, alt string) {
		t.Helper()
		row := rankOf(t, a).Badges
		got, all := "", make([]card.Icon, len(row))
		for i, b := range row {
			got += b.Words + "/" + b.Number + ";"
			all[i] = b.Icon
		}
		if got != words || !slices.Equal(all, icons) || !strings.Contains(a.alt, alt) {
			t.Errorf("%s: badges %q %v, described %q; want %q %v, %q", name, got, all, a.alt, words, icons, alt)
		}
	}
	bug, both := []card.Icon{card.IconBug}, []card.Icon{card.IconClock, card.IconBug}
	joined := clk.now().AddDate(-2, 0, -1)
	mine := rankCall{by: member1, perms: permSend}
	check("own", e.run(mine), bug, "1,204 fixed/1,204;", ", 1,204 fixed")
	mine.joined = joined.Format(`"` + time.RFC3339 + `"`)
	check("with years", e.run(mine), both, "2 years/2;1,204 fixed/1,204;", ", 2 years, 1,204 fixed")
	check("none", e.run(rankCall{by: member2, perms: permSend}), nil, "", "")
	check("who left", e.run(rankCall{by: member2, perms: permSend, target: member1}), bug, "1,204 fixed/1,204;", ", 1,204 fixed")
	a, _ := e.press(boardPress{by: member2, id: "/levels/lb-member", pick: member1.String()})
	check("under a leaderboard", a, bug, "1,204 fixed/1,204;", ", 1,204 fixed")
	a, _ = e.press(boardPress{by: member1, id: "/levels/style"})
	check("Style", a, bug, "1,204 fixed/1,204;", ", 1,204 fixed")

	h.reports.err = errors.New("down")
	check("failing", e.run(mine), []card.Icon{card.IconClock}, "2 years/2;", ", 2 years")
	if n := h.logs.count(slog.LevelWarn, "count fixed issues"); n != 1 {
		t.Errorf("%d warnings, want 1", n)
	}
	synctest.Test(t, func(t *testing.T) {
		m := &Module{log: slog.New(slog.DiscardHandler), fixed: func(ctx context.Context, _ snowflake.ID) (int, error) {
			<-ctx.Done()
			return 0, ctx.Err()
		}}
		start := time.Now()
		if n := m.fixedOf(t.Context(), member1); n != 0 || time.Since(start) != db.HandlerTimeout {
			t.Errorf("a hanging count: %d after %v, want 0 after %v", n, time.Since(start), db.HandlerTimeout)
		}
	})
}

// TestRankViewKeepsMember: building the view leaves the interaction's member as it was.
func TestRankViewKeepsMember(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	nick, avatar := "nick", "abc"
	mem := &discord.Member{Nick: &nick, Avatar: &avatar}
	who := h.m.memberOf(discord.User{ID: member1, Username: "u"}, mem)
	v := h.m.rankView(&who, storedRank{xp: 10}, h.m.thisWeek())
	if mem.User.ID != 0 || mem.GuildID != 0 {
		t.Errorf("member changed: user %d, guild %d", mem.User.ID, mem.GuildID)
	}
	want := fmt.Sprintf("guilds/%d/users/%d/avatars/abc", discordtest.GuildID, member1)
	if v.Name != "nick" || v.Username != "u" || v.Avatar != want {
		t.Errorf("view = %+v, want the nickname, the username and the server avatar", v)
	}
}

// TestRankLocale: an ephemeral answer is in the member's Discord locale, a public one in the
// server's, and a refused public one (ephemeral) in the member's again.
func TestRankLocale(t *testing.T) {
	t.Parallel()
	cat := i18ntest.Translated(t, "de", map[string]string{
		"levels.card.level": "Stufe {level, number}",
		"levels.cmd_rank":   "Stufe und Rang zeigen",
	})
	shared := i18ntest.NewSharedLocale("en")
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.m.locales = i18n.NewLocales(cat, shared)
	h.db.setXP(member1, 300)
	e := newRankEnv(t, h)

	if mc := e.run(rankCall{by: member1, perms: permSend, locale: "de"}); rankOf(t, mc).Level != "Stufe 2" || !mc.ephemeral {
		t.Errorf("ephemeral, member in de: %+v, want German", mc)
	}
	if mc := e.run(rankCall{by: member1, perms: permSend, locale: "de", public: true}); rankOf(t, mc).Level != "Level 2" || mc.ephemeral {
		t.Errorf("public, member in de, server en: %+v, want English", mc)
	}
	shared.Set("de")
	clk.add(time.Minute)
	if mc := e.run(rankCall{by: member1, perms: permSend, locale: "en-US", public: true}); rankOf(t, mc).Level != "Stufe 2" || mc.ephemeral {
		t.Errorf("public, member in en, server de: %+v, want German", mc)
	}
	mc := e.run(rankCall{by: member1, perms: permSend, locale: "en-US", public: true})
	if !mc.ephemeral || rankOf(t, mc).Level != "Level 2" {
		t.Errorf("refused public, member in en, server de: %+v, want English", mc)
	}
	if got := h.m.Commands()[0].Create.DescriptionLocalizations; got[discord.LocaleGerman] != "Stufe und Rang zeigen" {
		t.Errorf("description localisations = %v, want German", got)
	}
}

// TestRankPseudo: every answer's own text comes from the catalog in en-XA; only the member's name
// is the server's.
func TestRankPseudo(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarnessIn(t, enabled(), clk.now, maxHeld, i18ntest.Pseudo(t))
	h.db.setXP(member1, 300)
	h.db.setXP(member2, 0)
	e := newRankEnv(t, h)
	got := make([]answered, 0, 9)
	for _, c := range []rankCall{
		{by: member1, perms: permSend},
		{by: member1, perms: permSend, public: true},
		{by: member1, perms: permSend, public: true},
		{by: member1, perms: discord.PermissionViewChannel, public: true, ch: chanB},
		{by: member1, perms: permSend, target: botUser, member: true, bot: true},
		{by: member1, perms: permSend, target: member2, member: true},
		{by: member3, perms: permSend},
	} {
		got = append(got, e.run(c))
	}
	h.say(t, member4, chanA) // unsaved XP only: not ranked
	got = append(got, e.run(rankCall{by: member4, perms: permSend}))
	n := 0
	for _, mc := range got {
		texts := []string{mc.content, strings.ReplaceAll(mc.alt, "Some *One*", "")}
		if r := mc.rank; r != nil {
			texts = append(texts, r.Level, r.Into, r.Total, r.Week, r.Place)
		}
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
	}
	if n < 20 {
		t.Errorf("only %d texts checked", n)
	}
}

// TestRankQuery: against Postgres, the rank counts the members in the server with more XP:
// ties share a rank (100, 50, 50, 10 rank 1, 2, 2, 4), members who left and rows with no XP
// are not counted and not ranked, another guild's rows don't count.
func TestRankQuery(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	ins := func(guild, user snowflake.ID, xp int64, left bool) {
		t.Helper()
		var at *time.Time
		if left {
			now := time.Now()
			at = &now
		}
		if _, err := pool.Exec(t.Context(), `INSERT INTO xp (guild_id, user_id, xp, messages, left_at) VALUES ($1, $2, $3, 7, $4)`,
			db.ID64(guild), db.ID64(user), xp, at); err != nil {
			t.Fatal(err)
		}
	}
	gone := snowflake.ID(1215000000000000199)
	zero := snowflake.ID(1215000000000000198)
	ins(discordtest.GuildID, member1, 100, false)
	ins(discordtest.GuildID, member2, 50, false)
	ins(discordtest.GuildID, member3, 50, false)
	ins(discordtest.GuildID, member4, 10, false)
	ins(discordtest.GuildID, gone, 1000, true)
	ins(discordtest.GuildID, zero, 0, false)
	ins(otherGuild, member5, 5000, false)
	r := pgRank{pool: pool, guild: discordtest.GuildID}
	for _, c := range []struct {
		user snowflake.ID
		ok   bool
		rank int64
		left bool
	}{
		{member1, true, 1, false},
		{member2, true, 2, false},
		{member3, true, 2, false},
		{member4, true, 4, false},
		{gone, true, 0, true},
		{zero, true, 0, false},
		{member5, false, 0, false},
	} {
		got, ok, err := r.rank(t.Context(), c.user, 0)
		if err != nil {
			t.Fatal(err)
		}
		if ok != c.ok || got.rank != c.rank || got.left != c.left || (ok && got.messages != 7) {
			t.Errorf("rank(%d) = %+v, %v; want rank %d, left %v, found %v", c.user, got, ok, c.rank, c.left, c.ok)
		}
	}
}

// TestRankCommandPostgres: through the module over Postgres, a member who left is shown with their
// XP, not ranked; a member with a stored row of 0 XP has none yet.
func TestRankCommandPostgres(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO xp (guild_id, user_id, xp, messages, left_at)
		VALUES ($1, $2, 300, 9, NULL), ($1, $3, 5000, 90, now()), ($1, $4, 0, 1, NULL)`,
		db.ID64(discordtest.GuildID), db.ID64(member1), db.ID64(member2), db.ID64(member3)); err != nil {
		t.Fatal(err)
	}
	h := pgModule(t, pool, discordtest.GuildID, newClock())
	e := newRankEnv(t, h)
	mc := e.run(rankCall{by: member1, perms: permSend, target: member2})
	if rankOf(t, mc).Place != "" || mc.rank.Total != "5,000 XP" || mc.rank.Week != "" {
		t.Errorf("left member: %+v, want 5,000 XP, not ranked", mc.rank)
	}
	if mc.rank.Name != "Some *One* 102" {
		t.Errorf("left member's name %q, want their user name", mc.rank.Name)
	}
	if mc := e.run(rankCall{by: member1, perms: permSend}); rankOf(t, mc).Place != "#1" {
		t.Errorf("member 1: %+v, want #1 (the left member above isn't counted)", mc.rank)
	}
	if mc := e.run(rankCall{by: member1, perms: permSend, target: member3, member: true}); mc.content != "No XP yet." {
		t.Errorf("0 XP: %+v, want No XP yet.", mc)
	}
}

// TestRankPlan: the rank count uses xp_rank_idx under the generic plan a reused prepared
// statement may get (the count repeats the index's predicate), and under the custom plan, at
// 50,000 rows (the server's size) plus 10,000 members who left; and the import check looks up the
// one member in xp_changes_member_idx, every member having been imported.
func TestRankPlan(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	const rows, left = 50_000, 10_000
	testdb.Seed(t, pool, "xp", []string{"guild_id", "user_id", "xp", "messages", "left_at"}, rows+left, func(i int) []any {
		var at *time.Time
		if i >= rows {
			now := time.Now()
			at = &now
		}
		return []any{db.ID64(discordtest.GuildID), int64(1_000_000 + i), int64((i * 7919) % 200_000), int64(1), at}
	})
	testdb.Seed(t, pool, "xp_changes", []string{"guild_id", "user_id", "via", "old_xp", "new_xp"}, rows+left, func(i int) []any {
		return []any{db.ID64(discordtest.GuildID), int64(1_000_000 + i), "import", int64(0), int64(1)}
	})
	q := generatedQuery(t, "memberRank")
	err := db.Read(t.Context(), pool, func(tx db.DBTX) error {
		for _, explain := range []struct {
			name string
			fn   func(testing.TB, db.DBTX, string, ...any) testdb.Plan
		}{{"custom", testdb.Explain}, {"generic", testdb.ExplainGeneric}} {
			p := explain.fn(t, tx, q, db.ID64(discordtest.GuildID), int64(1_000_000+rows/2), week(20_000).date())
			found, imported := false, false
			for _, n := range nodes(p.Root) {
				if (n.Relation == "xp" || n.Relation == "xp_changes") && strings.HasSuffix(n.Type, "Seq Scan") {
					t.Errorf("%s: sequential scan of %s in %s", explain.name, n.Relation, p.JSON)
				}
				if n.Index == "xp_rank_idx" {
					found = true
				}
				if n.Index == "xp_changes_member_idx" && n.ActualRows == 1 && n.RemovedByFilter == 0 {
					imported = true
				}
			}
			if !found {
				t.Errorf("%s: xp_rank_idx not used in %s", explain.name, p.JSON)
			}
			if !imported {
				t.Errorf("%s: xp_changes_member_idx not used by member in %s", explain.name, p.JSON)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// nodes is n and every node below it.
func nodes(n testdb.Node) []testdb.Node {
	out := make([]testdb.Node, 0, 1+len(n.Plans))
	out = append(out, n)
	for _, c := range n.Plans {
		out = append(out, nodes(c)...)
	}
	return out
}

// generatedQuery is the SQL of the generated query constant name.
func generatedQuery(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("internal", "queries", "queries.sql.go"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(src), "const "+name+" = `")
	if !ok {
		t.Fatalf("no generated query %s", name)
	}
	q, _, _ := strings.Cut(rest, "`")
	return q
}
