package emoji

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/goldentest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
)

// topEnv is cmdEnv with uses counted since days days ago.
type topEnv struct {
	*cmdEnv
	today day
}

func newTopEnv(t *testing.T, p *i18n.Printer, days day) *topEnv {
	t.Helper()
	c := newClock()
	e := &topEnv{cmdEnv: newCmdEnv(t, envOpts{now: c.Now, printer: p}), today: dayOf(c.Now())}
	e.used(e.today-days, 0, 0)
	return e
}

// used stores n uses of an emoji on a day.
func (e *topEnv) used(on day, id snowflake.ID, n int32) {
	e.t.Helper()
	if err := e.m.useStore.add(e.t.Context(), map[useKey]int32{{on, id}: n}); err != nil {
		e.t.Fatal(err)
	}
}

// has puts em on the server, used uses times today.
func (e *topEnv) has(em discord.Emoji, uses int32) {
	em.GuildID = discordtest.GuildID
	e.caches.AddEmoji(em)
	e.used(e.today, em.ID, uses)
}

// top is the answer to /emojis by a member without permissions.
func (e *topEnv) top() discord.MessageCreate {
	e.t.Helper()
	got := e.run(2, `{"type":1,"id":"4","name":"emojis"}`, permsPlain)
	if len(got) != 1 {
		e.t.Fatalf("%d answers", len(got))
	}
	mc, ok := got[0].Data.(discord.MessageCreate)
	if !ok || !mc.Flags.Has(discord.MessageFlagEphemeral) {
		e.t.Fatalf("answer %+v, want a private one", got[0].Data)
	}
	return mc
}

func named(n int, name string) discord.Emoji {
	return discord.Emoji{ID: emojiA + snowflake.ID(n), Name: name, Available: true}
}

// TestTopGolden: the answers to /emojis in en and en-XA against testdata/top.golden (GOLDEN_UPDATE=1 writes it).
func TestTopGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, loc := range []struct {
		name string
		p    *i18n.Printer
	}{{"en", i18ntest.Catalog(t).Printer()}, {"en-XA", i18ntest.Pseudo(t)}} {
		for _, tt := range []struct {
			name string
			days day
			fill func(e *topEnv)
			post bool
		}{
			{"none", 4, func(e *topEnv) { e.has(named(0, "unused"), 0) }, false},
			{"few, counted for 5 days", 4, func(e *topEnv) {
				e.has(named(0, "wave"), 12)
				e.has(named(1, "Dance"), 1240)
				e.has(named(2, "cat"), 12)
				staff, disabled := named(3, "staff"), named(4, "boosted")
				staff.Roles, disabled.Available = []snowflake.ID{adderRole}, false
				e.has(staff, 5000)
				e.has(disabled, 5000)
				e.used(e.today, elsewhere, 5000) // deleted since
			}, true},
			{"500, of the longest names and numbers", UseDays - 1, func(e *topEnv) {
				for i := range 500 {
					em := named(i, fmt.Sprintf("%s%03d", strings.Repeat("n", maxName-3), i))
					em.ID, em.Animated = snowflake.ID(math.MaxInt64-i), true
					e.has(em, math.MaxInt32-int32(i))
				}
			}, true},
		} {
			e := newTopEnv(t, loc.p, tt.days)
			tt.fill(e)
			mc := e.top()
			if n := discordfmt.Units(mc.Content); n > 1900 { // Post here adds a line with a name
				t.Errorf("%s, %s: %d characters", loc.name, tt.name, n)
			}
			if got := postheretest.Button(mc.Components) != ""; got != tt.post {
				t.Errorf("%s, %s: Post here %t, want %t", loc.name, tt.name, got, tt.post)
			}
			fmt.Fprintf(&b, "== %s: %s\n%s\n", loc.name, tt.name, mc.Content)
		}
	}
	goldentest.Check(t, "top.golden", b.String())
}

// TestTopPosted: Post here puts the list in the channel, whole.
func TestTopPosted(t *testing.T) {
	t.Parallel()
	e := newTopEnv(t, nil, 4)
	e.has(named(0, "wave"), 12)
	mc := e.top()
	ev, got := postheretest.Press(t, e.client, &postheretest.Click{
		Message: postheretest.Shown(&mc), By: actorID, Name: "Someone", Channel: chanA, Perms: permsPlain, App: postheretest.CanWrite,
	})
	e.host.OnEvent(ev)
	if text, err := postheretest.Refusal(got); err == nil {
		t.Fatalf("refused: %q", text)
	}
	posts := e.rest.Created()
	if len(posts) != 1 || posts[0].ChannelID != chanA || posts[0].Message.Content != mc.Content+"\n-# Asked by Someone" {
		t.Errorf("posts %+v, want %q", posts, mc.Content)
	}
}

// TestTopSince: the line stays until all the days were counted.
func TestTopSince(t *testing.T) {
	t.Parallel()
	now := newClock().Now()
	p := i18ntest.Catalog(t).Printer()
	for _, tt := range []struct {
		since day
		want  bool
	}{{dayOf(now), true}, {firstUseDay(now) + 1, true}, {firstUseDay(now), false}} {
		if got := strings.Contains(topText(p, nil, tt.since, now), "Counted since"); got != tt.want {
			t.Errorf("since %s: %t, want %t", tt.since.date().Format(time.DateOnly), got, tt.want)
		}
	}
}

// TestTopFails: without the database there is an answer too.
func TestTopFails(t *testing.T) {
	t.Parallel()
	e := newTopEnv(t, nil, 4)
	store, ok := e.m.useStore.(*fakeUses)
	if !ok {
		t.Fatalf("store %T", e.m.useStore)
	}
	store.fail(errors.New("down"))
	defer store.fail(nil) // the last save, at shutdown
	if mc := e.top(); mc.Content == "" || postheretest.Button(mc.Components) != "" {
		t.Errorf("answer %+v, want an error text", mc)
	}
}
