package quotes

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/card"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// TestQuote: the picture goes in the public answer, with who said it, the text, and two buttons, and pings nobody.
func TestQuote(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.client.Caches.AddMember(discord.Member{User: discord.User{ID: author, Username: "wren_9"}, GuildID: guild, Nick: ptr("Wren")})
	quote := func() discord.MessageUpdate {
		got := e.quoteMsg(press{user: anna}, written(original1, author, "Hi <@"+anna.String()+"> ||no|| <:cool:5> <#"+hidden.String()+">", nil))
		wantPublicDefer(t, got)
		return e.rest.Edits()[0]
	}()
	if got := labels(*quote.Components); got != "Original, Remove" {
		t.Errorf("buttons %q", got)
	}
	if quote.AllowedMentions == nil || len(quote.AllowedMentions.Parse) > 0 {
		t.Errorf("mentions %+v", quote.AllowedMentions)
	}
	alt, content := e.file()
	if want := "Quote from Wren: Hi @member71 [spoiler] :cool: #unknown"; alt != want || content != "png" {
		t.Errorf("file %q %q, want %q", alt, content, want)
	}
	drawn := e.cards.drawn[0]
	if drawn.Name != "Wren" || drawn.Username != "wren_9" || drawn.Avatar == nil || drawn.Emoji[5] == nil {
		t.Errorf("drew %+v", drawn)
	}
	e.settle()
	e.wantRows("900 up")
	e.wantUp(1)
}

func ptr[T any](v T) *T { return &v }

// TestRefusals: each refusal is private, and comes before anything is posted.
func TestRefusals(t *testing.T) {
	t.Parallel()
	inThread := func(parent snowflake.ID) string {
		return `{"id":"` + general.String() + `","type":11,"guild_id":"` + guild.String() + `","parent_id":"` + parent.String() + `","name":"x"}`
	}
	msg := func(more map[string]any) map[string]any { return written(original1, author, "hello", more) }
	for _, tt := range []struct {
		name string
		set  Settings
		prep func(e *env)
		by   press
		msg  map[string]any
		want string
	}{
		{name: "bot", msg: msg(map[string]any{"author": map[string]any{"id": author.String(), "username": "b", "bot": true}}), want: "Can't quote this."},
		{name: "webhook", msg: msg(map[string]any{"webhook_id": "7"}), want: "Can't quote this."},
		{name: "notice", msg: msg(map[string]any{"type": 7}), want: "Can't quote this."},
		{name: "author left", msg: written(original1, left, "hello", nil), want: "Can't quote this."},
		{name: "refuses quotes", prep: func(e *env) { e.button(author, "/quotes/refuse", 1) }, msg: msg(nil), want: "Can't quote this."},
		{name: "refuses, quoted before", prep: func(e *env) {
			e.quoted(ben, original1)
			e.button(author, "/quotes/refuse", 1)
			e.clk.Advance(time.Hour)
		}, msg: msg(nil), want: "Can't quote this."},
		{name: "forwarded", msg: msg(map[string]any{"message_snapshots": []any{map[string]any{"message": map[string]any{"content": "from elsewhere"}}}}), want: "No text to quote."},
		{name: "no text", prep: func(e *env) { e.cards.drawable = card.ErrNoText }, msg: msg(nil), want: "No text to quote."},
		{name: "no font", prep: func(e *env) { e.cards.drawable = card.ErrNoFont }, msg: msg(nil), want: "Can't draw this text."},
		{name: "ignored channel", set: Settings{Exempt: []snowflake.ID{general}}, msg: msg(nil), want: "Not in this channel."},
		{name: "ignored channel's thread", set: Settings{Exempt: []snowflake.ID{hidden}}, by: press{channel: inThread(hidden)}, msg: msg(nil), want: "Not in this channel."},
		{name: "other channel", msg: msg(map[string]any{"channel_id": hidden.String()}), want: "Not in this channel."},
		{name: "member can't write", by: press{perms: discord.PermissionViewChannel}, msg: msg(nil), want: "Not in this channel."},
		{name: "bot can't attach", by: press{app: canPost &^ discord.PermissionAttachFiles}, msg: msg(nil), want: "Not in this channel."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			if tt.prep != nil {
				tt.prep(e)
			}
			e.set.Set(tt.set)
			tt.by.user = anna
			before := len(e.answers())
			if got := private1(t, e.quoteMsg(tt.by, tt.msg)).Content; got != tt.want {
				t.Errorf("answer %q, want %q", got, tt.want)
			}
			if n := len(e.answers()); n != before {
				t.Error("posted")
			}
		})
	}
}

// private2 is a private answer's text, "" for a defer.
func private2(got []discordtest.Response) string {
	if len(got) == 0 {
		return "nothing"
	}
	mc, _ := got[0].Data.(discord.MessageCreate)
	return mc.Content
}

// TestAlready: a message is quoted once, up or removed.
func TestAlready(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	quote := e.quoted(anna, original1)
	again := func() discord.MessageCreate {
		e.clk.Advance(2 * time.Minute)
		return private1(t, e.quoteMsg(press{user: ben}, written(original1, author, "hello", nil)))
	}
	got := again()
	if got.Content != "Already quoted." || labels(got.Components) != "Show" {
		t.Errorf("answer %q with %q", got.Content, labels(got.Components))
	}
	e.button(anna, removeID(original1, anna), quote)
	e.settle()
	if got = again(); got.Content != "Already quoted." || len(got.Components) > 0 {
		t.Errorf("after Remove %q with %q", got.Content, labels(got.Components))
	}
}

func TestCooldowns(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.quoted(anna, original1)
	try := func(user snowflake.ID) string {
		return private2(e.quoteMsg(press{user: user}, written(original2, author, "hello", nil)))
	}
	if got := try(ben); !strings.HasPrefix(got, "Too soon. Try again <t:") {
		t.Errorf("channel: %q", got)
	}
	e.clk.Advance(everyMember - time.Second)
	if got := try(anna); !strings.HasPrefix(got, "Too soon. Try again <t:") {
		t.Errorf("member: %q", got)
	}
	e.clk.Advance(time.Second)
	if got := try(anna); got != "" {
		t.Errorf("a minute later: %q", got)
	}
}

// TestAtOnce: a message quoted by two at once gets one quote.
func TestAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	answers := make([]string, 2)
	var wg sync.WaitGroup
	for i, user := range []snowflake.ID{anna, ben} {
		wg.Go(func() {
			// Each from its own channel's cooldown: only the database stands between them.
			o := original{message: original1, channel: general, author: author, by: user}
			if _, ok, err := e.m.db.claim(context.WithoutCancel(t.Context()), o, e.clk.Now().Add(claimFor)); err != nil {
				t.Error(err)
			} else if ok {
				answers[i] = "quoted"
			}
		})
	}
	wg.Wait()
	if (answers[0] == "") == (answers[1] == "") {
		t.Errorf("claims %q, want one", answers)
	}
	e.wantRows("900 making")

	// And while the first is being drawn, the second hears that it is quoted.
	e = newEnv(t)
	e.cards.during = func() {
		e.cards.mu.Lock()
		e.cards.during = nil
		e.cards.mu.Unlock()
		e.clk.Advance(30 * time.Second)
		if got := private1(t, e.quoteMsg(press{user: ben}, written(original1, author, "hello", nil))); got.Content != "Already quoted." || len(got.Components) > 0 {
			t.Errorf("second %+v", got)
		}
	}
	e.quoted(anna, original1)
	e.wantUp(1)
}

// TestOriginalDeleted: the quote goes with its original, whenever that is deleted.
func TestOriginalDeleted(t *testing.T) {
	t.Parallel()
	quote := func(e *env) {
		wantPublicDefer(e.t, e.quoteMsg(press{user: anna}, written(original1, author, "hello", nil)))
	}
	for _, tt := range []struct {
		name string
		do   func(e *env)
		told string
	}{
		{"before the claim", func(e *env) { e.delete(original1); quote(e) }, "Can't quote this."},
		{"while drawn", func(e *env) { e.cards.during = func() { e.delete(original1) }; quote(e) }, "Can't quote this."},
		{"while drawn, the job first", func(e *env) { e.cards.during = func() { e.delete(original1); e.settle() }; quote(e) }, "Can't quote this."},
		{"while drawn, unnoticed", func(e *env) {
			e.cards.during = func() { e.rest.RemoveMessage(original1); e.host.OnEvent(discordtest.GuildReady(e.client, guild)) }
			quote(e)
		}, ""},
		{"after", func(e *env) { quote(e); e.delete(original1) }, ""},
		{"purged", func(e *env) { quote(e); e.delete(original2, original1) }, ""},
		{"while the bot was down", func(e *env) {
			quote(e)
			e.rest.RemoveMessage(original1)
			e.host.OnEvent(discordtest.GuildReady(e.client, guild))
		}, ""},
		{"events dropped", func(e *env) {
			quote(e)
			e.rest.RemoveMessage(original1)
			e.m.EventsDropped(e.t.Context(), core.EventDrops{Events: map[string]int64{"GuildMessageDeleteBulk": 1}})
		}, ""},
		{"database down", func(e *env) {
			quote(e)
			e.exec("ALTER TABLE quotes RENAME TO away")
			e.delete(original1)
			e.exec("ALTER TABLE away RENAME TO quotes")
		}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tt.do(e)
			e.settle()
			e.wantUp()
			e.wantRows("")
			if got := strings.Join(e.told(), ","); got != tt.told {
				t.Errorf("told %q, want %q", got, tt.told)
			}
		})
	}
}

// TestCheckNewest: after a gap the bot looks for the newest quotes' originals alone; one Discord refuses is asked for
// once, one it didn't answer again, and Remove waits for none of them.
func TestCheckNewest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	quote := e.quoted(anna, original1)
	e.exec(`INSERT INTO quotes (guild_id, message_id, channel_id, author_id, quoted_by, quote_id, state, since, created_at)
		SELECT $1, i, $2, 6, 7, -i, 'up', now(), now() FROM generate_series(1000, 1099) i`, int64(guild), int64(general))
	for id := snowflake.ID(1000); id < 1100; id++ {
		e.rest.SetMessage(discord.Message{ID: id, ChannelID: general})
	}
	refused := discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess)
	e.rest.FailWhere(discordtest.MethodGetMessage, refused, func(c discordtest.Call) bool { return c.MessageID == 1099 })
	slow := once()
	e.rest.FailWhere(discordtest.MethodGetMessage, errTest, func(c discordtest.Call) bool { return c.MessageID == 1098 && slow(c) })
	before := len(e.rest.Calls())
	e.host.OnEvent(discordtest.GuildReady(e.client, guild))
	e.settle()
	e.button(anna, removeID(original1, anna), quote)
	e.settle()
	if e.up(quote) {
		t.Error("Remove waited for a look at an original")
	}
	e.clk.Advance(retrySoon)
	e.settle()
	asked := map[snowflake.ID]int{}
	for _, c := range e.rest.Calls()[before:] {
		if c.Method == discordtest.MethodGetMessage {
			asked[c.MessageID]++
		}
	}
	if len(asked) != checkNewest || asked[original1] != 0 || asked[1099] != 1 || asked[1098] != 2 || asked[1000] != 1 {
		t.Errorf("asked for %v", asked)
	}
}

// TestCheckUnread: that the quotes to look at can't be read is no error of the job, which goes on deleting, and is made
// up for.
func TestCheckUnread(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.quoted(anna, original1)
	e.rest.RemoveMessage(original1)
	e.host.OnEvent(discordtest.GuildReady(e.client, guild))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if wait, err := e.m.lookForOriginal(ctx); err != nil || wait != retrySoon {
		t.Errorf("wait %s, %v", wait, err)
	}
	e.clk.Advance(retrySoon)
	e.settle()
	e.wantUp()
}

// TestCheckKeeps: a look for originals leaves the quotes whose original is there, asks one a second, newest
// first, and once.
func TestCheckKeeps(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.quoted(anna, original1)
	e.clk.Advance(2 * time.Minute)
	e.quoted(anna, original2)
	e.host.OnEvent(discordtest.GuildReady(e.client, guild))
	before, from := len(e.rest.Calls()), e.clk.Now()
	e.settle()
	calls := e.rest.Calls()[before:]
	if len(calls) != 2 || calls[0].MessageID != original2 || calls[1].MessageID != original1 {
		t.Errorf("calls %+v", calls)
	}
	if d := e.clk.Now().Sub(from); d < checkEvery {
		t.Errorf("asked within %s", d)
	}
	e.settle()
	if n := len(e.rest.Calls()) - before; n != 2 {
		t.Errorf("%d calls, want no more", n)
	}
	e.wantUp(1, 2)
	e.wantRows("900 up, 901 up")
}

// TestCrash: whatever step the bot stops at, nothing stays that isn't a whole quote, and the message can be quoted
// again.
func TestCrash(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		steps int
	}{{"claimed", 1}, {"answered", 2}, {"answer stored", 3}, {"posted", 4}, {"given up", 5}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			var id int64
			var quote snowflake.ID
			for _, step := range []func() error{
				func() (err error) {
					o := original{message: original1, channel: general, author: author, by: anna}
					id, _, err = e.m.db.claim(t.Context(), o, e.clk.Now().Add(claimFor))
					return err
				},
				func() error {
					m, err := e.rest.GetInteractionResponse(2, "crash")
					quote = m.ID
					return err
				},
				func() error { _, err := e.m.db.attach(t.Context(), id, quote); return err },
				func() error {
					_, err := e.rest.UpdateInteractionResponse(2, "crash", discord.MessageUpdate{})
					return err
				},
				func() error { return e.m.db.giveUp(t.Context(), id, quote) },
			}[:tt.steps] {
				if err := step(); err != nil {
					t.Fatal(err)
				}
			}
			if tt.steps < 5 {
				e.settle()
				e.wantRows("900 making") // it may still be made
				e.clk.Advance(claimFor)
			}
			e.settle()
			e.wantRows("")
			if tt.steps != 2 { // an answer without a picture: Discord ends its "thinking" itself
				e.wantUp()
			}
			e.quoted(anna, original1)
		})
	}
}

// TestFailures: a quote that fails leaves nothing in the channel, says so in private, and can be tried again at once.
func TestFailures(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		prep func(e *env)
		mend func(e *env)
		told string
	}{
		{"drawing", func(e *env) { e.cards.err = errTest }, nil, "Failed. Try again."},
		{"posting", func(e *env) { e.rest.FailWhere(discordtest.MethodUpdateInteractionResponse, errTest, once()) }, nil, "Failed. Try again."},
		{"reading the answer", func(e *env) { e.rest.FailWhere(discordtest.MethodGetInteractionResponse, errTest, once()) }, nil, "Failed. Try again."},
		{"reading the original", func(e *env) { e.rest.FailWhere(discordtest.MethodGetMessage, errTest, once()) }, nil, "Failed. Try again."},
		{"the answer isn't deleted", func(e *env) {
			e.cards.err = errTest
			e.rest.FailWhere(discordtest.MethodDeleteInteractionResponse, errTest, once())
		}, nil, ""},
		{"database", func(e *env) { e.cards.during = func() { e.exec("ALTER TABLE quotes RENAME TO away") } }, func(e *env) {
			e.exec("ALTER TABLE away RENAME TO quotes")
			e.clk.Advance(claimFor)
		}, "Failed. Try again."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tt.prep(e)
			wantPublicDefer(t, e.quoteMsg(press{user: anna}, written(original1, author, "hello", nil)))
			if tt.mend != nil {
				tt.mend(e)
			}
			if got := strings.Join(e.told(), ","); got != tt.told {
				t.Errorf("told %q, want %q", got, tt.told)
			}
			e.settle()
			e.wantUp()
			e.wantRows("")
			e.cards.err, e.cards.during = nil, nil
			e.quoted(anna, original1)
		})
	}
}

// TestRefusedLate: a refusal found after the public answer leaves nothing in the channel, and keeps the cooldown.
func TestRefusedLate(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		prep func(e *env)
		told string
	}{
		"no text": {func(e *env) { e.cards.err = card.ErrNoText }, "No text to quote."},
		"no font": {func(e *env) { e.cards.err = card.ErrNoFont }, "Can't draw this text."},
		"deleted": {func(e *env) { e.rest.RemoveMessage(original1) }, "Can't quote this."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tt.prep(e)
			ask := func() []discordtest.Response {
				return e.quoteMsg(press{user: anna}, written(original1, author, "hello", nil))
			}
			wantPublicDefer(t, ask())
			if got := strings.Join(e.told(), ","); got != tt.told {
				t.Errorf("told %q, want %q", got, tt.told)
			}
			e.settle()
			e.wantUp()
			e.wantRows("")
			if got := private1(t, ask()).Content; !strings.HasPrefix(got, "Too soon. Try again <t:") {
				t.Errorf("again: %q", got)
			}
		})
	}
}

// once accepts the first call alone.
func once() func(discordtest.Call) bool {
	n := 0
	return func(discordtest.Call) bool { n++; return n == 1 }
}

// TestRemove: the author and who quoted can remove a quote, others can't, and only the quoted author is asked
// whether they want no more.
func TestRemove(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		user    snowflake.ID
		want    string
		buttons string
		gone    bool
	}{
		{"author", author, "Quote removed.", "Don't quote me", true},
		{"quoter", anna, "Quote removed.", "", true},
		{"other", ben, "Not allowed.", "", false},
	} {
		for _, old := range []bool{false, true} {
			t.Run(tt.name+map[bool]string{true: ", a year later"}[old], func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				quote := e.quoted(anna, original1)
				rows := map[bool]string{true: "900 gone", false: "900 up"}[tt.gone]
				if old {
					e.clk.Advance(keepFor + time.Hour)
					if err := e.m.db.expire(t.Context(), e.clk.Now().Add(-keepFor)); err != nil {
						t.Fatal(err)
					}
					e.wantRows("")
					rows = ""
				}
				got := private1(t, e.button(tt.user, removeID(original1, anna), quote))
				if got.Content != tt.want || labels(got.Components) != tt.buttons {
					t.Errorf("answer %q with %q", got.Content, labels(got.Components))
				}
				private1(t, e.button(tt.user, removeID(original1, anna), quote)) // twice does no harm
				e.settle()
				if e.up(quote) == tt.gone {
					t.Errorf("up: %v", !tt.gone)
				}
				e.wantRows(rows)
			})
		}
	}
}

// TestStaffDelete: a quote staff deleted is noted, and its message isn't quoted again.
func TestStaffDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.delete(e.quoted(anna, original1))
	e.wantRows("900 gone")
	before := len(e.rest.Calls())
	e.settle()
	if got := e.rest.Calls()[before:]; len(got) > 0 {
		t.Errorf("calls %+v", got)
	}
}

// TestRemoveFails: a deletion Discord fails is tried again until it works, over a restart, and health tells.
func TestRemoveFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	quote := e.quoted(anna, original1)
	failing := true
	e.rest.FailWhere(discordtest.MethodDeleteMessage, errTest, func(discordtest.Call) bool { return failing })
	e.button(anna, removeID(original1, anna), quote)
	e.settle()
	e.wantRows("900 removing")
	n := len(e.rest.Calls())
	e.settle()
	if len(e.rest.Calls()) != n {
		t.Error("tried again at once")
	}
	e.clk.Advance(stuckAfter)
	if h := e.m.Health(t.Context()); healthtest.Problems(&h) != "Quotes not removed" || h.Queues[0].Waiting != 1 {
		t.Errorf("health %+v", h)
	}
	failing = false
	e.settle()
	e.wantUp()
	e.wantRows("900 gone")
	if h := e.m.Health(t.Context()); healthtest.Problems(&h) != "" || h.Queues[0].Waiting != 0 {
		t.Errorf("health after %+v", h)
	}
}

// TestRemoveUnconfirmedFails: a quote left by a crash that Discord won't delete yet is tried again later, not at once.
func TestRemoveUnconfirmedFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	quote := e.quoted(anna, original1)
	e.exec("UPDATE quotes SET state = 'making', look_at = $1", e.clk.Now())
	e.rest.FailWhere(discordtest.MethodDeleteMessage, errTest, once())
	e.settle()
	e.wantRows("900 erasing")
	e.wantUp(quote)
	e.clk.Advance(retrySoon)
	e.settle()
	e.wantUp()
	e.wantRows("")
}

// TestRefuse: Don't quote me stops others and removes their quotes, not one's own; /quotes tells and takes it back.
func TestRefuse(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if got := e.slash(author); got.Content != "Others can quote you." || labels(got.Components) != "Don't quote me" {
		t.Errorf("/quotes %q with %q", got.Content, labels(got.Components))
	}
	e.quoted(anna, original1)
	e.clk.Advance(2 * time.Minute)
	own := e.quoted(author, original2)
	change := func(path, text, button string) {
		t.Helper()
		got := e.button(author, path, 1)
		mu, ok := got[0].Data.(discord.MessageUpdate)
		if !ok || *mu.Content != text || labels(*mu.Components) != button {
			t.Fatalf("%s: %+v", path, got)
		}
		if s := e.slash(author); s.Content != text || labels(s.Components) != button {
			t.Errorf("/quotes %q", s.Content)
		}
	}
	change("/quotes/refuse", "Others can't quote you.", "Allow quotes")
	e.settle()
	e.wantUp(own)
	e.wantRows("900 gone, 901 up")
	change("/quotes/refuse", "Others can't quote you.", "Allow quotes")
	change("/quotes/allow", "Others can quote you.", "Don't quote me")
	e.wantUp(own)
	e.clk.Advance(2 * time.Minute)
	e.rest.SetMessage(discord.Message{ID: original2 + 1, ChannelID: general})
	e.quoted(anna, original2+1)
}

// TestRefuseMeanwhile: a refusal while a quote is being made stops it.
func TestRefuseMeanwhile(t *testing.T) {
	t.Parallel()
	for _, job := range []bool{false, true} {
		e := newEnv(t)
		e.cards.during = func() {
			e.button(author, "/quotes/refuse", 1)
			if job {
				e.settle()
			}
		}
		wantPublicDefer(t, e.quoteMsg(press{user: anna}, written(original1, author, "hello", nil)))
		if got := strings.Join(e.told(), ","); got != "Can't quote this." {
			t.Errorf("told %q", got)
		}
		e.settle()
		e.wantUp()
		e.wantRows("900 gone")
	}
}

// TestConfirmRefused: a refusal the claim didn't see, and that missed the claim, stops the quote too.
func TestConfirmRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.cards.during = func() {
		e.exec("INSERT INTO quote_optouts (guild_id, user_id) VALUES ($1, $2)", int64(guild), int64(author))
	}
	wantPublicDefer(t, e.quoteMsg(press{user: anna}, written(original1, author, "hello", nil)))
	if got := strings.Join(e.told(), ","); got != "Can't quote this." {
		t.Errorf("told %q", got)
	}
	e.settle()
	e.wantUp()
	e.wantRows("")
}

// TestRefuseRaces: refusing and quoting at once never leaves a quote.
func TestRefuseRaces(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var wg sync.WaitGroup
	wg.Go(func() { e.quoteMsg(press{user: anna}, written(original1, author, "hello", nil)) })
	wg.Go(func() { e.button(author, "/quotes/refuse", 1) })
	wg.Go(func() { e.quoteMsg(press{user: ben}, written(original2, author, "hello", nil)) })
	wg.Wait()
	e.settle()
	e.clk.Advance(claimFor)
	e.settle()
	e.wantUp()
}

// TestOriginalOf: only a quote that is up has an original, not one that is being made or removed, nor any other message.
func TestOriginalOf(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	quote := e.quoted(anna, original1)
	want := func(what string, message, want snowflake.ID) {
		t.Helper()
		if got, err := e.m.OriginalOf(t.Context(), message); err != nil || got != want {
			t.Errorf("%s: %d, %v; want %d", what, got, err, want)
		}
	}
	want("up", quote, original1)
	want("its original", original1, 0)
	want("another message", 5, 0)
	for _, s := range []state{stateMaking, stateRemoving, stateErasing} {
		e.exec("UPDATE quotes SET state = $1, look_at = now()", s)
		want(string(s), quote, 0)
	}
	e.pool.Close()
	if _, err := e.m.OriginalOf(t.Context(), quote); err == nil {
		t.Error("no error without a database")
	}
}

// TestDeleteMember: the quotes of a member go from Discord, at once or when the module runs again, and whom they
// quoted is forgotten; that they refuse stays.
func TestDeleteMember(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.quoted(anna, original1)
	e.clk.Advance(2 * time.Minute)
	e.quoted(author, original2)
	e.button(author, "/quotes/refuse", 1)
	e.settle()
	if err := DeleteMember(t.Context(), e.pool, author); err != nil {
		t.Fatal(err)
	}
	e.wantRows("901 erasing")
	e.exec("UPDATE quotes SET look_at = $1", e.clk.Now()) // the statement has the database's clock
	e.settle()
	e.wantUp()
	e.wantRows("")
	if got := e.slash(author).Content; got != "Others can't quote you." {
		t.Errorf("/quotes %q", got)
	}
	e.rest.SetMessage(discord.Message{ID: original2, ChannelID: general})
	e.button(author, "/quotes/allow", 1)
	e.clk.Advance(2 * time.Minute)
	quote := e.quoted(anna, original2)
	if err := DeleteMember(t.Context(), e.pool, anna); err != nil {
		t.Fatal(err)
	}
	var by int64
	if err := e.pool.QueryRow(t.Context(), "SELECT quoted_by FROM quotes").Scan(&by); err != nil || by != 0 {
		t.Errorf("quoted by %d, %v", by, err)
	}
	if !e.up(quote) {
		t.Error("the author's quote went with who made it")
	}
}

// TestNames: a channel is named only when everyone sees it.
func TestNames(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	n := names{caches: e.client.Caches, guild: guild, mentioned: []discord.User{{ID: left, Username: "gone"}}}
	for id, want := range map[snowflake.ID]string{general: "general", hidden: "", thread: "", open: "chat", private: "", 5: ""} {
		if got, ok := n.Channel(id); got != want || ok != (want != "") {
			t.Errorf("channel %d: %q, want %q", id, got, want)
		}
	}
	if got, _ := n.User(left); got != "gone" {
		t.Errorf("mentioned user %q", got)
	}
	if _, ok := n.User(6); ok {
		t.Error("named an unknown user")
	}
}

// TestSeam: no event handler and no button calls Discord itself (ADR 0014): that waits for the job.
func TestSeam(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	quote := e.quoted(anna, original1)
	done := e.rest.Forbid(t)
	e.button(anna, removeID(original1, anna), quote)
	e.button(author, "/quotes/refuse", 1)
	e.slash(author)
	e.host.OnEvent(discordtest.GuildMessageDelete(e.client, guild, general, original1))
	e.host.OnEvent(discordtest.BulkDelete(e.client, guild, general, original1, quote))
	e.host.OnEvent(discordtest.GuildReady(e.client, guild))
	e.m.EventsDropped(t.Context(), core.EventDrops{Events: map[string]int64{"GuildMessageDelete": 1}})
	done()
}

func TestHealthGolden(t *testing.T) {
	t.Parallel()
	report := func(sql string, args ...any) core.Health {
		e := newEnv(t)
		if sql != "" {
			e.exec(sql, args...)
		}
		return e.m.Health(t.Context())
	}
	const waiting = `INSERT INTO quotes (guild_id, message_id, channel_id, author_id, quoted_by, state, look_at, since, created_at)
		SELECT $2, i, 5, 6, 7, 'removing', $1, $1, $1 FROM generate_series(1, 3) i`
	healthtest.Golden(t, []healthtest.Case{
		{Name: "ok", Health: report("")},
		{Name: "removing", Health: report(waiting, start().Add(-time.Minute), int64(guild))},
		{Name: "stuck", Health: report(waiting, start().Add(-time.Hour), int64(guild))},
		{Name: "database down", Health: report("DROP TABLE quotes")},
	})
}

func TestPseudo(t *testing.T) {
	t.Parallel()
	e := newEnvIn(t, i18ntest.Pseudo(t))
	msg := written(original1, author, "#", nil)
	e.quoteMsg(press{user: anna}, msg)
	alt, _ := e.file()
	mc := e.slash(author)
	p := e.m.locales.ForServer()
	i18ntest.NoEnglish(t, append(strings.Split(labels(*e.rest.Edits()[0].Components), ", "),
		strings.Replace(alt, name(author), "", 1), mc.Content, labels(mc.Components),
		private1(t, e.button(anna, removeID(original1, anna), 1)).Content,
		private1(t, e.quoteMsg(press{user: ben}, written(original2, left, "x", nil))).Content,
		p.Text(msgAlready()), p.Text(msgNotHere()), p.Text(msgNoText()), p.Text(msgNoFont()), p.Text(msgFailed()), p.Text(msgRefused()),
	)...)
}

func TestSettings(t *testing.T) {
	t.Parallel()
	list := make([]snowflake.ID, maxExempt+1)
	for i := range list {
		list[i] = snowflake.ID(i + 1)
	}
	if err := (Settings{Exempt: list[:maxExempt]}).Validate(); err != nil {
		t.Error(err)
	}
	if err := (Settings{Exempt: list}).Validate(); err == nil {
		t.Error("too many channels taken")
	}
}
