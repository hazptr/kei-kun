package emoji

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// elsewhere is an emoji of another server.
const elsewhere snowflake.ID = 1215000000000000999

func (e *env) store() *fakeUses {
	e.t.Helper()
	s, ok := e.m.useStore.(*fakeUses)
	if !ok {
		e.t.Fatal("the uses are in a database")
	}
	return s
}

// knows puts emoji on the server, as the gateway reports them.
func (e *env) knows(ids ...snowflake.ID) {
	for _, id := range ids {
		e.caches.AddEmoji(discord.Emoji{ID: id, GuildID: discordtest.GuildID, Name: "e"})
	}
}

// says is a message of user through the chain step.
func (e *env) says(user discord.User, content string) {
	e.t.Helper()
	msg := discord.Message{Author: user, Content: content}
	if v, err := e.m.OnMessage(e.t.Context(), &core.Message{Event: discordtest.GuildMessage(nil, msg)}); v != core.Pass || err != nil {
		e.t.Errorf("%q: %v, %v", content, v, err)
	}
}

func (e *env) save() {
	e.t.Helper()
	if err := e.m.saveUses(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

// counted are the uses of the last days by emoji.
func (e *env) counted() map[snowflake.ID]int64 {
	e.t.Helper()
	s, err := e.m.useStore.since(e.t.Context(), e.m.now())
	if err != nil {
		e.t.Fatal(err)
	}
	return s.byEmoji
}

func (e *env) wantUses(want map[snowflake.ID]int64) {
	e.t.Helper()
	if got := e.counted(); !maps.Equal(got, want) {
		e.t.Errorf("uses %v, want %v", got, want)
	}
}

func tag(id snowflake.ID) string { return fmt.Sprintf("<:e:%d>", id) }

func partial(id snowflake.ID) discord.PartialEmoji {
	name := "e"
	return discord.PartialEmoji{ID: &id, Name: &name}
}

// TestUsesOfMessages: which emoji of a message count.
func TestUsesOfMessages(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		msg  discord.Message
		want map[snowflake.ID]int64
	}{
		{"none", discord.Message{Content: "hello <3 <@5>"}, nil},
		{"one", discord.Message{Content: "hi " + tag(emojiA)}, map[snowflake.ID]int64{emojiA: 1}},
		{"animated, among text", discord.Message{Content: fmt.Sprintf("a<a:x:%d>b", emojiA)}, map[snowflake.ID]int64{emojiA: 1}},
		{"several of one, and another", discord.Message{Content: tag(emojiA) + tag(emojiA) + tag(emojiB)}, map[snowflake.ID]int64{emojiA: 1, emojiB: 1}},
		{"another server's", discord.Message{Content: tag(elsewhere)}, nil},
		{"a link", discord.Message{Content: fmt.Sprintf("<: [e](https://cdn.discordapp.com/emojis/%d.webp?name=e)", emojiA)}, nil},
		{"an ID too large", discord.Message{Content: "<:e:99999999999999999999>"}, nil},
		{"a reply", discord.Message{Type: discord.MessageTypeReply, Content: tag(emojiA)}, map[snowflake.ID]int64{emojiA: 1}},
		{"a bot's", discord.Message{Author: discord.User{ID: 9, Bot: true}, Content: tag(emojiA)}, nil},
		{"a webhook's", discord.Message{WebhookID: new(snowflake.ID), Content: tag(emojiA)}, nil},
		{"the system's", discord.Message{Type: discord.MessageTypeUserJoin, Content: tag(emojiA)}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.knows(emojiA, emojiB)
			if tt.msg.Author.ID == 0 {
				tt.msg.Author.ID = actorID
			}
			v, err := e.m.OnMessage(t.Context(), &core.Message{Event: discordtest.GuildMessage(nil, tt.msg)})
			if v != core.Pass || err != nil {
				t.Errorf("%v, %v", v, err)
			}
			e.save()
			e.wantUses(tt.want)
		})
	}
}

// eventSide is the module as the gateway's events reach it, without its commands and jobs.
type eventSide struct{ m *Module }

func (s eventSide) Name() string                   { return s.m.Name() }
func (s eventSide) Limits() core.Limits            { return s.m.Limits() }
func (s eventSide) Listen(sub *core.Subscriptions) { s.m.Listen(sub) }
func (s eventSide) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	return s.m.OnMessage(ctx, msg)
}

// TestUsesNeverCallDiscord is the seam test of ADR 0014 §2: through a real host, the chain step and every
// handler make no REST call and no statement, and Drain saves what they counted.
func TestUsesNeverCallDiscord(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.knows(emojiA, emojiB)
	hst := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID,
		Intents: gateway.IntentGuildMessages | gateway.IntentGuildMessageReactions, Inline: true,
	}, slog.New(slog.DiscardHandler))
	side := eventSide{e.m}
	if err := hst.Register(side); err != nil {
		t.Fatal(err)
	}
	if err := hst.Chain(side); err != nil {
		t.Fatal(err)
	}
	if err := hst.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	reacts := func(u discord.User, emoji discord.PartialEmoji) bot.Event {
		return discordtest.ReactionAdd(nil, discordtest.GuildID, 1, 2, discord.Member{User: u}, emoji)
	}
	member1, member2 := discord.User{ID: member(1)}, discord.User{ID: member(2)}
	noMember := discordtest.ReactionAdd(nil, discordtest.GuildID, 1, 2, discord.Member{}, partial(emojiB))
	noMember.UserID = member(3)
	heart := "❤"
	sent := []bot.Event{
		discordtest.GuildMessage(nil, discord.Message{Author: member1, Content: tag(emojiA)}),
		reacts(member1, partial(emojiA)), // counted for the message
		reacts(member2, partial(emojiA)),
		reacts(member2, partial(emojiB)),
		reacts(member2, partial(elsewhere)),
		reacts(member2, discord.PartialEmoji{Name: &heart}),
		reacts(discord.User{ID: 9, Bot: true}, partial(emojiB)),
		noMember,
	}
	done := e.rest.Forbid(t)
	kinds := map[reflect.Type]bool{}
	for _, ev := range sent {
		kinds[reflect.TypeOf(ev)] = true
		hst.OnEvent(ev)
	}
	done()
	var subs core.Subscriptions
	e.m.Listen(&subs)
	for _, s := range subs.List() {
		if !kinds[s.Event] {
			t.Errorf("no %v was sent", s.Event)
		}
	}
	if n := e.store().adds; len(e.methods()) != 0 || n != 0 {
		t.Errorf("%v and %d saves in the handlers, want none", e.methods(), n)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := hst.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	e.wantUses(map[snowflake.ID]int64{emojiA: 2, emojiB: 1})
}

// TestUsesOnceADay: a member's thousand uses of a day count once, the next day's again, and a day without any
// is marked as counted.
func TestUsesOnceADay(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.Now})
	e.knows(emojiA)
	u := discord.User{ID: member(1)}
	today := dayOf(c.Now())
	for range 1000 {
		e.says(u, tag(emojiA))
	}
	e.save()
	e.says(u, tag(emojiA))
	c.Advance(12*time.Hour - time.Second) // 23:59:59
	e.says(u, tag(emojiA))
	c.Advance(time.Second)
	e.save()
	if n := len(e.m.uses.users); n != 0 {
		t.Errorf("%d members kept after their day", n)
	}
	e.says(u, tag(emojiA))
	c.Advance(-time.Second) // the clock is set back
	e.says(u, tag(emojiA))
	e.save()
	want := map[useKey]int32{{today, 0}: 0, {today, emojiA}: 1, {today + 1, 0}: 0, {today + 1, emojiA}: 1}
	if got := e.store().sums; !maps.Equal(got, want) {
		t.Errorf("sums %v, want %v", got, want)
	}
}

// TestUsesNotSaved: the sums of a failed save are in the next one, under their own day.
func TestUsesNotSaved(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.Now})
	e.knows(emojiA)
	today := dayOf(c.Now())
	down := errors.New("down")
	e.store().fail(down)
	e.says(discord.User{ID: member(1)}, tag(emojiA))
	if err := e.m.saveUses(t.Context()); !errors.Is(err, down) {
		t.Errorf("save: %v", err)
	}
	if p := e.m.uses.problems(); len(p) != 0 {
		t.Errorf("problems after one failure: %v", p)
	}
	e.says(discord.User{ID: member(2)}, tag(emojiA))
	var logs logtest.Log
	e.m.log = slog.New(&logs)
	if wait, err := e.m.saveStep(t.Context()); wait != saveUsesEvery || err != nil {
		t.Errorf("the job stops: %v, %v", wait, err)
	}
	if n := len(logs.At(slog.LevelWarn, "emoji uses not saved")); n != 1 {
		t.Errorf("%d warnings, want 1", n)
	}
	c.Advance(24 * time.Hour)
	e.says(discord.User{ID: member(2)}, tag(emojiA))
	e.store().fail(nil)
	e.save()
	want := map[useKey]int32{{today, 0}: 0, {today, emojiA}: 2, {today + 1, 0}: 0, {today + 1, emojiA}: 1}
	if got := e.store().sums; !maps.Equal(got, want) {
		t.Errorf("sums %v, want %v", got, want)
	}
	if p := e.m.uses.problems(); len(p) != 0 {
		t.Errorf("problems %v", p)
	}
}

// TestUsesDuringFailedSave: what is counted while a save fails is added to its sums.
func TestUsesDuringFailedSave(t *testing.T) {
	t.Parallel()
	u := newUses(newClock().Now, maxUsers)
	u.add(1, emojiA)
	sums := u.take()
	u.add(2, emojiA)
	u.saved(sums, errors.New("down"))
	if got := u.take()[useKey{u.today, emojiA}]; got != 2 {
		t.Errorf("%d uses, want 2", got)
	}
}

// TestUsesClockAhead: a clock that was years ahead and is set right: the days count again, and what it stored
// isn't shown.
func TestUsesClockAhead(t *testing.T) {
	t.Parallel()
	const years = 10 * 365 * 24 * time.Hour
	c := newClock()
	c.Advance(years)
	e := newEnv(t, envOpts{now: c.Now, pool: testdb.Pool(t)})
	e.knows(emojiA)
	e.says(discord.User{ID: member(1)}, tag(emojiA))
	e.save()
	c.Advance(-years)
	for range 3 {
		e.says(discord.User{ID: member(1)}, tag(emojiA))
		e.save()
		c.Advance(24 * time.Hour)
	}
	e.wantUses(map[snowflake.ID]int64{emojiA: 3})
}

// TestUsesBound: past the bound only pairs already held are fine, until the next day.
func TestUsesBound(t *testing.T) {
	t.Parallel()
	c := newClock()
	u := newUses(c.Now, 2)
	u.add(1, emojiA)
	u.add(2, emojiA)
	u.add(1, emojiA)
	if p := u.problems(); len(p) != 0 {
		t.Errorf("at the bound: %v", p)
	}
	u.add(3, emojiA)
	u.add(1, emojiB)
	if p := u.problems(); len(u.users) != 2 || len(p) != 1 || p[0].Text.ID != msgHealthUsesFull().ID {
		t.Errorf("past the bound: %d pairs, %v", len(u.users), p)
	}
	c.Advance(24 * time.Hour)
	if p := u.problems(); len(p) != 0 {
		t.Errorf("the next day: %v", p)
	}
	u.add(3, emojiA)
	if got := u.take()[useKey{u.today, emojiA}]; got != 1 {
		t.Errorf("the next day %d uses, want 1", got)
	}
}

// TestUsesConcurrent: handlers, saves and health at once lose nothing.
func TestUsesConcurrent(t *testing.T) {
	t.Parallel()
	const members, handlers = 100, 4
	e := newEnv(t)
	e.m.uses.now = newClock().Now
	var wg sync.WaitGroup
	for h := range handlers {
		wg.Go(func() {
			for i := range members {
				e.m.uses.add(member(i), emojiA)
				e.m.uses.add(member(i+h*members), emojiB)
			}
		})
	}
	wg.Go(func() {
		for i := range 20 {
			var err error
			if i%2 == 0 {
				err = errors.New("down")
			}
			e.store().fail(err)
			_ = e.m.saveUses(t.Context()) // fails every other time
			e.m.uses.problems()
		}
	})
	wg.Wait()
	e.store().fail(nil)
	e.save()
	var a, b int32
	for k, n := range e.store().sums {
		switch k.emoji {
		case emojiA:
			a += n
		case emojiB:
			b += n
		}
	}
	if a != members || b != members*handlers {
		t.Errorf("%d and %d uses, want %d and %d", a, b, members, members*handlers)
	}
}

// TestUsesStored: the days add up over saves and a restart, from the first of the last 30 on, and the
// clean-up deletes the older ones, the other servers' left alone.
func TestUsesStored(t *testing.T) {
	t.Parallel()
	c := newClock()
	pool := testdb.Pool(t)
	start := func() *env {
		e := newEnv(t, envOpts{now: c.Now, pool: pool})
		e.knows(emojiA, emojiB)
		return e
	}
	e := start()
	if s, err := e.m.useStore.since(t.Context(), c.Now()); err != nil || s.since != dayOf(c.Now()) || len(s.byEmoji) != 0 {
		t.Errorf("before the first save: %+v, %v", s, err)
	}
	first := dayOf(c.Now())
	e.says(discord.User{ID: member(1)}, tag(emojiA))
	e.save()
	e.says(discord.User{ID: member(2)}, tag(emojiA)+tag(emojiB))
	if err := e.m.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	other := useStore{pool: pool, guild: 5}
	if err := other.add(t.Context(), map[useKey]int32{{first, emojiA}: 7}); err != nil {
		t.Fatal(err)
	}
	e = start() // who used what is forgotten: a second use of the day
	e.says(discord.User{ID: member(1)}, tag(emojiA))
	e.save()
	e.wantUses(map[snowflake.ID]int64{emojiA: 3, emojiB: 1})

	c.Advance(24 * time.Hour)
	e.says(discord.User{ID: member(1)}, tag(emojiA))
	e.save()
	c.Advance((UseDays - 2) * 24 * time.Hour) // the first day is the 30th back
	s, err := e.m.useStore.since(t.Context(), c.Now())
	if err != nil || s.since != first || s.since != firstUseDay(c.Now()) || s.byEmoji[emojiA] != 4 {
		t.Errorf("on the last day of the first: %+v, %v", s, err)
	}
	if n, err := e.m.useStore.deleteOld(t.Context(), c.Now()); n != 0 || err != nil {
		t.Errorf("deleted %d, %v", n, err)
	}
	c.Advance(24 * time.Hour)
	e.wantUses(map[snowflake.ID]int64{emojiA: 1})
	if err := e.m.tidy(t.Context()); err != nil {
		t.Fatal(err)
	}
	var mine, others int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE guild_id <> 5), count(*) FILTER (WHERE guild_id = 5) FROM emoji_use`).Scan(&mine, &others); err != nil {
		t.Fatal(err)
	}
	if mine != 2 || others != 1 { // the second day's use and its mark
		t.Errorf("%d rows left, and %d of another server", mine, others)
	}
}

// TestGetEmojiUses: the list has the uses of the server's emoji, and since when they are counted until all of
// the days were.
func TestGetEmojiUses(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.Now, pool: testdb.Pool(t)})
	e.rest.SetEmojis(discordtest.GuildID, []discord.Emoji{{ID: emojiA, Name: "a", Available: true}, {ID: emojiB, Name: "b", Available: true}})
	gone := elsewhere
	first := dayOf(c.Now())
	if err := e.m.useStore.add(t.Context(), map[useKey]int32{{first, 0}: 0, {first, emojiA}: 3, {first, gone}: 5}); err != nil {
		t.Fatal(err)
	}
	list := decode[List](t, e.get(PathEmoji), http.StatusOK)
	if want := map[snowflake.ID]int64{emojiA: 3}; !maps.Equal(list.Uses, want) || list.CountedSince != "2026-12-21" {
		t.Errorf("uses %v since %q, want %v since 2026-12-21", list.Uses, list.CountedSince, want)
	}
	if want := emojiA.Time().UTC().Format(time.RFC3339); list.Emoji[0].CreatedAt != want {
		t.Errorf("made %q, want %q", list.Emoji[0].CreatedAt, want)
	}
	c.Advance((UseDays - 1) * 24 * time.Hour)
	list = decode[List](t, e.get(PathEmoji), http.StatusOK)
	if list.Uses[emojiA] != 3 || list.CountedSince != "" {
		t.Errorf("after 30 days: uses %v since %q", list.Uses, list.CountedSince)
	}
}

// plain is a message without emoji, of the longest kind.
func plain() *core.Message {
	return &core.Message{Event: discordtest.GuildMessage(nil, discord.Message{
		Author: discord.User{ID: actorID}, Content: strings.Repeat("a < b: <@5> ", 160),
	})}
}

//nolint:paralleltest // AllocsPerRun refuses a parallel test
func TestPlainMessageAllocatesNothing(t *testing.T) {
	e, msg := newEnv(t), plain()
	if n := testing.AllocsPerRun(100, func() { _, _ = e.m.OnMessage(context.Background(), msg) }); n != 0 {
		t.Errorf("%v allocations, want none", n)
	}
}

func BenchmarkUses(b *testing.B) {
	c := discordtest.Caches()
	c.AddEmoji(discord.Emoji{ID: emojiA, GuildID: discordtest.GuildID})
	m := &Module{guild: discordtest.GuildID, caches: c, uses: newUses(time.Now, maxUsers), emojiRef: emojiRef()}
	with := &core.Message{Event: discordtest.GuildMessage(nil, discord.Message{Author: discord.User{ID: actorID}, Content: "nice " + tag(emojiA)})}
	for name, msg := range map[string]*core.Message{"plain": plain(), "emoji": with} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, _ = m.OnMessage(context.Background(), msg)
			}
		})
	}
	b.Run("full day", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			u := newUses(time.Now, maxUsers)
			for i := range maxUsers {
				u.add(snowflake.ID(i), emojiA)
			}
		}
	})
}
