package starboard

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/restlimit"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// wantPosts fails the test unless the starboard holds a post with each of the starts, newest first.
func (e *env) wantPosts(what string, starts ...string) []discord.Message {
	e.t.Helper()
	posts := e.posts()
	got := make([]string, len(posts))
	for i := range posts {
		got[i] = head(e.t, &posts[i])
	}
	if !slices.EqualFunc(got, starts, strings.HasPrefix) {
		e.t.Fatalf("%s: posts %q, want %q", what, got, starts)
	}
	return posts
}

// TestWhatCounts: a star counts once a member, and not the author's, a bot's, one of who left or of who
// joined less than a day ago.
func TestWhatCounts(t *testing.T) {
	t.Parallel()
	const newcomer, regular = snowflake.ID(1215000000000000090), snowflake.ID(1215000000000000091)
	robot := discord.User{ID: 1215000000000000092, Bot: true}
	two := users(fan, 2)
	for _, tt := range []struct {
		name   string
		normal []discord.User
		super  []discord.User
		emoji  string
		want   string // "" no post
	}{
		{"3 members", users(fan, 3), nil, star, "⭐ **3** · "},
		{"2 members", two, nil, star, ""},
		{"super ones", nil, users(fan, 3), star, "⭐ **3** · "},
		{"both kinds", two, users(fan+1, 3), star, "⭐ **4** · "},
		{"both by the same", two, two, star, ""},
		{"another emoji", users(fan, 9), nil, "🌟", ""},
		{"the author", append(slices.Clone(two), discord.User{ID: artist}), nil, star, ""},
		{"a bot", append(slices.Clone(two), robot), nil, star, ""},
		{"who left", append(slices.Clone(two), discord.User{ID: 1215000000000000093}), nil, star, ""},
		{"joined an hour ago", append(slices.Clone(two), discord.User{ID: newcomer}), nil, star, ""},
		{"joined a day ago", append(slices.Clone(two), discord.User{ID: regular}), nil, star, "⭐ **3** · "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			for id, ago := range map[snowflake.ID]time.Duration{newcomer: time.Hour, regular: 24 * time.Hour, robot.ID: 24 * 90 * time.Hour} {
				joined := e.clk.Now().Add(-ago)
				e.client.Caches.AddMember(discord.Member{User: discord.User{ID: id, Bot: id == robot.ID}, GuildID: discordtest.GuildID, JoinedAt: &joined})
			}
			m := e.message(general, nil)
			e.rest.SetReactions(m.ID, tt.emoji, discord.MessageReactionTypeBurst, tt.super...)
			e.rest.SetReactions(m.ID, tt.emoji, discord.MessageReactionTypeNormal, tt.normal...)
			e.add(&m)
			e.after(lookAfter)
			if tt.want == "" {
				e.wantPosts(tt.name)
				return
			}
			e.wantPosts(tt.name, tt.want)
		})
	}
}

// TestManyStars: past 1,000 the count stops.
func TestManyStars(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	joined := e.clk.Now().AddDate(-1, 0, 0)
	many := users(fan, 1500)
	for _, u := range many {
		e.client.Caches.AddMember(discord.Member{User: u, GuildID: discordtest.GuildID, JoinedAt: &joined})
	}
	m := e.message(general, nil)
	e.starsBy(&m, many[:1000]...)
	e.after(lookAfter)
	e.wantPosts("1000", "⭐ **1,000** · ")
	e.starsBy(&m, many...)
	calls := e.calls(func() { e.after(restFor) })
	e.wantPosts("1500", "⭐ **1,000+** · ")
	if n := len(calls); n != 1+11+1 {
		t.Errorf("%d calls: %v", n, calls)
	}
	if calls = e.calls(func() { e.add(&m); e.after(restFor) }); slices.Contains(calls, discordtest.MethodUpdateMessage) {
		t.Error("edited to show the same")
	}
}

// TestWhatIsPosted: where a message may be from and how old it may be. What can't be posted by the settings
// and the caches costs no request.
func TestWhatIsPosted(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		ch   snowflake.ID
		age  time.Duration
		set  func(*Settings)
		want bool
	}{
		{"text", general, 0, nil, true},
		{"thread", thread, 0, nil, true},
		{"forum post", forumPost, 0, nil, true},
		{"voice", voice, 0, nil, true},
		{"spoiler channel", spoilers, 0, nil, true},
		{"30 days old", general, maxAge - time.Hour, nil, true},

		{"too old", general, maxAge + time.Hour, nil, false},
		{"private thread", private, 0, nil, false},
		{"the starboard", board, 0, nil, false},
		{"staff channel", staffRoom, 0, nil, false},
		{"thread in it", staffTalk, 0, nil, false},
		{"age-restricted", adults, 0, nil, false},
		{"not cached", uncached, 0, nil, false},
		{"hidden from the bot", unseen, 0, nil, false},
		{"the bot can't read it", deaf, 0, nil, false},
		{"ignored", general, 0, func(s *Settings) { s.Ignored = []snowflake.ID{general} }, false},
		{"thread in an ignored one", thread, 0, func(s *Settings) { s.Ignored = []snowflake.ID{general} }, false},
		{"ignored thread", thread, 0, func(s *Settings) { s.Ignored = []snowflake.ID{thread} }, false},
		{"no starboard", general, 0, func(s *Settings) { s.Channel = 0 }, false},
		{"starboard deleted", general, 0, func(s *Settings) { s.Channel = uncached }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			if tt.set != nil {
				e.set.Change(tt.set)
			}
			m := e.messageAt(tt.ch, e.clk.Now().Add(-tt.age), nil)
			e.stars(&m, 3)
			calls := e.calls(func() { e.after(lookAfter) })
			if !tt.want {
				if len(calls) != 0 {
					t.Errorf("calls %v", calls)
				}
				return
			}
			posts := e.wantPosts(tt.name, "⭐ **3** · "+discord.ChannelMention(tt.ch))
			if box, _ := posts[0].Components[0].(discord.ContainerComponent); box.Spoiler != (tt.ch == spoilers) {
				t.Errorf("spoiler %v", box.Spoiler)
			}
			if r, ok := e.row(&m); !ok || r.post != posts[0].ID || r.stars != 3 || r.starboard != board {
				t.Errorf("row %+v", r)
			}
		})
	}
}

// TestContentDecides: a message that can't be shown is read and not posted, nor are its stars asked for.
func TestContentDecides(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, func(m *discord.Message) { m.Content = "" })
	e.stars(&m, 5)
	if calls := e.calls(func() { e.after(lookAfter) }); !slices.Equal(calls, []string{discordtest.MethodGetMessage}) {
		t.Errorf("calls %v", calls)
	}
	gone := e.message(general, nil)
	e.stars(&gone, 5)
	e.rest.RemoveMessage(gone.ID)
	e.after(lookAfter)
	e.wantPosts("deleted")
	if n := len(e.logs.Errors()); n != 0 || e.m.looks.due != 0 {
		t.Errorf("%d errors, %d due", n, e.m.looks.due)
	}
}

// TestCountFollows: the count of a post follows at most every 30 seconds, and every 10 minutes once it is an
// hour old; what else the message shows by then comes with it. Nothing pings.
func TestCountFollows(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, func(m *discord.Message) { m.Content = "hi <@1215000000000000100> @everyone" })
	e.stars(&m, 3)
	e.after(lookAfter)
	e.wantPosts("posted", "⭐ **3** · ")
	e.stars(&m, 4)
	e.after(lookAfter)
	e.wantPosts("too soon", "⭐ **3** · ")
	e.after(restFor - lookAfter)
	e.wantPosts("30 seconds later", "⭐ **4** · ")

	e.clk.Advance(oldPost)
	e.stars(&m, 5)
	e.after(lookAfter)
	e.wantPosts("an old post", "⭐ **5** · ")
	e.stars(&m, 6)
	e.after(9 * time.Minute)
	e.wantPosts("too soon for an old one", "⭐ **5** · ")
	e.after(time.Minute)
	e.wantPosts("10 minutes later", "⭐ **6** · ")

	// Taken back: the count follows down.
	e.rest.SetReactions(m.ID, star, discord.MessageReactionTypeNormal, users(fan, 2)...)
	if err := e.m.onRemove(t.Context(), discordtest.ReactionRemove(e.client, discordtest.GuildID, general, m.ID, fan, starEmoji)); err != nil {
		t.Fatal(err)
	}
	e.after(restLong)
	e.wantPosts("taken back", "⭐ **2** · ")

	for _, c := range e.rest.Created() {
		if a := c.Message.AllowedMentions; a == nil || len(a.Parse)+len(a.Users)+len(a.Roles) != 0 {
			t.Errorf("the post pings: %+v", a)
		}
	}
	for _, u := range e.rest.Updated() {
		if a := u.Update.AllowedMentions; a == nil || len(a.Parse)+len(a.Users)+len(a.Roles) != 0 {
			t.Errorf("an edit pings: %+v", a)
		}
	}
	// An old message's post keeps its count.
	e.clk.Advance(2 * maxAge)
	e.stars(&m, 9)
	e.after(lookAfter)
	e.wantPosts("an old message", "⭐ **9** · ")
}

// TestNeededIsForNewPosts: a raised number leaves the posts that are up, whose count still follows; a new
// starboard gets the new posts.
func TestNeededIsForNewPosts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	e.stars(&m, 3)
	e.after(lookAfter)
	e.set.Set(Settings{Channel: voice, Needed: 10})
	e.stars(&m, 4)
	e.after(restFor)
	e.wantPosts("raised", "⭐ **4** · ")
}

// TestStarTakenBackAsksNothing: of a message that isn't up, a star taken back makes no request.
func TestStarTakenBackAsksNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	defer e.rest.Forbid(t)()
	m := e.message(general, nil)
	g := discordtest.GuildID
	for _, err := range []error{
		e.m.onRemove(t.Context(), discordtest.ReactionRemove(e.client, g, general, m.ID, fan, starEmoji)),
		e.m.onRemoveEmoji(t.Context(), discordtest.ReactionRemoveEmoji(e.client, g, general, m.ID+1, starEmoji)),
		e.m.onRemoveAll(t.Context(), discordtest.ReactionRemoveAll(e.client, g, general, m.ID+2)),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if e.m.looks.due != 3 {
		t.Errorf("%d noted, want 3", e.m.looks.due)
	}
	e.after(lookAfter)
}

// TestIgnoredStars: the author's own star, a bot's and any other emoji end in the handler.
func TestIgnoredStars(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	own := discordtest.ReactionAdd(e.client, discordtest.GuildID, general, 5, discord.Member{User: discord.User{ID: artist}}, starEmoji)
	own.MessageAuthorID = new(artist)
	server := discord.PartialEmoji{ID: new(snowflake.ID(9)), Name: new(star)}
	for _, ev := range []discord.PartialEmoji{server, {Name: new("🌟")}, {}} {
		if err := e.m.onAdd(t.Context(), discordtest.ReactionAdd(e.client, discordtest.GuildID, general, 5, discord.Member{User: discord.User{ID: fan}}, ev)); err != nil {
			t.Fatal(err)
		}
	}
	robot := discordtest.ReactionAdd(e.client, discordtest.GuildID, general, 5, discord.Member{User: discord.User{ID: fan, Bot: true}}, starEmoji)
	for _, err := range []error{e.m.onAdd(t.Context(), own), e.m.onAdd(t.Context(), robot)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(e.m.looks.kept) != 0 {
		t.Errorf("%d noted", len(e.m.looks.kept))
	}
}

// TestCrashAfterPost: the post landed, and the bot stopped before it recorded it. The next start finds it, and
// its count goes on.
func TestCrashAfterPost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	if ok, err := e.m.db.start(t.Context(), &posting{message: m.ID, channel: general, author: artist, starboard: board, stars: 3, needed: 3, at: e.clk.Now(), nonce: "n"}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	p := e.m.postFor(look{message: m.ID, channel: general}, &m, content{text: "x"}, 3, false)
	posted, err := e.rest.Rest.CreateMessage(board, p.create(e.m.locales.ForServer()))
	if err != nil {
		t.Fatal(err)
	}
	e.stars(&m, 4) // the event is lost with the old run
	e.start(false)
	e.after(0)
	e.wantPosts("after the crash", "⭐ **4** · ")
	if r, ok := e.row(&m); !ok || r.post != posted.ID || r.stars != 4 {
		t.Errorf("row %+v %v, want post %d", r, ok, posted.ID)
	}
}

// TestCrashBeforePost: the bot stopped between the row and the post, or the starboard was deleted since. The
// message is posted, once.
func TestCrashBeforePost(t *testing.T) {
	t.Parallel()
	for _, where := range []snowflake.ID{board, uncached} {
		e := newEnv(t)
		m := e.message(general, nil)
		if ok, err := e.m.db.start(t.Context(), &posting{message: m.ID, channel: general, author: artist, starboard: where, stars: 3, needed: 3, at: e.clk.Now()}); err != nil || !ok {
			t.Fatal(ok, err)
		}
		e.rest.SetReactions(m.ID, star, discord.MessageReactionTypeNormal, users(fan, 3)...)
		e.start(false)
		e.after(0)
		e.after(time.Hour)
		e.wantPosts("after the crash", "⭐ **3** · ")
		if r, _ := e.row(&m); r.starboard != board || r.post == 0 {
			t.Errorf("row %+v", r)
		}
	}
}

// TestLostAnswer: Discord made the post and its answer never came. It is found, not sent again, also when
// looking for it fails at first.
func TestLostAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	e.rest.loseNext = true
	e.stars(&m, 3)
	e.after(lookAfter)
	if r, ok := e.row(&m); !ok || r.post != 0 {
		t.Fatalf("row %+v %v", r, ok)
	}
	e.rest.failNext(discordtest.MethodGetMessages, discordtest.RESTError(http.StatusInternalServerError, 0))
	for range 6 {
		e.after(restLong)
	}
	posts := e.wantPosts("found", "⭐ **3** · ")
	if n := len(e.rest.Created()); n != 1 {
		t.Errorf("sent %d times", n)
	}
	if r, _ := e.row(&m); r.post != posts[0].ID {
		t.Errorf("row %+v", r)
	}
}

// TestRefusedPost: a refusal is shown in health and leaves no row; the message's next star tries again.
func TestRefusedPost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	e.rest.failNext(discordtest.MethodCreateMessage, discordtest.RESTError(http.StatusForbidden, rest.JSONErrorCodeMissingAccess))
	e.stars(&m, 3)
	e.after(lookAfter)
	if _, ok := e.row(&m); ok || e.m.refused.Load() != uint64(board) || len(e.m.hourly.made) != 0 {
		t.Errorf("row %v, refused in %d, %d counted", ok, e.m.refused.Load(), len(e.m.hourly.made))
	}
	e.add(&m)
	e.after(restFor)
	e.wantPosts("next star", "⭐ **3** · ")
	if e.m.refused.Load() != 0 {
		t.Error("still refused")
	}
}

// TestFailuresPass: a look that Discord or the edit limit fails is made again by itself.
func TestFailuresPass(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	e.rest.failNext(discordtest.MethodGetMessage, discordtest.RESTError(http.StatusBadGateway, 0))
	e.stars(&m, 3)
	e.after(lookAfter)
	e.wantPosts("failed")
	e.after(restFor)
	e.wantPosts("again", "⭐ **3** · ")
	e.rest.failNext(discordtest.MethodUpdateMessage, discordtest.RESTError(http.StatusBadRequest, rest.JSONErrorCodeMaximumEditsToMessagesOlderThan1HourReached))
	e.stars(&m, 4)
	e.after(restFor)
	e.wantPosts("edit limit", "⭐ **3** · ")
	e.after(restLong - time.Second)
	e.wantPosts("still", "⭐ **3** · ")
	e.after(time.Second)
	e.wantPosts("after 10 minutes", "⭐ **4** · ")
}

// TestOutageDuringLook: the server goes away while a look reads the stars. Nobody counts as gone: the post
// keeps its stars, and one not up yet is posted once the members are back.
func TestOutageDuringLook(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	up, fresh := e.message(general, nil), e.message(general, nil)
	e.stars(&up, 3)
	e.after(lookAfter)
	for _, m := range []*discord.Message{&up, &fresh} {
		before := head(t, &e.posts()[0])
		e.rest.during = map[string]func(){discordtest.MethodGetReactions: func() {
			e.listed.no.Store(true)
			e.client.Caches.RemoveMembersByGuildID(discordtest.GuildID)
		}}
		e.stars(m, 4)
		e.after(restFor)
		if posts := e.posts(); len(posts) != 1 || head(t, &posts[0]) != before {
			t.Fatalf("%d posts in the outage, the first %q, want %q", len(posts), head(t, &posts[0]), before)
		}
		e.after(time.Hour)
		seed(t, e.client.Caches, e.clk.Now())
		e.listed.no.Store(false)
		e.after(readyEvery)
	}
	e.wantPosts("back", "⭐ **4** · ", "⭐ **4** · ")
}

// TestOutageBeforeLook: a look that was queued before the outage asks nothing in it, and is made later.
func TestOutageBeforeLook(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.after(0)
	m := e.message(general, nil)
	e.stars(&m, 3)
	e.clk.Advance(lookAfter)
	due, _ := e.m.looks.take(e.clk.Now(), time.Minute)
	e.listed.no.Store(true)
	calls := e.calls(func() {
		for _, l := range due {
			e.m.enqueue(t.Context(), l)
		}
		<-e.m.queue.Settled()
	})
	if len(due) != 1 || len(calls) != 0 {
		t.Errorf("%d looks, calls %v", len(due), calls)
	}
	e.listed.no.Store(false)
	e.after(restFor)
	e.wantPosts("back", "⭐ **3** · ")
}

// TestPostedAnew: a message whose post was deleted, and its row with it, gets a new post. Discord answers a
// nonce it saw within minutes with the message made then, deleted or not.
func TestPostedAnew(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	e.stars(&m, 3)
	e.after(lookAfter)
	e.rest.RemoveMessage(e.wantPosts("first", "⭐ **3** · ")[0].ID)
	if _, err := e.pool.Exec(t.Context(), "DELETE FROM starboard_posts"); err != nil {
		t.Fatal(err)
	}
	e.stars(&m, 4)
	e.after(restFor)
	posts := e.wantPosts("anew", "⭐ **4** · ")
	if r, _ := e.row(&m); r.post != posts[0].ID {
		t.Errorf("row %+v, want post %d", r, posts[0].ID)
	}
}

// TestLostAnswerNotListed: the post whose answer was lost, in a crash too, isn't in Discord's list yet. The
// second attempt has the nonce of the first, so there is one post.
func TestLostAnswerNotListed(t *testing.T) {
	t.Parallel()
	for _, crash := range []bool{false, true} {
		e := newEnv(t)
		m := e.message(general, nil)
		e.rest.loseNext, e.rest.behind = true, true
		e.stars(&m, 3)
		e.after(lookAfter)
		if crash {
			e.start(false)
		}
		e.after(restFor)
		posts := e.wantPosts("second attempt", "⭐ **3** · ")
		if n := len(e.rest.Created()); n != 2 {
			t.Errorf("crash %v: sent %d times, want 2", crash, n)
		}
		if r, _ := e.row(&m); r.post != posts[0].ID {
			t.Errorf("crash %v: row %+v, want post %d", crash, r, posts[0].ID)
		}
	}
}

// TestStarboardNotCached: a starboard that isn't cached isn't deleted. The post whose answer was lost there is
// found.
func TestStarboardNotCached(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	e.rest.loseNext = true
	e.stars(&m, 3)
	e.after(lookAfter)
	e.client.Caches.RemoveChannel(board)
	e.after(restFor)
	if r, ok := e.row(&m); !ok || r.post != e.posts()[0].ID {
		t.Errorf("row %+v %v, want post %d", r, ok, e.posts()[0].ID)
	}
}

// TestFailedPostsDontCount: posts that failed take no place in the hour, and are made once Discord is back.
func TestFailedPostsDontCount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.clk.Advance(1234 * time.Nanosecond) // the table keeps microseconds
	e.rest.down = true
	msgs := make([]discord.Message, maxHourly)
	for i := range msgs {
		msgs[i] = e.message(general, nil)
		e.stars(&msgs[i], 3)
		e.after(lookAfter)
	}
	e.rest.down = false
	e.after(restLong)
	if n := len(e.posts()); n != maxHourly {
		t.Errorf("%d posts, want %d", n, maxHourly)
	}
	if n := len(e.m.hourly.made); n != maxHourly {
		t.Errorf("%d places taken, want %d", n, maxHourly)
	}
	if e.m.hourly.reached(e.clk.Now()) {
		t.Error("limit reached, though none was held back")
	}
}

// TestEditLimitThroughClient: Discord's limit on edits of old posts as the real client brings it, a 400 or a
// 429. Its code is read; a 429 also holds back the starboard's other edits, unsent, which neither count as
// failures of Discord nor are given up.
func TestEditLimitThroughClient(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusBadRequest, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			var asked atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked.Add(1)
				w.Header().Set("Via", "1.1 google")
				w.Header().Set("Content-Type", "application/json")
				if status == http.StatusTooManyRequests {
					w.Header().Set("Retry-After", "600")
				}
				w.WriteHeader(status)
				_, _ = fmt.Fprint(w, `{"code":30046,"message":"Maximum number of edits to messages older than 1 hour reached"}`) // the client sees
			}))
			t.Cleanup(srv.Close)
			log := slog.New(slog.DiscardHandler)
			limiter := restlimit.NoRetry(restlimit.New(rest.NewRateLimiter(rest.WithRateLimiterLogger(log)), time.Now, log))
			e := newEnv(t)
			msgs := make([]discord.Message, 8)
			for i := range msgs {
				msgs[i] = e.message(general, nil)
				e.stars(&msgs[i], 3)
			}
			e.after(lookAfter)
			e.rest.edits = rest.New(rest.NewClient("token", rest.WithURL(srv.URL), rest.WithRateLimiter(limiter), rest.WithLogger(log)))
			e.clk.Advance(oldPost)
			for i := range msgs {
				e.stars(&msgs[i], 4)
			}
			for range maxFails + 1 { // each star's look, and more retries than a failure gets
				e.after(restLong)
			}
			want := int32(1)
			if status == http.StatusBadRequest {
				want = int32(len(msgs) * maxFails)
			}
			if n := asked.Load(); n != want {
				t.Errorf("%d edits sent, want %d", n, want)
			}
			if r := e.m.queue.Stats().Routes[routeMessages]; r.Failures != 0 || r.State != "closed" {
				t.Errorf("route %+v", r)
			}
			if status == http.StatusTooManyRequests {
				if due, _ := e.m.looks.waitingNow(); due < len(msgs)-1 {
					t.Errorf("%d still wait, want those held back", due)
				}
				e.rest.edits = nil
				e.after(restLong)
				if n := len(e.rest.Updated()); n < len(msgs)-1 {
					t.Errorf("%d edited afterwards", n)
				}
			}
		})
	}
}

// TestStaffDeletedPost: an edit of a post staff deleted keeps the message off for good.
func TestStaffDeletedPost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	e.stars(&m, 3)
	e.after(lookAfter)
	e.rest.RemoveMessage(e.posts()[0].ID)
	for n := 4; n < 7; n++ {
		e.stars(&m, n)
		e.after(restFor)
	}
	e.wantPosts("deleted")
	if r, ok := e.row(&m); !ok || !r.off || r.post != 0 {
		t.Errorf("row %+v %v", r, ok)
	}
	// Its row goes once the message is too old to be posted.
	if err := e.m.db.expire(t.Context(), e.clk.Now().Add(-maxAge)); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.row(&m); !ok {
		t.Error("the row went too soon")
	}
	if err := e.m.db.expire(t.Context(), e.clk.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.row(&m); ok {
		t.Error("the row stays")
	}
}

// TestDeleteMember: a member's messages are marked to be taken off, without their author, and those marked
// aren't touched any more.
func TestDeleteMember(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.message(general, nil)
	e.stars(&m, 3)
	e.after(lookAfter)
	if err := DeleteMember(t.Context(), e.pool, artist); err != nil {
		t.Fatal(err)
	}
	var author *int64
	var removing, blocked bool
	if err := e.pool.QueryRow(t.Context(), "SELECT author_id, removing, blocked FROM starboard_posts").Scan(&author, &removing, &blocked); err != nil {
		t.Fatal(err)
	}
	if author != nil || !removing || !blocked {
		t.Errorf("author %v, removing %v, blocked %v", author, removing, blocked)
	}
	e.stars(&m, 4)
	if calls := e.calls(func() { e.after(restFor) }); len(calls) != 0 {
		t.Errorf("calls %v", calls)
	}
}

// TestHourlyLimit: the 11th message in an hour waits for its next star, also after a restart.
func TestHourlyLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msgs := make([]discord.Message, maxHourly+1)
	for i := range msgs {
		msgs[i] = e.message(general, nil)
		e.stars(&msgs[i], 3)
		e.after(lookAfter)
	}
	last := &msgs[maxHourly]
	if n := len(e.posts()); n != maxHourly || !e.m.hourly.reached(e.clk.Now()) {
		t.Fatalf("%d posts", n)
	}
	e.start(false)
	e.add(last)
	e.after(restFor)
	if n := len(e.posts()); n != maxHourly {
		t.Fatalf("%d posts after a restart", n)
	}
	e.clk.Advance(hour)
	e.add(last)
	e.after(lookAfter)
	if n := len(e.posts()); n != maxHourly+1 {
		t.Errorf("%d posts an hour later", n)
	}
}

// TestWaitsForMembers: nothing is counted until the members are cached, and the stars wait.
func TestWaitsForMembers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.listed.no.Store(true)
	m := e.message(general, nil)
	e.stars(&m, 3)
	if calls := e.calls(func() { e.after(time.Minute) }); len(calls) != 0 {
		t.Errorf("calls %v", calls)
	}
	e.listed.no.Store(false)
	e.after(readyEvery)
	e.wantPosts("listed", "⭐ **3** · ")
}

// TestShadow: the same count and checks, one entry a message, and nothing is written, on Discord or in the
// table. Posts of an earlier run stay as they are.
func TestShadow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	up := e.message(general, nil)
	e.stars(&up, 3)
	e.after(lookAfter)
	e.start(true)
	if got := len(e.m.Jobs()); got != 2 {
		t.Errorf("%d jobs", got)
	}
	done := e.rest.Forbid(t, discordtest.Allow(discordtest.MethodGetMessage, "Shadow reads"), discordtest.Allow(discordtest.MethodGetReactions, "Shadow counts"))
	m, few, staff := e.message(thread, nil), e.message(general, nil), e.message(staffRoom, nil)
	e.stars(&m, 4)
	e.stars(&few, 2)
	e.stars(&staff, 9)
	e.stars(&up, 9)
	e.after(lookAfter)
	e.stars(&m, 5)
	e.after(restFor)
	e.would.Want(t, shadowlog.Entry{
		Kind: shadowlog.KindStarboard, Channel: thread, Message: m.ID, Content: m.Content, Users: []snowflake.ID{artist}, Detail: shadowlog.Detail{Stars: 4},
	})
	if _, ok := e.row(&m); ok {
		t.Error("Shadow wrote a row")
	}
	done()
	e.wantPosts("of the run before", "⭐ **3** · ")
}

// TestFlood: 5,000 stars on 3,000 messages wait within the bounds, two are looked at at a time, and the queue
// drops none of those that got in.
func TestFlood(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	msgs := make([]discord.Message, 3000)
	for i := range msgs {
		msgs[i] = e.message(general, nil)
	}
	for i := range 5000 {
		e.add(&msgs[i%len(msgs)])
	}
	due, dropped := e.m.looks.waitingNow()
	if due != maxWaiting || dropped != 1000 || len(e.m.looks.kept) != maxWaiting {
		t.Fatalf("%d wait, %d dropped, %d kept", due, dropped, len(e.m.looks.kept))
	}
	calls := e.calls(func() { e.after(lookAfter) })
	if len(calls) != maxWaiting {
		t.Errorf("%d calls for %d messages", len(calls), maxWaiting)
	}
	if s := e.m.queue.Stats(); s.Dropped != 0 || s.Bytes != 0 {
		t.Errorf("queue %+v", s)
	}
	if due, _ = e.m.looks.waitingNow(); due != 0 {
		t.Errorf("%d still wait", due)
	}
	e.after(restFor)
	if n := len(e.m.looks.kept); n != 0 {
		t.Errorf("%d kept", n)
	}
}

// TestOtherEmoji: 10,000 reactions with other emoji make no request and no statement.
func TestOtherEmoji(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.after(0) // loaded
	defer e.rest.Forbid(t)()
	mem := discord.Member{User: discord.User{ID: fan}}
	n := e.queries(func() {
		for i := range 10_000 {
			name := fmt.Sprintf("🎉%d", i%7)
			g, msg, em := discordtest.GuildID, snowflake.ID(i+1), discord.PartialEmoji{Name: &name}
			for _, err := range []error{
				e.m.onAdd(t.Context(), discordtest.ReactionAdd(e.client, g, general, msg, mem, em)),
				e.m.onRemove(t.Context(), discordtest.ReactionRemove(e.client, g, general, msg, fan, em)),
				e.m.onRemoveEmoji(t.Context(), discordtest.ReactionRemoveEmoji(e.client, g, general, msg, em)),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		e.after(time.Minute)
	})
	if n != 0 || len(e.m.looks.kept) != 0 {
		t.Errorf("%d statements, %d messages noted", n, len(e.m.looks.kept))
	}
}
