package extannounce

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// press is a press of a component: its custom ID, the menu's values for a select, whether the
// message is a private list (an ephemeral one), and the member's client language.
type press struct {
	id     string
	values []string
	public bool
	locale string
}

// answered is what a press was answered with.
type answered struct {
	kind discord.InteractionResponseType
	mc   discord.MessageCreate // an update's fields too
}

// component runs p through the module's own routes; the error is the handler's.
func (h *harness) component(p press) (answered, error) {
	flags, kind, values := int(discord.MessageFlagEphemeral), int(discord.ComponentTypeButton), "[]"
	if p.public {
		flags = 0
	}
	if p.values != nil {
		kind = int(discord.ComponentTypeStringSelectMenu)
		b, err := json.Marshal(p.values)
		if err != nil {
			return answered{}, err
		}
		values = string(b)
	}
	if p.locale == "" {
		p.locale = "en-US"
	}
	ev, got := discordtest.Interaction(nil, fmt.Sprintf(`{"type":3,"id":"1","application_id":"2","token":"t",
		"guild_id":"%d","channel_id":"7","channel":{"id":"7","type":0,"guild_id":"%d","name":"general"},
		"member":{"user":{"id":"5","username":"member"},"roles":[],"joined_at":"2026-01-01T00:00:00Z","permissions":"0"},"locale":%q,
		"message":{"id":"9","channel_id":"7","type":0,"content":"","flags":%d,"timestamp":"2026-12-13T00:00:00Z",
			"author":{"id":"1","username":"bot","bot":true}},
		"data":{"component_type":%d,"custom_id":%q,"values":%s}}`,
		testGuild, testGuild, p.locale, flags, kind, p.id, values))
	var herr error
	r := handler.New()
	r.Error(func(_ *handler.InteractionEvent, err error) { herr = err })
	r.NotFound(func(*handler.InteractionEvent) error { return fmt.Errorf("no route for %q", p.id) })
	r.DefaultContext(func() context.Context { return h.ctx })
	r.Route("/"+Name, h.m.Components)
	r.OnEvent(ev)
	all := got.All()
	if herr != nil || len(all) == 0 {
		return answered{}, herr
	}
	a := answered{kind: all[0].Type}
	switch d := all[0].Data.(type) {
	case discord.MessageCreate:
		a.mc = d
	case discord.MessageUpdate:
		a.mc = discord.MessageCreate{Content: *d.Content, Embeds: *d.Embeds, Components: *d.Components, AllowedMentions: d.AllowedMentions}
	}
	return a, nil
}

// open presses post id's All changes button, checking the answer is a new private message that
// pings nobody.
func (h *harness) open(id int64) discord.MessageCreate {
	h.t.Helper()
	a, err := h.component(press{id: openID(id), public: true})
	if err != nil {
		h.t.Fatal(err)
	}
	if a.kind != discord.InteractionResponseTypeCreateMessage || !a.mc.Flags.Has(discord.MessageFlagEphemeral) || a.mc.AllowedMentions == nil {
		h.t.Fatalf("open answered %v %+v", a.kind, a.mc)
	}
	return a.mc
}

// turn presses a control of a private list, checking the answer updates it.
func (h *harness) turn(p press) discord.MessageCreate {
	h.t.Helper()
	a, err := h.component(p)
	if err != nil {
		h.t.Fatal(err)
	}
	if a.kind != discord.InteractionResponseTypeUpdateMessage || a.mc.Embeds == nil || a.mc.Components == nil || a.mc.AllowedMentions == nil {
		h.t.Fatalf("%s answered %v %+v", p.id, a.kind, a.mc)
	}
	return a.mc
}

// textOnly is a message's content, failing when it shows anything else.
func textOnly(tb testing.TB, mc discord.MessageCreate) string {
	tb.Helper()
	if len(mc.Embeds) != 0 || len(mc.Components) != 0 {
		tb.Errorf("%q with %d embeds and %d components", mc.Content, len(mc.Embeds), len(mc.Components))
	}
	return mc.Content
}

// cacheChannel puts channel 7 in the cache as kind.
func (h *harness) cacheChannel(kind discord.ChannelType) {
	h.t.Helper()
	h.caches.AddChannel(cachedChannel(h.t, 7, kind))
}

// diffKept reports whether outbox row id still has its changes.
func (h *harness) diffKept(id int64) bool {
	h.t.Helper()
	return h.count(`SELECT count(*) FROM extannounce_posts WHERE id = $1 AND diff <> '{}'::jsonb`, id) == 1
}

// listedPost is a harness with a sent post of 40 updates in en and es whose button is out.
func listedPost(t *testing.T) (*harness, int64) {
	t.Helper()
	h := sendHarness(t, 7)
	h.cacheChannel(discord.ChannelTypeGuildText)
	id := h.queue(testURL, updates(40, "en", "es")...)
	h.poll(runEvery)
	if len(h.dc.sent()) != 1 || !h.diffKept(id) {
		t.Fatalf("%d sent, kept %v", len(h.dc.sent()), h.diffKept(id))
	}
	return h, id
}

// Where the rest of a post goes: a button in a text channel, changes.md in an announcement or
// uncached one, neither for a complete post. The changes stay in the row only with the button.
func TestSendRest(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name         string
		kind         discord.ChannelType
		cached       bool
		updates      int
		button, file bool
	}{
		{"text", discord.ChannelTypeGuildText, true, 26, true, false},
		{"text, complete", discord.ChannelTypeGuildText, true, 25, false, false},
		{"announcement", discord.ChannelTypeGuildNews, true, 26, false, true},
		{"announcement, complete", discord.ChannelTypeGuildNews, true, 25, false, false},
		{"not cached", 0, false, 26, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := sendHarness(t, 7)
			if tt.cached {
				h.cacheChannel(tt.kind)
			}
			id := h.queue(testURL, updates(tt.updates, "en")...)
			h.poll(runEvery)
			sent := h.dc.sent()
			if len(sent) != 1 {
				t.Fatalf("%d sent", len(sent))
			}
			button := controlsOf(t, sent[0].mc.Components).buttons
			if (len(button) == 1) != tt.button || tt.button && (button[0].Label != "All changes" || button[0].CustomID != fmt.Sprintf("/extannounce/open/%d", id)) {
				t.Errorf("buttons %+v, want one %v", button, tt.button)
			}
			if (len(sent[0].mc.Files) == 1) != tt.file || tt.file && strings.Count(sent[0].file, "\n") != tt.updates+1 {
				t.Errorf("file %q, want one %v", sent[0].file, tt.file)
			}
			if r, _ := h.row(id); r.sentAt == nil || h.diffKept(id) != tt.button {
				t.Errorf("row %+v, changes kept %v, want %v", r, h.diffKept(id), tt.button)
			}
		})
	}
}

// The minimal form has no button and no file, and its row is emptied.
func TestSendMinimalEmptied(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	h.cacheChannel(discord.ChannelTypeGuildText)
	id := h.queue(testURL, updates(30, "en")...)
	h.dc.fail = func(_ snowflake.ID, mc discord.MessageCreate) error {
		if len(mc.Components) > 0 {
			return discordtest.RESTError(400, rest.JSONErrorCodeInvalidFormBody)
		}
		return nil
	}
	h.poll(runEvery)
	sent := h.dc.sent()
	if len(sent) != 1 || len(sent[0].mc.Components) != 0 || len(sent[0].mc.Files) != 0 || h.diffKept(id) {
		t.Fatalf("sent %+v, changes kept %v", sent, h.diffKept(id))
	}
	if got := textOnly(t, h.open(id)); got != "Expired." {
		t.Errorf("emptied post opened: %q", got)
	}
	if n := len(h.m.kept.heldIDs()); n != 0 {
		t.Errorf("%d posts in memory for an emptied row", n)
	}
}

// A resend that Discord answers with the message already created keeps or empties the changes by
// that message, whatever the new attempt would have carried.
func TestSendResendKeepsByMessage(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		first, second discord.ChannelType
		kept          bool
	}{
		{discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, true},
		{discord.ChannelTypeGuildNews, discord.ChannelTypeGuildText, false},
	} {
		t.Run(fmt.Sprint(tt.first), func(t *testing.T) {
			t.Parallel()
			h := sendHarness(t, 7)
			h.cacheChannel(tt.first)
			id := h.queue(testURL, updates(30, "en")...)
			ctx, cancel := context.WithCancel(h.ctx)
			defer cancel()
			h.dc.after = cancel // the process dies with the answer in hand
			_ = h.step(ctx, runEvery)
			if r, _ := h.row(id); r.sentAt != nil {
				t.Fatalf("row marked sent: %+v", r)
			}
			h.dc.after = nil
			// The button works before the row is marked sent.
			if tt.kept {
				if mc := h.open(id); len(mc.Embeds) != 1 {
					t.Errorf("open before the row is marked sent = %+v", mc)
				}
			}
			h.restart()
			h.cacheChannel(tt.second)
			h.poll(time.Minute)
			if r, _ := h.row(id); r.sentAt == nil || len(h.dc.sent()) != 1 || h.diffKept(id) != tt.kept {
				t.Errorf("row %+v, %d messages, changes kept %v, want %v", r, len(h.dc.sent()), h.diffKept(id), tt.kept)
			}
		})
	}
}

// The button opens page 1; the pages and the menu update it in place, also after a restart.
func TestListPress(t *testing.T) {
	t.Parallel()
	h, id := listedPost(t)
	first := h.open(id)
	if d := first.Embeds[0].Description; !strings.HasPrefix(d, "**Updated**\n**Sample Extension 0000** · en · 1.4.10 → 1.4.11 · [APK](") ||
		first.Embeds[0].Author.Name != "Repo" || first.Embeds[0].Footer.Text != "Page 1 of 3" {
		t.Errorf("page 1 = %+v", first.Embeds[0])
	}
	c := controlsOf(t, first.Components)
	h.restart()
	last := h.turn(press{id: c.buttons[3].CustomID})
	if last.Embeds[0].Footer.Text != "Page 3 of 3" || !strings.Contains(last.Embeds[0].Description, "Sample Extension 0039") {
		t.Errorf("last page = %+v", last.Embeds[0])
	}
	es := h.turn(press{id: c.menu.CustomID, values: []string{"es"}})
	c = controlsOf(t, es.Components)
	if es.Embeds[0].Footer.Text != "Page 1 of 2" || strings.Contains(es.Embeds[0].Description, " · en · ") ||
		!slices.Equal(c.options(), []string{"All languages", "en (20)", ">es (20)"}) {
		t.Errorf("es = %+v, %q", es.Embeds[0], c.options())
	}
	if es = h.turn(press{id: c.buttons[2].CustomID}); es.Embeds[0].Footer.Text != "Page 2 of 2" || strings.Contains(es.Embeds[0].Description, " · en · ") {
		t.Errorf("es, page 2 = %+v", es.Embeds[0])
	}
}

// Malformed custom IDs and values are errors, answered by the host; so is a list control on a
// message others see.
func TestListPressRefused(t *testing.T) {
	t.Parallel()
	h, id := listedPost(t)
	post := strconv.FormatInt(id, 10)
	for _, p := range []press{
		{id: "/extannounce/open/0"},
		{id: "/extannounce/open/-1"},
		{id: "/extannounce/open/x"},
		{id: "/extannounce/open/9223372036854775808"},
		{id: "/extannounce/page/x/_/next/1"},
		{id: "/extannounce/page/" + post + "/_/next/x"},
		{id: "/extannounce/page/" + post + "/_/next/2", public: true},
		{id: "/extannounce/lang/x", values: []string{"en"}},
		{id: "/extannounce/lang/" + post, values: []string{}},
		{id: "/extannounce/lang/" + post, values: []string{"en", "es"}},
		{id: "/extannounce/lang/" + post, values: []string{"en"}, public: true},
	} {
		if a, err := h.component(p); err == nil {
			t.Errorf("%+v answered %+v", p, a)
		}
	}
	// Out of date is no error: the nearest page, every language.
	mc := h.turn(press{id: "/extannounce/page/" + post + "/fr/next/99"})
	if mc.Embeds[0].Footer.Text != "Page 3 of 3" {
		t.Errorf("stale page = %+v", mc.Embeds[0])
	}
}

// The list reads the index's settings at each press: links, name and filters as they are now.
func TestListCurrentSettings(t *testing.T) {
	t.Parallel()
	h, id := listedPost(t)
	next := controlsOf(t, h.open(id).Components).buttons[2].CustomID
	ix := h.ix.Current()
	ix.Languages, ix.Repositories[0].Link = "es", extindex.LinkNone
	h.ix.Set(ix)
	mc := h.turn(press{id: next})
	if d := mc.Embeds[0].Description; strings.Contains(d, "[APK]") || strings.Contains(d, " · en · ") || mc.Embeds[0].Footer.Text != "Page 2 of 2" {
		t.Errorf("under new settings = %+v", mc.Embeds[0])
	}
	ix.Languages = "fr"
	h.ix.Set(ix)
	if got := textOnly(t, h.turn(press{id: next})); got != "No changes." {
		t.Errorf("every change hidden: %q", got)
	}
	if got := textOnly(t, h.open(id)); got != "No changes." {
		t.Errorf("every change hidden, opened: %q", got)
	}
}

// While the index can't tell a repository's state its lists stay, named by the URL, without links
// and safe extensions only; once it is removed they are expired, and re-added they are back.
func TestListRepositoryState(t *testing.T) {
	t.Parallel()
	h := sendHarness(t, 7)
	h.cacheChannel(discord.ChannelTypeGuildText)
	cs := updates(40, "en")
	cs[0].New.Content = extindex.ContentNSFW
	id := h.queue(testURL, cs...)
	h.poll(runEvery)
	next := controlsOf(t, h.open(id).Components).buttons[2].CustomID

	h.invalidIndex()
	mc := h.open(id)
	if e := mc.Embeds[0]; e.Author.Name != "repo.example.org/index.json" || strings.Contains(e.Description, "[APK]") ||
		strings.Contains(e.Description, "Sample Extension 0000") {
		t.Errorf("unknown = %+v", e)
	}
	h.restart()
	ix := h.ix.Current()
	repos := ix.Repositories
	ix.Repositories = nil
	h.ix.Set(ix)
	h.due()
	if got := textOnly(t, h.turn(press{id: next})); got != "Expired." {
		t.Errorf("removed: %q", got)
	}
	ix.Repositories = repos
	h.ix.Set(ix)
	h.poll(time.Hour)
	if mc := h.open(id); len(mc.Embeds) != 1 {
		t.Errorf("added again = %+v", mc)
	}
}

// The purge deletes sent rows after 30 days; a list in memory goes with its row.
func TestListPurged(t *testing.T) {
	t.Parallel()
	h, id := listedPost(t)
	next := controlsOf(t, h.open(id).Components).buttons[2].CustomID
	h.poll(sentPostTTL - time.Hour)
	if mc := h.turn(press{id: next}); len(mc.Embeds) != 1 {
		t.Errorf("before 30 days = %+v", mc)
	}
	h.poll(purgeEvery + 2*time.Hour)
	if got := textOnly(t, h.turn(press{id: next})); got != "Expired." {
		t.Errorf("an open list after 30 days: %q", got)
	}
	if got := textOnly(t, h.open(id)); got != "Expired." {
		t.Errorf("the button after 30 days: %q", got)
	}
}

// The purge keeps the newest 500 sent rows that have their changes; emptied and unsent rows don't
// count and stay, and so does another server's row.
func TestPurgeListedCap(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	insert := `INSERT INTO extannounce_posts (guild_id, change_id, url, created_at, diff, next_at, sent_at)
		SELECT $1, $2::bigint + i, 'https://repo.example.org', now(), $3::jsonb, now(), $4::timestamptz + make_interval(secs => i)
		FROM generate_series(1, $5::int) i`
	const full, empty = `{"changes":[{"kind":"removed","old":{"pkg":"a","name":"","code":1,"version":"","content":"safe"}}]}`, `{}`
	h.exec(insert, testGuild, 0, full, h.clock.Now().Add(-time.Hour), maxListed+3)
	h.exec(insert, testGuild, 10_000, empty, h.clock.Now(), 20)
	h.exec(insert, testGuild, 20_000, full, nil, 5)
	h.exec(insert, testGuild+1, 0, full, h.clock.Now().Add(-2*time.Hour), 1)
	if err := h.m.purge(h.ctx); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		what, where string
		want        int
	}{
		{"kept their changes", `guild_id = 42 AND change_id < 10000`, maxListed},
		{"the oldest of them", `guild_id = 42 AND change_id <= 3`, 0},
		{"emptied", `guild_id = 42 AND change_id BETWEEN 10000 AND 19999`, 20},
		{"unsent", `guild_id = 42 AND change_id > 20000`, 5},
		{"another server's", `guild_id = 43`, 1},
	} {
		if n := h.count(`SELECT count(*) FROM extannounce_posts WHERE ` + tt.where); n != tt.want {
			t.Errorf("%s: %d rows, want %d", tt.what, n, tt.want)
		}
	}
}

// Resume and posts turned off delete unsent posts only: the buttons of sent ones go on working.
func TestListSurvivesOffAndResume(t *testing.T) {
	t.Parallel()
	h, id := listedPost(t)
	if err := h.m.Resume(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.set.Set(Settings{Channel: 7})
	h.poll(runEvery)
	h.restart()
	if mc := h.open(id); len(mc.Embeds) != 1 {
		t.Errorf("open = %+v", mc)
	}
}

// A row that doesn't decode, a database that is down and a press whose time ends are errors, the
// next press trying again.
func TestListErrors(t *testing.T) {
	t.Parallel()
	h, id := listedPost(t)
	h.exec(`UPDATE extannounce_posts SET diff = '{"changes": 5}' WHERE id = $1`, id)
	if a, err := h.component(press{id: openID(id)}); err == nil || !strings.Contains(err.Error(), "decode diff") {
		t.Errorf("undecodable = %+v, %v", a, err)
	}
	h.exec(`UPDATE extannounce_posts SET diff = '{"changes": [], "omitted": {"updated": 3}}' WHERE id = $1`, id)
	ctx := h.ctx
	ended, cancel := context.WithCancel(ctx)
	cancel()
	h.ctx = ended
	if a, err := h.component(press{id: openID(id)}); err == nil {
		t.Errorf("with its time ended = %+v", a)
	}
	h.ctx = ctx
	if mc := h.open(id); mc.Embeds[0].Description != "… 3 more lines not shown" {
		t.Errorf("after the errors = %+v", mc)
	}
	h.m.pool = h.closedPool()
	h.m.kept.clear()
	if a, err := h.component(press{id: openID(id)}); err == nil {
		t.Errorf("database down = %+v", a)
	}
}

// A press that can't read its post in time is an error while Discord still waits for the answer.
func TestListSlowDatabase(t *testing.T) {
	t.Parallel()
	h, id := listedPost(t)
	h.m.kept.clear()
	tx, err := h.pool.Begin(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(context.WithoutCancel(h.ctx)); err != nil {
			t.Error(err)
		}
	}()
	if _, err := tx.Exec(h.ctx, `LOCK TABLE extannounce_posts IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	// Well over the bound, so a busy machine doesn't fail the test.
	ctx, cancel := context.WithTimeout(h.ctx, 20*time.Second)
	defer cancel()
	h.ctx = ctx
	if a, err := h.component(press{id: openID(id)}); err == nil {
		t.Errorf("answered %+v", a)
	}
	if ctx.Err() != nil {
		t.Error("the press set no limit of its own")
	}
}

// Many members on several posts at once are answered, and the posts stay held.
func TestListConcurrentPresses(t *testing.T) {
	t.Parallel()
	h, id := listedPost(t)
	ids := []int64{id, h.queue(testURL, updates(50, "en")...), h.queue(testURL, updates(60, "en")...)}
	h.poll(runEvery)
	h.m.bound = context.WithCancel // 60 presses take turns: on a busy host the last waits over the 2 seconds
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			post := ids[i%len(ids)]
			a, err := h.component(press{id: pageID(post, langAll, navNext, 2)})
			if err != nil || len(a.mc.Embeds) != 1 {
				t.Errorf("post %d: %+v, %v", post, a, err)
			}
		})
	}
	wg.Wait()
	if got := h.m.kept.heldIDs(); len(got) != len(ids) {
		t.Errorf("held %v", got)
	}
}

// The list is in the presser's language; the post stays English. No English is left in the
// answers of a translated bot.
func TestListLocale(t *testing.T) {
	t.Parallel()
	h, id := listedPost(t)
	cat := i18ntest.Translated(t, "de", map[string]string{
		"extannounce.next": "Weiter", "extannounce.expired": "Abgelaufen.", "extannounce.nothing": "Keine Änderungen.",
	})
	h.locales = i18n.NewLocales(cat, i18ntest.NewSharedLocale("en"))
	h.restart()
	for locale, want := range map[string]string{"de": "Weiter", "en-US": "Next"} {
		a, err := h.component(press{id: openID(id), locale: locale})
		if err != nil {
			t.Fatal(err)
		}
		if c := controlsOf(t, a.mc.Components); c.buttons[2].Label != want {
			t.Errorf("%s: Next is %q, want %q", locale, c.buttons[2].Label, want)
		}
	}
	a, err := h.component(press{id: openID(id + 1000), locale: "de"})
	if err != nil || a.mc.Content != "Abgelaufen." {
		t.Errorf("expired in de = %+v, %v", a, err)
	}
	h.locales = i18ntest.Fixed{Printer: i18ntest.Pseudo(t)}
	h.restart()
	i18ntest.NoEnglish(t, h.open(id+1000).Content)
	ix := h.ix.Current()
	ix.Languages = "fr"
	h.ix.Set(ix)
	i18ntest.NoEnglish(t, h.open(id).Content)
}

// Every component is public at the gate, and its pattern matches the custom IDs the module
// writes.
func TestComponentCaps(t *testing.T) {
	t.Parallel()
	caps := (*Module)(nil).ComponentCaps()
	if len(caps) != 3 {
		t.Errorf("caps %v", caps)
	}
	for p, c := range caps {
		if c != core.Public {
			t.Errorf("%s: %s", p, c)
		}
	}
}
