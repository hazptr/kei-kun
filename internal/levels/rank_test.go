package levels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const (
	botUser  = snowflake.ID(1215000000000000301)
	stranger = snowflake.ID(1215000000000000302) // no row anywhere
	permSend = discord.PermissionSendMessages | discord.PermissionViewChannel
)

// rankCommand is the module as the host sees /rank and /leaderboard: its commands and the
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

// newRankEnv mounts h's /rank on a host.
func newRankEnv(t *testing.T, h *harness) *rankEnv {
	t.Helper()
	hst := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID,
		Intents: gateway.IntentGuilds, Inline: true,
		Access: accesstest.New(t, accesstest.Roles(nil, nil)), Members: h.client.Caches,
	}, slog.New(slog.DiscardHandler))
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
	public bool
	fail   bool // every response fails, as a lost interaction would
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

// run sends c and returns its one response's message.
func (e *rankEnv) run(c rankCall) discord.MessageCreate {
	e.t.Helper()
	if c.ch == 0 {
		c.ch = chanA
	}
	if c.locale == "" {
		c.locale = "en-US"
	}
	opts, resolved := []string{}, `{}`
	if c.target != 0 {
		opts = append(opts, fmt.Sprintf(`{"type":6,"name":%q,"value":"%d"}`, optMember, c.target))
		members := ""
		if c.member {
			members = fmt.Sprintf(`,"members":{"%d":{"roles":[],"joined_at":"2026-01-01T00:00:00Z","permissions":"0"}}`, c.target)
		}
		resolved = fmt.Sprintf(`{"users":{"%d":%s}%s}`, c.target, userJSON(c.target, c.bot), members)
	}
	if c.public {
		opts = append(opts, fmt.Sprintf(`{"type":5,"name":%q,"value":true}`, optPublic))
	}
	payload := fmt.Sprintf(`{"type":2,"id":"1","application_id":"2","token":"t","guild_id":"%d","channel_id":"%d",
		"channel":{"id":"%d","type":0,"guild_id":"%d","name":"general"},
		"member":{"user":%s,"roles":[],"joined_at":"2026-01-01T00:00:00Z","permissions":"%d"},"locale":%q,
		"data":{"type":1,"id":"4","name":"rank","options":[%s],"resolved":%s}}`,
		discordtest.GuildID, c.ch, c.ch, discordtest.GuildID, userJSON(c.by, false), c.perms, c.locale,
		strings.Join(opts, ","), resolved)
	ev, got := discordtest.Slash(e.h.client, payload)
	if c.fail {
		got.Fail(errors.New("interaction lost"))
	}
	e.host.OnEvent(ev)
	resp := got.All()
	if len(resp) == 0 || (!c.fail && len(resp) != 1) {
		e.t.Fatalf("responses = %+v, want one", resp)
	}
	mc, ok := resp[0].Data.(discord.MessageCreate)
	if !ok {
		e.t.Fatalf("response = %+v, want a message", resp[0])
	}
	if mc.AllowedMentions == nil || len(mc.AllowedMentions.Parse) != 0 || len(mc.AllowedMentions.Users) != 0 ||
		len(mc.AllowedMentions.Roles) != 0 || mc.AllowedMentions.RepliedUser {
		e.t.Errorf("allowed mentions = %+v, want none", mc.AllowedMentions)
	}
	return mc
}

func ephemeral(mc discord.MessageCreate) bool { return mc.Flags.Has(discord.MessageFlagEphemeral) }

// field is the value of the embed's field named name.
func field(t *testing.T, mc discord.MessageCreate, name string) string {
	t.Helper()
	if len(mc.Embeds) != 1 {
		t.Fatalf("answer %+v, want one embed", mc)
	}
	for _, f := range mc.Embeds[0].Fields {
		if f.Name == name {
			return f.Value
		}
	}
	t.Fatalf("no field %q in %+v", name, mc.Embeds[0].Fields)
	return ""
}

// TestRenderGolden: EmbedRenderer's answers in en and en-XA, against testdata/rank.golden
// (GOLDEN_UPDATE=1 rewrites it): ranked with an avatar, not ranked at level 0, at the cap.
func TestRenderGolden(t *testing.T) {
	t.Parallel()
	views := []RankView{
		{
			Member: member1, Name: "Some *One*", Avatar: "https://cdn.example/a.png", Level: 5, XP: 1234,
			Into: 1234 - Cum(5), Need: Need(5), Rank: 2, Messages: 4321,
		},
		{Member: member2, Name: "# plain\nname", Level: 0, XP: 40, Into: 40, Need: Need(0), Messages: 3},
		{
			Member: member3, Name: "top", Level: MaxLevel, XP: MaxXP, Into: MaxXP - Cum(MaxLevel), Need: Need(MaxLevel),
			Rank: 1, Messages: 1_000_000,
		},
	}
	var b strings.Builder
	for _, loc := range []struct {
		name string
		p    *i18n.Printer
	}{{"en", i18ntest.Catalog(t).Printer()}, {"en-XA", i18ntest.Pseudo(t)}} {
		for _, v := range views {
			mc, err := EmbedRenderer{}.Render(t.Context(), loc.p, v)
			if err != nil {
				t.Fatal(err)
			}
			out, err := json.MarshalIndent(mc, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "%s %d\n%s\n", loc.name, v.Member, out)
		}
	}
	golden(t, filepath.Join("testdata", "rank.golden"), b.String())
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

// TestBar: the progress bar rounds down and is full only at the level's end.
func TestBar(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		into, need int64
		filled     int
	}{{0, 100, 0}, {4, 100, 0}, {5, 100, 1}, {99, 100, 19}, {100, 100, 20}, {5, 0, 0}, {-1, 100, 0}} {
		got := bar(c.into, c.need)
		if n := strings.Count(got, "█"); n != c.filled || strings.Count(got, "░") != barCells-c.filled {
			t.Errorf("bar(%d, %d) = %q, want %d filled of %d", c.into, c.need, got, c.filled, barCells)
		}
	}
}

// TestRankAnswers: the answers over the fake: unsaved XP added to the shown XP and messages (the
// rank stays the stored one), a member with only unsaved XP not ranked, the invoker by default,
// a bot refused, a member with no XP, levels off; each ephemeral, pinging nobody.
func TestRankAnswers(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.db.setXP(member1, 300)
	h.db.msgs[member1] = 10
	h.db.setXP(member2, 500)
	e := newRankEnv(t, h)

	before := e.run(rankCall{by: member2, perms: permSend, target: member1, member: true})
	if got := field(t, before, "XP"); got != "300" {
		t.Fatalf("XP = %q, want the stored 300", got)
	}
	h.say(t, member1, chanA)
	got, ok := h.entry(member1)
	if !ok || got.xp == 0 {
		t.Fatal("no unsaved award")
	}
	mc := e.run(rankCall{by: member2, perms: permSend, target: member1, member: true})
	if !ephemeral(mc) {
		t.Error("answer not ephemeral")
	}
	total := 300 + int64(got.xp)
	if v := field(t, mc, "XP"); v != fmt.Sprint(total) {
		t.Errorf("XP = %q, want stored plus unsaved %d", v, total)
	}
	if v := field(t, mc, "Messages"); v != "11" {
		t.Errorf("messages = %q, want 11", v)
	}
	if v := field(t, mc, "Rank"); v != "#2" {
		t.Errorf("rank = %q, want #2", v)
	}
	if v := field(t, mc, "Level"); v != fmt.Sprint(Level(total)) {
		t.Errorf("level = %q, want %d", v, Level(total))
	}
	if mc.Embeds[0].Title != `Some \*One\* 101` || mc.Embeds[0].Thumbnail == nil ||
		!strings.Contains(mc.Embeds[0].Thumbnail.URL, "a1b2c3") {
		t.Errorf("title %q, thumbnail %+v: want the escaped name and the avatar", mc.Embeds[0].Title, mc.Embeds[0].Thumbnail)
	}

	// The invoker by default; one with only unsaved XP shows it, not ranked.
	h.say(t, member3, chanA)
	mc = e.run(rankCall{by: member3, perms: permSend})
	if v := field(t, mc, "Rank"); v != "Not ranked" {
		t.Errorf("unsaved only: rank %q, want Not ranked", v)
	}
	if mc.Embeds[0].Title != `Some \*One\* 103` || mc.Embeds[0].Thumbnail != nil {
		t.Errorf("title %q, thumbnail %+v: want the invoker, no avatar", mc.Embeds[0].Title, mc.Embeds[0].Thumbnail)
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
		if mc := e.run(c.call); mc.Content != c.want || !ephemeral(mc) || len(mc.Embeds) != 0 {
			t.Errorf("%s: answer %+v, want ephemeral %q", c.name, mc, c.want)
		}
	}
	h.set.update(func(s *Settings) { s.Enabled = false })
	if mc := e.run(rankCall{by: member2, perms: permSend, target: member1, member: true, public: true}); mc.Content != "Off." || !ephemeral(mc) {
		t.Errorf("off: answer %+v, want ephemeral Off.", mc)
	}
}

// TestRankPublicLimit: a public answer goes in the channel, then the channel's next within 30 s
// comes ephemerally with the cooldown; another channel isn't limited; after 30 s the channel may
// again; a member who can't send there gets it ephemerally; a public answer that fails to send
// gives its slot back.
func TestRankPublicLimit(t *testing.T) {
	t.Parallel()
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.db.setXP(member1, 300)
	e := newRankEnv(t, h)
	call := rankCall{by: member1, perms: permSend, public: true}

	if mc := e.run(call); ephemeral(mc) || mc.Content != "" {
		t.Fatalf("first: %+v, want public", mc)
	}
	clk.add(10 * time.Second)
	mc := e.run(call)
	want := fmt.Sprintf("Public answers: cooldown <t:%d:R>", clk.now().Add(20*time.Second).Unix())
	if !ephemeral(mc) || mc.Content != want || len(mc.Embeds) != 1 {
		t.Errorf("second: %+v, want ephemeral under %q", mc, want)
	}
	other := call
	other.ch = chanB
	if mc := e.run(other); ephemeral(mc) {
		t.Errorf("other channel: %+v, want public", mc)
	}
	clk.add(20 * time.Second)
	if mc := e.run(call); ephemeral(mc) {
		t.Errorf("after 30 s: %+v, want public", mc)
	}
	clk.add(time.Minute)
	denied := call
	denied.perms = discord.PermissionViewChannel
	if mc := e.run(denied); !ephemeral(mc) || mc.Content != "Public answers: not allowed here." {
		t.Errorf("no send: %+v, want ephemeral, not allowed", mc)
	}
	// Not allowed counts nothing: the channel is still free.
	if _, ok := h.m.public.allow(chanA, h.m.mono()); !ok {
		t.Error("a refused answer took the channel's slot")
	}

	// A post that fails gives the slot back.
	at := h.m.mono().Add(time.Hour)
	if _, ok := h.m.public.allow(chanB, at); !ok {
		t.Fatal("chanB limited")
	}
	h.m.public.release(chanB, at)
	if _, ok := h.m.public.allow(chanB, at.Add(time.Second)); !ok {
		t.Error("a released slot still held")
	}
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
	if mc := e.run(failing); ephemeral(mc) {
		t.Fatalf("failing post: %+v, want a public attempt", mc)
	}
	if mc := e.run(call); ephemeral(mc) || mc.Content != "" {
		t.Errorf("after a failed post: %+v, want public (the slot released)", mc)
	}
	if mc := e.run(call); !ephemeral(mc) {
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
	want := strings.Repeat("█", barCells) + "\nMax level"
	if d := mc.Embeds[0].Description; d != want {
		t.Errorf("description = %q, want %q", d, want)
	}
	if v := field(t, mc, "Level"); v != fmt.Sprint(MaxLevel) {
		t.Errorf("level = %q, want %d", v, MaxLevel)
	}
	if v := field(t, mc, "XP"); v != "1,000,000,000" {
		t.Errorf("XP = %q, want the cap", v)
	}
}

// TestRankViewKeepsMember: building the view leaves the interaction's member as it was.
func TestRankViewKeepsMember(t *testing.T) {
	t.Parallel()
	h := newHarness(t, enabled(), newClock().now, maxHeld)
	nick, avatar := "nick", "abc"
	mem := &discord.Member{Nick: &nick, Avatar: &avatar}
	v := h.m.rankView(discord.User{ID: member1, Username: "u"}, mem, storedRank{xp: 10})
	if mem.User.ID != 0 || mem.GuildID != 0 {
		t.Errorf("member changed: user %d, guild %d", mem.User.ID, mem.GuildID)
	}
	if v.Name != "nick" || !strings.Contains(v.Avatar, "abc") || !strings.Contains(v.Avatar, discordtest.GuildID.String()) {
		t.Errorf("view = %+v, want the nickname and the server avatar", v)
	}
}

// TestPublicLimitBound: the limit holds at most maxLimited channels, evicting the expired ones,
// else the oldest; a release after a later answer keeps the later one.
func TestPublicLimitBound(t *testing.T) {
	t.Parallel()
	l := newPublicLimit()
	t0 := newClock().now()
	for i := range maxLimited {
		l.allow(snowflake.ID(i+1), t0.Add(time.Duration(i)*time.Millisecond))
	}
	if _, ok := l.allow(snowflake.ID(maxLimited+1), t0.Add(time.Second)); !ok || len(l.last) != maxLimited {
		t.Fatalf("a new channel at the bound: %d held, want %d", len(l.last), maxLimited)
	}
	if _, ok := l.last[1]; ok {
		t.Error("the oldest channel kept")
	}
	if _, ok := l.allow(snowflake.ID(maxLimited+2), t0.Add(publicEvery+500*time.Millisecond)); !ok || len(l.last) != 501 {
		t.Errorf("after expiry: %d held, want the 500 unexpired and the new one", len(l.last))
	}
	l.release(snowflake.ID(maxLimited+2), t0) // not the answer's time: kept
	if _, ok := l.last[snowflake.ID(maxLimited+2)]; !ok {
		t.Error("a release of an earlier answer dropped a later one")
	}
}

// TestRankLocale: an ephemeral answer is in the member's Discord locale, a public one in the
// server's, and a refused public one (ephemeral) in the member's again.
func TestRankLocale(t *testing.T) {
	t.Parallel()
	cat := i18ntest.Translated(t, "de", map[string]string{
		"levels.rank.level": "Stufe",
		"levels.cmd_rank":   "Stufe und Rang zeigen",
	})
	shared := i18ntest.NewSharedLocale("en")
	clk := newClock()
	h := newHarness(t, enabled(), clk.now, maxHeld)
	h.m.locales = i18n.NewLocales(cat, shared)
	h.db.setXP(member1, 300)
	e := newRankEnv(t, h)

	if mc := e.run(rankCall{by: member1, perms: permSend, locale: "de"}); field(t, mc, "Stufe") != "2" || !ephemeral(mc) {
		t.Errorf("ephemeral, member in de: %+v, want German", mc)
	}
	if mc := e.run(rankCall{by: member1, perms: permSend, locale: "de", public: true}); field(t, mc, "Level") != "2" || ephemeral(mc) {
		t.Errorf("public, member in de, server en: %+v, want English", mc)
	}
	shared.Set("de")
	clk.add(time.Minute)
	if mc := e.run(rankCall{by: member1, perms: permSend, locale: "en-US", public: true}); field(t, mc, "Stufe") != "2" || ephemeral(mc) {
		t.Errorf("public, member in en, server de: %+v, want German", mc)
	}
	mc := e.run(rankCall{by: member1, perms: permSend, locale: "en-US", public: true})
	if !ephemeral(mc) || !strings.HasPrefix(mc.Content, "Public answers: cooldown") || field(t, mc, "Level") != "2" {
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
	got := make([]discord.MessageCreate, 0, 9)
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
	h.set.update(func(s *Settings) { s.Enabled = false })
	got = append(got, e.run(rankCall{by: member1, perms: permSend}))
	n := 0
	for _, mc := range got {
		texts := []string{mc.Content}
		for _, em := range mc.Embeds {
			texts = append(texts, em.Description)
			for _, f := range em.Fields {
				texts = append(texts, f.Name, f.Value)
			}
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
		user     snowflake.ID
		ok       bool
		rank     int64
		inServer bool
	}{
		{member1, true, 1, true},
		{member2, true, 2, true},
		{member3, true, 2, true},
		{member4, true, 4, true},
		{gone, true, 0, false},
		{zero, true, 0, true},
		{member5, false, 0, false},
	} {
		got, ok, err := r.rank(t.Context(), c.user)
		if err != nil {
			t.Fatal(err)
		}
		if ok != c.ok || got.rank != c.rank || (ok && (got.inServer != c.inServer || got.messages != 7)) {
			t.Errorf("rank(%d) = %+v, %v; want rank %d, in server %v, found %v", c.user, got, ok, c.rank, c.inServer, c.ok)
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
	if field(t, mc, "Rank") != "Not ranked" || field(t, mc, "XP") != "5,000" || field(t, mc, "Messages") != "90" {
		t.Errorf("left member: %+v, want 5,000 XP, not ranked", mc.Embeds[0].Fields)
	}
	if mc.Embeds[0].Title != `Some \*One\* 102` {
		t.Errorf("left member's title %q, want their user name", mc.Embeds[0].Title)
	}
	if mc := e.run(rankCall{by: member1, perms: permSend}); field(t, mc, "Rank") != "#1" {
		t.Errorf("member 1: %+v, want #1 (the left member above isn't counted)", mc.Embeds[0].Fields)
	}
	if mc := e.run(rankCall{by: member1, perms: permSend, target: member3, member: true}); mc.Content != "No XP yet." {
		t.Errorf("0 XP: %+v, want No XP yet.", mc)
	}
}

// TestRankPlan: the rank count uses xp_rank_idx under the generic plan a reused prepared
// statement may get (the count repeats the index's predicate), and under the custom plan, at
// 50,000 rows (the server's size) plus 10,000 members who left.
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
	q := generatedQuery(t, "memberRank")
	err := db.Read(t.Context(), pool, func(tx db.DBTX) error {
		for _, explain := range []struct {
			name string
			fn   func(testing.TB, db.DBTX, string, ...any) testdb.Plan
		}{{"custom", testdb.Explain}, {"generic", testdb.ExplainGeneric}} {
			p := explain.fn(t, tx, q, db.ID64(discordtest.GuildID), int64(1_000_000+rows/2))
			found := false
			for _, n := range nodes(p.Root) {
				if n.Relation == "xp" && strings.HasSuffix(n.Type, "Seq Scan") {
					t.Errorf("%s: sequential scan of xp in %s", explain.name, p.JSON)
				}
				if n.Index == "xp_rank_idx" {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: xp_rank_idx not used in %s", explain.name, p.JSON)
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
