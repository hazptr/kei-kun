package starboard

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/restlimit"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

const (
	appID = discordtest.SelfID
	// Emoji of other servers.
	wave  = snowflake.ID(1215000000000000701)
	dance = snowflake.ID(1215000000000000702) // animated
)

const (
	makesCopy   = discordtest.MethodCreateApplicationEmoji
	deletesCopy = discordtest.MethodDeleteApplicationEmoji
	listsCopies = discordtest.MethodGetApplicationEmojis
	edits       = discordtest.MethodUpdateMessage
)

// cdnFake is Discord's CDN, which has every emoji. Only dance moves.
type cdnFake struct {
	mu   sync.Mutex
	urls []string
	fail map[snowflake.ID]error  // 0: every one
	fits map[snowflake.ID]string // the size in pixels from which on one is small enough
}

func (c *cdnFake) Fetch(ctx context.Context, url string, _ int64) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.urls = append(c.urls, url)
	name, query, _ := strings.Cut(strings.TrimPrefix(url, "https://cdn.discordapp.com/emojis/"), ".webp?size=")
	id, _ := snowflake.Parse(name)
	size, ok := strings.CutSuffix(query, "&animated=true")
	switch fits, limited := c.fits[id]; {
	case !ok:
		return nil, cdnfetch.ErrURL
	case c.fail[0] != nil:
		return nil, c.fail[0]
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case c.fail[id] != nil:
		return nil, c.fail[id]
	case limited && size != fits:
		return nil, cdnfetch.ErrTooLarge
	case id == dance:
		return []byte("RIFF....WEBPANIM"), nil
	}
	return []byte("RIFF....WEBPVP8L"), nil
}

func (c *cdnFake) set(id snowflake.ID, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail == nil {
		c.fail = map[snowflake.ID]error{}
	}
	c.fail[id] = err
}

func (c *cdnFake) asked() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.urls)
}

// posted has a message with content on the starboard, by ⭐ alone.
func (e *env) posted(content string) discord.Message {
	e.t.Helper()
	return e.up(general, func(m *discord.Message) { m.Content = content })
}

// said is the text of the newest post.
func (e *env) said() string {
	e.t.Helper()
	box, _ := e.posts()[0].Components[0].(discord.ContainerComponent)
	text, _ := box.Components[1].(discord.TextDisplayComponent)
	_, said, _ := strings.Cut(text.Content, "\n")
	return said
}

// copyOf is the mention of the copy of id, under name; it fails the test without one.
func (e *env) copyOf(id snowflake.ID, name string) string {
	e.t.Helper()
	for _, x := range e.rest.Emojis(appID) {
		if x.Name == copyPrefix+id.String() {
			return discord.Emoji{ID: x.ID, Name: name, Animated: x.Animated}.Mention()
		}
	}
	e.t.Fatalf("no copy of %d", id)
	return ""
}

func (e *env) wantSaid(what, want string) {
	e.t.Helper()
	if got := e.said(); got != want {
		e.t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// ours are n emoji of the application, copies of emoji 1 to n made in that order.
func ours(n int, creator snowflake.ID) []discord.Emoji {
	out := make([]discord.Emoji, n)
	for i := range out {
		out[i] = discord.Emoji{ID: snowflake.ID(1000 + i), Name: fmt.Sprint(copyPrefix, i+1), Creator: &discord.User{ID: creator}}
	}
	return out
}

func names(list []discord.Emoji) []string {
	out := make([]string, len(list))
	for i := range list {
		out[i] = list[i].Name
	}
	return out
}

// whole reports whether m's post is recorded as lacking no copy that a later look may have.
func (e *env) whole(m *discord.Message) bool {
	e.t.Helper()
	r, _ := e.row(m)
	return r.shown&1 != 0
}

// TestCopyText: which emoji of a text are shown by a copy, and what of it stays as it is.
func TestCopyText(t *testing.T) {
	t.Parallel()
	const own, locked, lost = snowflake.ID(1215000000000000711), snowflake.ID(1215000000000000712), snowflake.ID(1215000000000000713)
	w, d := wave.String(), dance.String()
	for _, tt := range []struct {
		name, content, want string // want: with W, D and L for the copies of wave, dance and locked
		copies              int
	}{
		{"static", "hi <:wave:" + w + "> there", "hi W there", 1},
		{"animated", "<a:dance:" + d + ">", "D", 1},
		{"animated, written as still", "<:dance:" + d + ">", "D", 1},
		{"both, one twice", "<:wave:" + w + "><a:dance:" + d + "> <:wave:" + w + ">", "WD W", 2},
		{"the server's own", "<:own:" + own.String() + ">", "<:own:" + own.String() + ">", 0},
		{"own, for a role", "<:locked:" + locked.String() + ">", "L", 1},
		{"own, a lost slot", "<:lost:" + lost.String() + ">", "X", 1},
		{"in a spoiler", "||<:wave:" + w + ">||", "||W||", 1},
		{"in code", "`<:wave:" + w + ">`", "`<:wave:" + w + ">`", 0},
		{"in a block and outside", "```\n<:wave:" + w + ">\n``` <:wave:" + w + ">", "```\n<:wave:" + w + ">\n``` W", 1},
		{"escaped", `\<:wave:` + w + ">", `\<:wave:` + w + ">", 0},
		{"standard", "🔥 <@1215000000000000100>", "🔥 <@1215000000000000100>", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.client.Caches.AddEmoji(discord.Emoji{ID: own, GuildID: discordtest.GuildID, Name: "own", Available: true})
			e.client.Caches.AddEmoji(discord.Emoji{ID: locked, GuildID: discordtest.GuildID, Name: "locked", Available: true, Roles: []snowflake.ID{staffRole}})
			e.client.Caches.AddEmoji(discord.Emoji{ID: lost, GuildID: discordtest.GuildID, Name: "lost"})
			m := e.posted(tt.content)
			want := tt.want
			for sign, x := range map[string]emoji{"W": {id: wave, name: "wave"}, "D": {id: dance, name: "dance"}, "L": {id: locked, name: "locked"}, "X": {id: lost, name: "lost"}} {
				if strings.Contains(want, sign) {
					want = strings.ReplaceAll(want, sign, e.copyOf(x.id, x.name))
				}
			}
			e.wantSaid("posted", want)
			if strings.Contains(tt.want, "D") != strings.Contains(e.said(), "<a:dance:") {
				t.Errorf("animated: %q", e.said())
			}
			if n := count(e.rest.Methods(), makesCopy); n != tt.copies || !e.whole(&m) {
				t.Errorf("%d copies made, want %d; whole %v", n, tt.copies, e.whole(&m))
			}
			if n := count(e.rest.Methods(), listsCopies); n != min(tt.copies, 1) {
				t.Errorf("%d lists", n)
			}
			e.add(&m)
			if calls := e.calls(func() { e.after(restFor) }); slices.Contains(calls, edits) {
				t.Errorf("edited to show the same: %v", calls)
			}
		})
	}
}

// TestCopyLimits: 20 emoji a post, those the cut leaves, and no emoji cut in two by a longer ID.
func TestCopyLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var many strings.Builder
	for i := range maxPostEmoji + 5 {
		fmt.Fprintf(&many, "<:e:%d>", 1215000000000000800+i)
	}
	m := e.posted(many.String())
	if n := count(e.rest.Methods(), makesCopy); n != maxPostEmoji || !strings.HasSuffix(e.said(), "<:e:1215000000000000824>") || !e.whole(&m) {
		t.Errorf("%d copies, whole %v: %q", n, e.whole(&m), e.said())
	}
	e = newEnv(t)
	e.posted(strings.Repeat("x", maxText) + "<:wave:" + wave.String() + ">")
	if e.cdn.asked() != 0 {
		t.Error("an emoji past the cut is copied")
	}
	for pad := maxText - 40; pad <= maxText; pad++ { // the short ID grows to 19 digits
		p := testPost(content{text: strings.Repeat("x", pad) + "<:wave:77>"})
		p.wear(&dress{head: star, copies: map[snowflake.ID]emojiCopy{77: {id: wave}}})
		cut, _ := shorten(p.content.text)
		if discordfmt.Units(cut) > maxText || strings.Count(cut, "<") != strings.Count(cut, ">") {
			t.Fatalf("after %d characters: %q", pad, cut[maxText-60:])
		}
	}
}

// TestCopyTooLarge: a smaller size is taken where one is too large, and none too large at 64 pixels.
func TestCopyTooLarge(t *testing.T) {
	t.Parallel()
	for fits, want := range map[string]int{"64": 1, "none": 0} {
		e := newEnv(t)
		e.cdn.fits = map[snowflake.ID]string{wave: fits}
		m := e.posted("<:wave:" + wave.String() + ">")
		if n := count(e.rest.Methods(), makesCopy); n != want || e.cdn.asked() != 3 || !e.whole(&m) {
			t.Errorf("fits %s: %d copies, asked for %v", fits, n, e.cdn.urls)
		}
	}
}

// TestCopyFails: a failure leaves the emoji as it is. One that is final isn't tried again; after another one the next
// look makes the copy, also when the number is the same.
func TestCopyFails(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		cdn   error
		rest  error
		final bool
		pause time.Duration
	}{
		{name: "gone", cdn: cdnfetch.ErrGone, final: true},
		{name: "CDN 415", cdn: &cdnfetch.StatusError{Code: 415}, final: true},
		{name: "image refused", rest: discordtest.RESTError(http.StatusBadRequest, rest.JSONErrorCodeInvalidFormBody), final: true},
		{name: "CDN 429", cdn: &cdnfetch.StatusError{Code: 429}},
		{name: "CDN 502", cdn: &cdnfetch.StatusError{Code: 502}},
		{name: "CDN timeout", cdn: cdnfetch.ErrTimeout},
		{name: "full after all", rest: discordtest.RESTError(http.StatusBadRequest, rest.JSONErrorCodeMaximumEmojisReached)},
		{name: "Discord 502", rest: discordtest.RESTError(http.StatusBadGateway, 0)},
		{name: "forbidden", rest: discordtest.RESTError(http.StatusForbidden, 0)},
		{name: "not sent", rest: restlimit.ErrNotSent},
		{name: "429", rest: discordtest.RESTError(http.StatusTooManyRequests, 0), pause: emojiPause},
		{name: "429 of 5 minutes", rest: tooMany("300"), pause: 5 * time.Minute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			text := "<:wave:" + wave.String() + ">"
			if tt.cdn != nil {
				e.cdn.set(wave, tt.cdn)
			}
			if tt.rest != nil {
				e.rest.failNext(makesCopy, tt.rest)
			}
			m := e.posted(text)
			e.wantSaid("failed", text)
			if e.whole(&m) != tt.final {
				t.Errorf("whole %v", e.whole(&m))
			}
			if s := e.m.queue.Stats().Routes[routeMessages]; s.Failures != 0 || s.State != "closed" {
				t.Errorf("the posts' route: %+v", s)
			}
			e.cdn.set(wave, nil)
			if tt.final {
				for n := 6; n < 9; n++ {
					e.stars(&m, n)
					e.after(restFor)
				}
				e.wantPosts("final", "⭐ **8** · ")
				if e.cdn.asked() != 1 {
					t.Errorf("downloaded %d times", e.cdn.asked())
				}
				return
			}
			asked := e.cdn.asked()
			if tt.pause > restFor {
				e.stars(&m, 6)
				e.after(restFor)
				if e.cdn.asked() != asked || e.whole(&m) {
					t.Error("asked in the pause")
				}
				e.wantPosts("in the pause", "⭐ **6** · ")
				e.clk.Advance(tt.pause)
			}
			e.add(&m)
			e.after(restFor)
			e.wantSaid("the next look", e.copyOf(wave, "wave"))
			if !e.whole(&m) {
				t.Error("still lacking")
			}
		})
	}
}

func tooMany(seconds string) error {
	return &rest.Error{Response: &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {seconds}}}}
}

// TestCopyLostAnswer: Discord made the copy and the answer never came, or the bot stopped before it. The next look finds
// it by its name.
func TestCopyLostAnswer(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		e := newEnv(t)
		e.rest.loseCopy = true
		m := e.posted("<:wave:" + wave.String() + ">")
		if e.whole(&m) {
			t.Error("taken for shown")
		}
		if restart {
			e.start(false)
		}
		e.add(&m)
		e.after(restFor)
		e.wantSaid("found", e.copyOf(wave, "wave"))
		if n := count(e.rest.Methods(), makesCopy); n != 1 {
			t.Errorf("restart %v: %d creates", restart, n)
		}
	}
}

// TestCopyNameTaken: a copy the list didn't have yet is found once Discord says that its name is in use. One of
// somebody else by that name isn't taken, nor is the emoji given up for it, and the list is read again once a round.
func TestCopyNameTaken(t *testing.T) {
	t.Parallel()
	for _, creator := range []snowflake.ID{appID, artist} {
		e := newEnv(t)
		e.posted("<:other:55>") // the list is read
		taken := discord.Emoji{ID: 4000, Name: copyPrefix + wave.String(), Creator: &discord.User{ID: creator}}
		e.rest.SetEmojis(appID, append(e.rest.Emojis(appID), taken))
		var m discord.Message
		text := "<:wave:" + wave.String() + ">"
		calls := e.calls(func() { m = e.posted(text) })
		if count(calls, makesCopy) != 1 || count(calls, listsCopies) != 1 {
			t.Errorf("calls %v", calls)
		}
		want := "<:wave:4000>"
		if creator != appID {
			want = text
		}
		e.wantSaid("name in use", want)
		if e.whole(&m) != (creator == appID) || len(e.m.copies.dead) != 0 {
			t.Errorf("whole %v, %d given up", e.whole(&m), len(e.m.copies.dead))
		}
		e.add(&m)
		if calls := e.calls(func() { e.after(restFor) }); slices.Contains(calls, edits) {
			t.Errorf("edited to show the same: %v", calls)
		}
	}
}

// TestCopyRotation: with 1,900 emoji in the application the copy used longest ago goes for a new one, and nobody else's.
func TestCopyRotation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	others := []discord.Emoji{
		{ID: 1, Name: "vote_1_2", Creator: &discord.User{ID: appID}},
		{ID: 2, Name: "logo", Creator: &discord.User{ID: ownerID}},
		{ID: 3, Name: "star_9000", Creator: &discord.User{ID: ownerID}},
		{ID: 4, Name: "star_9001"},
		{ID: 5, Name: "star_09", Creator: &discord.User{ID: appID}},
	}
	e.rest.SetEmojis(appID, append(slices.Clone(others), ours(maxAppEmoji-len(others), appID)...))
	left := func() []string { return names(e.rest.Emojis(appID)) }

	// The post needs the two oldest itself, and the third goes for the new one.
	e.posted("<:wave:" + wave.String() + "> <:a:1> <:b:2>")
	if l := left(); len(l) != maxAppEmoji || slices.Contains(l, "star_3") || !slices.Contains(l, "star_1") || !slices.Contains(l, "star_2") {
		t.Fatalf("%d emoji, first %v", len(l), l[:9])
	}
	e.wantSaid("posted", e.copyOf(wave, "wave")+" <:a:1000> <:b:1001>")
	e.clk.Advance(itemTimeout)
	e.posted("<:dance:" + dance.String() + ">") // 1 and 2 were used after 4
	l := left()
	if len(l) != maxAppEmoji || slices.Contains(l, "star_4") || !slices.Contains(l, "star_1") {
		t.Errorf("%d emoji, first %v", len(l), l[:9])
	}
	for _, o := range others {
		if !slices.Contains(l, o.Name) {
			t.Errorf("%s is gone", o.Name)
		}
	}
}

// TestCopyNoRoom: a copy used within the time of a look isn't deleted, and without another nothing is asked. Nor is a
// new copy made when the old one can't be deleted; one that is gone already makes room.
func TestCopyNoRoom(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	portal := make([]discord.Emoji, maxAppEmoji)
	for i := range portal {
		portal[i] = discord.Emoji{ID: snowflake.ID(i + 1), Name: fmt.Sprint("logo", i)}
	}
	portal[0] = discord.Emoji{ID: 5000, Name: "star_77", Creator: &discord.User{ID: appID}}
	e.rest.SetEmojis(appID, portal)
	e.posted("<:used:77>")
	e.clk.Advance(time.Minute)
	text := "<:wave:" + wave.String() + ">"
	var m discord.Message
	calls := e.calls(func() { m = e.posted(text) })
	if slices.Contains(calls, makesCopy) || slices.Contains(calls, deletesCopy) || e.cdn.asked() != 0 || e.whole(&m) {
		t.Errorf("calls %v, %d downloads", calls, e.cdn.asked())
	}
	e.wantSaid("no room", text)
	e.clk.Advance(itemTimeout)
	for _, tt := range []struct {
		err  error
		made int
	}{
		{discordtest.RESTError(http.StatusForbidden, 0), 0},
		{discordtest.RESTError(http.StatusBadGateway, 0), 0},
		{discordtest.RESTError(http.StatusNotFound, rest.JSONErrorCodeUnknownEmoji), 1},
	} {
		e.rest.failNext(deletesCopy, tt.err)
		e.add(&m)
		if calls := e.calls(func() { e.after(restFor) }); count(calls, makesCopy) != tt.made {
			t.Errorf("%v: calls %v", tt.err, calls)
		}
	}
	e.wantSaid("room", e.copyOf(wave, "wave"))
}

// TestCopyMissing: a post that lacks copies is edited only for one it lacked, whatever fails, over restarts too, and a tie
// for its head stays.
func TestCopyMissing(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	text := "<:wave:" + wave.String() + "> <a:dance:" + dance.String() + ">"
	e.cdn.set(dance, cdnfetch.ErrTimeout)
	m := e.message(general, func(m *discord.Message) { m.Content = text })
	e.react(&m, given{"🔥": users(fan, 5)})
	e.thumbs(&m)
	e.after(lookAfter)
	have := e.copyOf(wave, "wave")
	e.wantSaid("one missing", have+" <a:dance:"+dance.String()+">")

	e.react(&m, given{"🔥": users(fan, 5), star: users(fan, 5)})
	same := func(what string) {
		t.Helper()
		e.thumbs(&m)
		if calls := e.calls(func() { e.after(restFor) }); slices.Contains(calls, edits) {
			t.Errorf("%s: calls %v", what, calls)
		}
		if e.whole(&m) {
			t.Errorf("%s: nothing is missing", what)
		}
	}
	asked := e.cdn.asked()
	same("the same again")
	if e.cdn.asked() == asked {
		t.Error("not tried again")
	}
	for range 3 {
		e.start(false)
		same("a restart")
	}
	e.start(false)
	e.rest.failNext(listsCopies, discordtest.RESTError(http.StatusBadGateway, 0))
	same("none known") // the post keeps the copy it has

	e.cdn.set(dance, nil)
	e.thumbs(&m)
	if calls := e.calls(func() { e.after(restFor) }); count(calls, edits) != 1 || !e.whole(&m) {
		t.Errorf("there at last: calls %v", calls)
	}
	e.wantSaid("there at last", have+" "+e.copyOf(dance, "dance"))
	e.wantPosts("the tie", "🔥 **5** · ")

	// One that turns out not to be there is no edit either, and isn't tried after that.
	e.cdn.set(5, cdnfetch.ErrTimeout)
	e.change(&m, func(m *discord.Message) { m.Content = "<:x:5>" })
	e.after(restFor)
	e.cdn.set(5, cdnfetch.ErrGone)
	e.thumbs(&m)
	if calls := e.calls(func() { e.after(restFor) }); slices.Contains(calls, edits) || !e.whole(&m) {
		t.Errorf("gone: whole %v, calls %v", e.whole(&m), calls)
	}
}

// TestCDNPause: with the CDN down one download is tried, and the next after a pause, also for other posts.
func TestCDNPause(t *testing.T) {
	t.Parallel()
	for _, down := range []error{&cdnfetch.StatusError{Code: 429}, &cdnfetch.StatusError{Code: 503}, cdnfetch.ErrTimeout, cdnfetch.ErrConnect} {
		e := newEnv(t)
		e.cdn.set(0, down)
		var many strings.Builder
		for i := range maxPostEmoji {
			fmt.Fprintf(&many, "<:e:%d>", 1215000000000000800+i)
		}
		e.posted(many.String())
		m := e.posted("<:wave:" + wave.String() + ">")
		if n := e.cdn.asked(); n != 1 {
			t.Errorf("%v: %d downloads", down, n)
		}
		e.add(&m)
		e.after(restFor)
		if n := e.cdn.asked(); n != 2 {
			t.Errorf("%v: %d downloads after the pause", down, n)
		}
	}
}

// TestCopyOneKeepsFailing: an emoji that fails at each look, in its download or its upload, holds up another once, and is
// given up after three failures while others work. The post still says which it lacks.
func TestCopyOneKeepsFailing(t *testing.T) {
	t.Parallel()
	const bad = snowflake.ID(1215000000000000799)
	for _, upload := range []bool{false, true} {
		e := newEnv(t)
		if upload {
			e.rest.refuseCopy = copyPrefix + bad.String()
		} else {
			e.cdn.set(bad, &cdnfetch.StatusError{Code: 500})
		}
		text := "<:bad:" + bad.String() + "> <:wave:" + wave.String() + ">"
		m := e.posted(text)
		e.wantSaid("first", text)
		e.add(&m)
		e.after(restFor)
		want := "<:bad:" + bad.String() + "> " + e.copyOf(wave, "wave")
		e.wantSaid("second", want)
		if e.whole(&m) {
			t.Error("taken for whole")
		}
		if len(e.m.copies.dead) != 0 {
			t.Error("given up after 2")
		}
		e.clk.Advance(emojiPause)
		if other := e.posted("<:o:100>"); !e.whole(&other) {
			t.Error("another post is held up")
		}
		e.add(&m)
		if calls := e.calls(func() { e.after(restFor) }); slices.Contains(calls, edits) {
			t.Errorf("edited to show the same: %v", calls)
		}
		e.clk.Advance(emojiPause)
		asked := e.cdn.asked()
		e.add(&m)
		e.after(restFor)
		if !e.whole(&m) || e.cdn.asked() != asked || e.m.copies.resting() {
			t.Errorf("upload %v: whole %v, %d more downloads", upload, e.whole(&m), e.cdn.asked()-asked)
		}
	}
}

// TestCopyOutage: an outage, however long, gives up no emoji.
func TestCopyOutage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.cdn.set(0, cdnfetch.ErrConnect)
	m := e.posted("<:wave:" + wave.String() + ">")
	for range 3 * maxFaults {
		e.add(&m)
		e.after(restFor)
	}
	e.cdn.set(0, nil)
	e.add(&m)
	e.after(restFor)
	e.wantSaid("over", e.copyOf(wave, "wave"))
}

// TestCopyTimeUp: a round whose own time ends during a request pauses nobody and is held against no emoji; a request that
// runs past its own limit does pause.
func TestCopyTimeUp(t *testing.T) {
	t.Parallel()
	for _, method := range []string{listsCopies, makesCopy, deletesCopy, "download"} {
		for _, up := range []bool{true, false} {
			api := &discordtest.Rest{}
			if method == deletesCopy {
				api.SetEmojis(appID, ours(maxAppEmoji, appID))
			}
			ctx, cancel := context.WithCancelCause(t.Context())
			end := func() error {
				if up {
					cancel(context.DeadlineExceeded)
				}
				return errLost
			}
			c := newCopies(&Deps{AppID: appID, REST: endingREST{Rest: api, method: method, end: end}, Self: self{}, Fetch: endingCDN{method: method, end: end}, Now: time.Now}, slog.New(slog.DiscardHandler))
			if _, whole := c.of(ctx, []emoji{{id: wave}}); whole {
				t.Errorf("%s: whole", method)
			}
			if c.resting() == up || up && len(c.faults) != 0 {
				t.Errorf("%s, time up %v: paused %v, %d blamed", method, up, c.resting(), len(c.faults))
			}
			cancel(nil)
		}
	}
}

// endingREST and endingCDN fail method with end's error.
type endingREST struct {
	*discordtest.Rest
	method string
	end    func() error
}

func (r endingREST) GetApplicationEmojis(app snowflake.ID, opts ...rest.RequestOpt) ([]discord.Emoji, error) {
	if r.method == listsCopies {
		return nil, r.end()
	}
	return r.Rest.GetApplicationEmojis(app, opts...)
}

func (r endingREST) CreateApplicationEmoji(app snowflake.ID, ec discord.EmojiCreate, opts ...rest.RequestOpt) (*discord.Emoji, error) {
	if r.method == makesCopy {
		return nil, r.end()
	}
	return r.Rest.CreateApplicationEmoji(app, ec, opts...)
}

func (r endingREST) DeleteApplicationEmoji(app, id snowflake.ID, opts ...rest.RequestOpt) error {
	if r.method == deletesCopy {
		return r.end()
	}
	return r.Rest.DeleteApplicationEmoji(app, id, opts...)
}

type endingCDN struct {
	method string
	end    func() error
}

func (c endingCDN) Fetch(context.Context, string, int64) ([]byte, error) {
	if c.method == "download" {
		return nil, c.end()
	}
	return []byte("RIFF"), nil
}

// TestStoredParts: what is stored tells which copies a post lacks, and is never taken for another post's.
func TestStoredParts(t *testing.T) {
	t.Parallel()
	c, other := content{text: "a"}, content{text: "b"}
	sum, not := c.sum(false, emoji{name: star}), other.sum(false, emoji{name: star})
	all := dress{late: true, missing: partBits &^ 1}
	last := dress{late: true, missing: 1 << (partShift + maxPostEmoji - 1)}
	for _, d := range []dress{{}, all, last} {
		if s := d.stored(sum); !showsSum(s, sum) || showsSum(s, not) || d.mends(s) || (s&1 == 0) != d.late {
			t.Errorf("%+v: stored %x of %x", d, s, sum)
		}
	}
	if s := all.stored(sum); !last.mends(s) || all.mends(last.stored(sum)) || showsSum(0, sum) {
		t.Error("what is missing isn't told")
	}
}

// TestCopyDeletedLater: after a copy went for others its post stays as it is, and gets a new one when it is next edited.
func TestCopyDeletedLater(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.posted("<:wave:" + wave.String() + ">")
	old := e.copyOf(wave, "wave")
	e.rest.SetEmojis(appID, nil)
	e.start(false)
	if calls := e.calls(func() { e.after(0); e.after(restFor) }); slices.Contains(calls, edits) || slices.Contains(calls, makesCopy) {
		t.Errorf("calls %v", calls)
	}
	e.stars(&m, 6)
	e.after(restFor)
	if now := e.copyOf(wave, "wave"); now == old || e.said() != now {
		t.Errorf("shows %q, had %q", e.said(), old)
	}
}

// TestCopyOnEdit: an edit of the original that adds an emoji shows it.
func TestCopyOnEdit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.posted("Finished")
	e.change(&m, func(m *discord.Message) { m.Content = "Finished <a:dance:" + dance.String() + ">" })
	e.after(restFor)
	e.wantSaid("edited", "Finished "+e.copyOf(dance, "dance"))
}

// TestUpgrade: posts of the version before are edited once if they have a custom emoji or another head, else never.
func TestUpgrade(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, content string
		on            given
		edits         int
	}{
		{"⭐, text", "Finished", given{star: users(fan, 5)}, 0},
		{"⭐, emoji in code", "`<:wave:1>`", given{star: users(fan, 5)}, 0},
		{"⭐, custom emoji", "<:wave:1>", given{star: users(fan, 5)}, 1},
		{"👍, text", "Finished", given{thumb: users(fan, 5)}, 1},
		{"a tie with ⭐", "Finished", given{thumb: users(fan, 5), star: users(fan, 5)}, 0},
	} {
		e := anyEnv(t)
		m := e.message(general, func(m *discord.Message) { m.Content = tt.content })
		e.react(&m, tt.on)
		e.thumbs(&m)
		e.after(lookAfter)
		c := content{text: tt.content}
		if _, err := e.pool.Exec(t.Context(), "UPDATE starboard_posts SET shown = $1", oldSum(&c)); err != nil {
			t.Fatal(err)
		}
		for run := range 2 {
			e.start(false)
			calls := e.calls(func() { e.after(restFor); e.after(restFor) })
			if want := tt.edits * (1 - run); count(calls, edits) != want {
				t.Errorf("%s, start %d: %d edits, want %d", tt.name, run+1, count(calls, edits), want)
			}
		}
	}
}

// oldSum is content.sum as the version before copies had it, of a text not covered.
func oldSum(c *content) int64 {
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%t %q %+v %+v", false, c.text, c.pictures, c.files)
	return int64(h.Sum64() | 1)
}

// inOrder has m list emoji in that order, as Discord does by who came first.
func (e *env) inOrder(m *discord.Message, list ...discord.Emoji) {
	e.t.Helper()
	m.Reactions = nil
	for _, x := range list {
		m.Reactions = append(m.Reactions, discord.MessageReaction{Emoji: x})
	}
	e.rest.SetMessage(*m)
}

// TestHead: with any emoji the one given most is before the number.
func TestHead(t *testing.T) {
	t.Parallel()
	fire := discord.Emoji{Name: "🔥"}
	five, two := users(fan, 5), users(fan, 2)
	danceKey := "dance:" + dance.String()
	for _, tt := range []struct {
		name  string
		order []discord.Emoji
		on    given
		want  string
	}{
		{"🔥 only", nil, given{"🔥": five}, "🔥 **5** · "},
		{"normal and super together", nil, given{thumb: users(fan, 3), "🔥": two, "🔥+": users(fan+3, 2)}, "🔥 **5** · "},
		{"a tie: Discord's first", []discord.Emoji{fire, {Name: thumb}}, given{thumb: five, "🔥": five}, "🔥 **5** · "},
		{"a tie with ⭐", []discord.Emoji{fire, {Name: star}}, given{star: five, "🔥": five}, "⭐ **5** · "},
		{"⭐ given less", nil, given{star: two, "🔥": five}, "🔥 **5** · "},
		{"another server's", nil, given{blob: five}, "copy"},
		{"another server's, animated", []discord.Emoji{{ID: dance, Name: "dance"}}, given{danceKey: five}, "copy"},
		{"the server's own", nil, given{"own:1215000000000000711": five}, "<:own:1215000000000000711> **5** · "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := anyEnv(t)
			e.client.Caches.AddEmoji(discord.Emoji{ID: 1215000000000000711, GuildID: discordtest.GuildID, Name: "own", Available: true})
			m := e.message(general, nil)
			e.react(&m, tt.on)
			if tt.order != nil {
				e.inOrder(&m, tt.order...)
			}
			e.thumbs(&m)
			e.after(lookAfter)
			want := tt.want
			if want == "copy" {
				if tt.order == nil {
					want = e.copyOf(1215000000000000777, "blob")
				} else if want = e.copyOf(dance, "dance"); !strings.HasPrefix(want, "<a:") {
					t.Errorf("not animated: %s", want)
				}
			}
			e.wantPosts(tt.name, want)
			e.thumbs(&m)
			if calls := e.calls(func() { e.after(restFor) }); slices.Contains(calls, edits) {
				t.Error("edited to show the same")
			}
		})
	}
}

// TestHeadDeletedEmoji: an emoji deleted from its server has no name under a message, and gets one.
func TestHeadDeletedEmoji(t *testing.T) {
	t.Parallel()
	on := reactionsOn(&discord.Message{Reactions: []discord.MessageReaction{{Emoji: discord.Emoji{ID: wave}, Count: 5}}}, true)
	if got := on.head(&content{}, false, 0); got != (emoji{id: wave, name: "emoji"}) {
		t.Errorf("%+v", got)
	}
}

// TestHeadFails: a head that can't be copied is ⭐: for good, or until the next look.
func TestHeadFails(t *testing.T) {
	t.Parallel()
	const id = snowflake.ID(1215000000000000777)
	for _, err := range []error{cdnfetch.ErrGone, cdnfetch.ErrTimeout} {
		e := anyEnv(t)
		e.cdn.set(id, err)
		m := e.message(general, nil)
		e.react(&m, given{blob: users(fan, 5)})
		e.thumbs(&m)
		e.after(lookAfter)
		e.wantPosts("failed", "⭐ **5** · ")
		e.cdn.set(id, nil)
		e.thumbs(&m)
		e.after(restFor)
		want := "⭐ **5** · "
		if err == cdnfetch.ErrTimeout { //nolint:errorlint // the row's own value
			want = e.copyOf(id, "blob") + " **5** · "
		}
		e.wantPosts("the next look", want)
	}
}

// TestHeadFollows: the head stays through a tie and changes, with one edit, when another emoji is given more often, also
// when the number is the same.
func TestHeadFollows(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	m := e.message(general, nil)
	five := users(fan, 5)
	look := func(on given) int {
		e.react(&m, on)
		e.inOrder(&m, discord.Emoji{Name: star}, discord.Emoji{Name: "🔥"})
		e.thumbs(&m)
		return count(e.calls(func() { e.after(restFor) }), edits)
	}
	look(given{"🔥": five, star: five[:4]})
	e.wantPosts("first", "🔥 **5** · ")
	if n := look(given{"🔥": five, star: five}); n != 0 {
		t.Errorf("a tie: %d edits", n)
	}
	e.wantPosts("a tie", "🔥 **5** · ")
	if n := look(given{"🔥": five[:4], star: five}); n != 1 {
		t.Errorf("overtaken: %d edits", n)
	}
	e.wantPosts("overtaken", "⭐ **5** · ")
	if n := look(given{"🔥": five, star: five}); n != 0 {
		t.Errorf("a tie again: %d edits", n)
	}
}

// TestCopyChannelCloses: a channel closed while the emoji are copied gets neither a post nor an edit.
func TestCopyChannelCloses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.posted("Finished")
	closes := func() {
		e.rest.during = map[string]func(){makesCopy: func() { e.hide(general, true) }}
	}
	closes()
	e.change(&m, func(m *discord.Message) { m.Content = "<:wave:" + wave.String() + ">" })
	calls := e.calls(func() { e.after(restFor) })
	if !slices.Contains(calls, makesCopy) || slices.Contains(calls, edits) {
		t.Errorf("edit: calls %v", calls)
	}
	e.hide(general, false)
	closes()
	other := e.message(general, func(m *discord.Message) { m.Content = "<a:dance:" + dance.String() + ">" })
	e.stars(&other, 5)
	calls = e.calls(func() { e.after(lookAfter) })
	if _, ok := e.row(&other); ok || !slices.Contains(calls, makesCopy) || slices.Contains(calls, discordtest.MethodCreateMessage) {
		t.Errorf("post: calls %v", calls)
	}
}

// TestCopyShadow: Shadow makes no copies.
func TestCopyShadow(t *testing.T) {
	t.Parallel()
	e := anyEnv(t)
	e.start(true)
	m := e.message(general, func(m *discord.Message) { m.Content = "<:wave:" + wave.String() + ">" })
	e.react(&m, given{blob: users(fan, 5)})
	e.thumbs(&m)
	calls := e.calls(func() { e.after(lookAfter) })
	if slices.Contains(calls, listsCopies) || slices.Contains(calls, makesCopy) || e.cdn.asked() != 0 {
		t.Errorf("calls %v", calls)
	}
	e.would.Want(t, shadowlog.Entry{
		Kind: shadowlog.KindStarboard, Channel: general, Message: m.ID, Content: m.Content, Users: []snowflake.ID{artist}, Detail: shadowlog.Detail{Stars: 5},
	})
}

// TestCopyNoTime: a look with too little time left makes no copies, and says that some are missing.
func TestCopyNoTime(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx, cancel := context.WithTimeout(t.Context(), postReserve)
	defer cancel()
	out, whole := e.m.copies.of(ctx, []emoji{{id: wave, name: "wave"}})
	if len(out) != 0 || whole || len(e.rest.Methods()) != 0 {
		t.Errorf("%v %v, calls %v", out, whole, e.rest.Methods())
	}
}

// waitingREST holds each upload until it is let go.
type waitingREST struct {
	*discordtest.Rest
	begun, goOn chan struct{}
}

func (w *waitingREST) CreateApplicationEmoji(app snowflake.ID, ec discord.EmojiCreate, opts ...rest.RequestOpt) (*discord.Emoji, error) {
	w.begun <- struct{}{}
	<-w.goOn
	return w.Rest.CreateApplicationEmoji(app, ec, opts...)
}

// self is the bot.
type self struct{}

func (self) ID() snowflake.ID { return appID }

// TestCopiesTogether: a post whose copies are there doesn't wait for one that has some made, and one emoji two posts need
// is copied once.
func TestCopiesTogether(t *testing.T) {
	t.Parallel()
	api := &waitingREST{Rest: &discordtest.Rest{}, begun: make(chan struct{}, 2), goOn: make(chan struct{})}
	api.SetEmojis(appID, ours(3, appID))
	c := newCopies(&Deps{AppID: appID, REST: api, Self: self{}, Fetch: &cdnFake{}, Now: time.Now}, slog.New(slog.DiscardHandler))
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if out, whole := c.of(t.Context(), []emoji{{id: wave}, {id: 2}}); !whole || len(out) != 2 {
				t.Errorf("%v %v", out, whole)
			}
		})
	}
	<-api.begun
	if out, whole := c.of(t.Context(), []emoji{{id: 1}, {id: 2}}); !whole || len(out) != 2 {
		t.Errorf("%v %v", out, whole)
	}
	close(api.goOn)
	wg.Wait()
	if n := count(api.Methods(), makesCopy); n != 1 {
		t.Errorf("%d copies", n)
	}
}

// TestDeadBounded: the emoji that can't be copied are forgotten when there are too many.
func TestDeadBounded(t *testing.T) {
	t.Parallel()
	c := newCopies(&Deps{}, slog.New(slog.DiscardHandler))
	for i := range maxDead + 1 {
		c.bury(snowflake.ID(i + 1))
	}
	if len(c.dead) != 1 {
		t.Errorf("%d remembered", len(c.dead))
	}
}
