package emoji

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// TestAddDiscordEmoji: a custom emoji is downloaded at 128 px, listed and created with the
// reason naming the actor, logged to the mod log pinging nobody, and counted in the slots.
func TestAddDiscordEmoji(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.http.serve(rendition(emojiA, false, 128), served{body: webpImage(false, 4000), ctype: "image/webp"})
	res, refusal := e.add(t.Context(), discordInput(emojiA, false, "party_blob"), "")
	if refusal.Kind != 0 || res.Emoji.Name != "party_blob" {
		t.Fatalf("add = %+v %+v", res, refusal)
	}
	if got := e.methods(); !slices.Equal(got, []string{discordtest.MethodGetEmojis, discordtest.MethodCreateEmoji}) {
		t.Errorf("calls %v", got)
	}
	c := e.rest.Calls()[1]
	if want := fmt.Sprintf("someone (%d) via command: Discord emoji %d", actorID, emojiA); c.Reason != want {
		t.Errorf("reason %q, want %q", c.Reason, want)
	}
	if !c.HasDeadline || !strings.HasPrefix(e.rest.EmojiCreates()[0].Image.String(), "data:image/webp;base64,") {
		t.Errorf("create %+v", c)
	}
	posts := e.posts.all()
	if len(posts) != 1 || posts[0].channel != modLog || posts[0].post.AllowedMentions != nil {
		t.Fatalf("posts %+v", posts)
	}
	want := fmt.Sprintf("Emoji added: <:party_blob:%d> party\\_blob · Discord emoji · by <@%d>", res.Emoji.ID, actorID)
	if got := posts[0].post.Content; got != want {
		t.Errorf("log line %q, want %q", got, want)
	}
	if s, _ := e.m.slotCounts(e.m.slots.list); s.Used != 1 {
		t.Errorf("slot cache %+v", e.m.slots.list)
	}
	if got := e.http.urls(); !slices.Equal(got, []string{rendition(emojiA, false, 128)}) {
		t.Errorf("downloads %v", got)
	}
}

// TestAddStepsDown: a rendition over 256 KiB is skipped for the next smaller.
func TestAddStepsDown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.http.serve(rendition(emojiA, true, 128), served{body: webpImage(true, maxImage+1)})
	e.http.serve(rendition(emojiA, true, 96), served{body: webpImage(true, maxImage)})
	if _, refusal := e.add(t.Context(), discordInput(emojiA, true, "big"), ""); refusal.Kind != 0 {
		t.Fatalf("refused %+v", refusal)
	}
	if got := e.http.urls(); len(got) != 2 || got[1] != rendition(emojiA, true, 96) {
		t.Errorf("downloads %v", got)
	}
	all := newEnv(t)
	for _, s := range []int{128, 96, 64} {
		all.http.serve(rendition(emojiA, false, s), served{body: pngImage(maxImage + 1)})
	}
	if _, refusal := all.add(t.Context(), discordInput(emojiA, false, "big"), ""); refusal.Msg.ID != msgTooLarge().ID {
		t.Errorf("all over: %+v", refusal)
	}
	if got := all.methods(); len(got) != 0 {
		t.Errorf("calls %v", got)
	}
}

// TestAddSlotFromBytes: a lying a|s flag picks the renditions tried, never the slot, and a lying
// Content-Type changes nothing: the sniffed bytes decide both.
func TestAddSlotFromBytes(t *testing.T) {
	t.Parallel()
	// Static slots full, animated free: "animated" bytes behind an s flag still need an animated slot.
	e := newEnv(t)
	e.rest.SetEmojis(discordtest.GuildID, emojis("s", 50, false, 5000))
	e.http.serve(rendition(emojiA, false, 128), served{body: gifImage(300), ctype: "image/png"})
	res, refusal := e.add(t.Context(), discordInput(emojiA, false, "moving"), "")
	if refusal.Kind != 0 {
		t.Fatalf("refused %+v", refusal)
	}
	if !strings.HasPrefix(e.rest.EmojiCreates()[0].Image.String(), "data:image/gif;base64,") || !res.Emoji.Animated {
		t.Errorf("created %+v from %q", res.Emoji, e.rest.EmojiCreates()[0].Image.String()[:30])
	}
	// Animated slots full: an a flag on still bytes takes a static slot.
	e = newEnv(t)
	e.rest.SetEmojis(discordtest.GuildID, emojis("a", 50, true, 5000))
	e.http.serve(rendition(emojiA, true, 128), served{body: webpImage(false, 300), ctype: "image/gif"})
	if _, refusal := e.add(t.Context(), discordInput(emojiA, true, "still"), ""); refusal.Kind != 0 {
		t.Fatalf("refused %+v", refusal)
	}
	// And the other way: an s flag on animated bytes with animated slots full is refused.
	e = newEnv(t)
	e.rest.SetEmojis(discordtest.GuildID, emojis("a", 50, true, 5000))
	e.http.serve(rendition(emojiA, false, 128), served{body: webpImage(true, 300)})
	if _, refusal := e.add(t.Context(), discordInput(emojiA, false, "liar"), ""); refusal.Msg.ID != msgNoAnimatedSlots().ID {
		t.Errorf("refusal %+v", refusal)
	}
	if got := e.methods(); slices.Contains(got, discordtest.MethodCreateEmoji) {
		t.Errorf("calls %v", got)
	}
	// Not an image, whatever it says.
	e = newEnv(t)
	e.http.serve(rendition(emojiA, false, 128), served{body: []byte("<svg/>"), ctype: "image/webp"})
	if _, refusal := e.add(t.Context(), discordInput(emojiA, false, "svg"), ""); refusal.Msg.ID != msgNotImage().ID {
		t.Errorf("svg %+v", refusal)
	}
}

// TestAddRefusals: the name and the slots, checked against the list under the lock; a refusal
// sends no create.
func TestAddRefusals(t *testing.T) {
	t.Parallel()
	taken := discord.Emoji{ID: emojiB, Name: "Party_Blob", Creator: &discord.User{ID: otherBot}}
	for _, tt := range []struct {
		name  string
		list  []discord.Emoji
		in    Input
		given string
		want  core.Msg
	}{
		{"name in use, any case", []discord.Emoji{taken}, discordInput(emojiA, false, "party_blob"), "", msgNameInUse(fmt.Sprintf("<:Party_Blob:%d>", emojiB))},
		{"no static slot", emojis("s", 50, false, 5000), discordInput(emojiA, false, "x1"), "", msgNoStaticSlots()},
		{"name too short", nil, discordInput(emojiA, false, "x"), "", msgNameInvalid()},
		{"given name invalid", nil, discordInput(emojiA, false, "fine"), "bad name", msgNameInvalid()},
		{"link without a name", nil, discordInput(emojiA, false, ""), "", msgNameInvalid()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.rest.SetEmojis(discordtest.GuildID, tt.list)
			e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
			_, refusal := e.add(t.Context(), tt.in, tt.given)
			if refusal.Kind != Refused || refusal.Msg.English() != tt.want.English() {
				t.Errorf("refusal %+v, want %q", refusal, tt.want.English())
			}
			if slices.Contains(e.methods(), discordtest.MethodCreateEmoji) {
				t.Errorf("created: %v", e.methods())
			}
		})
	}
}

// TestAddPreCheck: with a list under a minute old, a name in use or a full kind is refused before
// any download.
func TestAddPreCheck(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.setList(append(emojis("s", 50, false, 5000), discord.Emoji{ID: emojiB, Name: "taken"}), e.m.writeGen())
	for _, in := range []struct {
		in   Input
		want core.Msg
	}{
		{discordInput(emojiA, false, "TAKEN"), msgNameInUse(fmt.Sprintf("<:taken:%d>", emojiB))},
		{discordInput(emojiA, false, "fresh"), msgNoStaticSlots()},
	} {
		_, refusal, err := e.m.Prepare(t.Context(), actor(), in.in, "")
		if err != nil || refusal.Msg.English() != in.want.English() {
			t.Errorf("refusal %+v %v, want %q", refusal, err, in.want.English())
		}
	}
	if got := e.http.urls(); len(got) != 0 {
		t.Errorf("downloaded %v", got)
	}
}

// TestAddDiscordCodes: each create refusal Discord answers maps to its message, with no second
// attempt.
func TestAddDiscordCodes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		code   rest.JSONErrorCode
		status int
		want   core.Msg
	}{
		{rest.JSONErrorCodeMaximumEmojisReached, http.StatusBadRequest, msgNoStaticSlots()},
		{rest.JSONErrorCodeMaximumAnimatedEmojisReached, http.StatusBadRequest, msgNoAnimatedSlots()},
		{rest.JSONErrorCodeFileUploadedExceedsMaximumSize, http.StatusBadRequest, msgTooLarge()},
		{rest.JSONErrorCodeFailedToResizeAssetBelowMaximumSize, http.StatusBadRequest, msgTooLarge()},
		{rest.JSONErrorCodeInvalidFormBody, http.StatusBadRequest, msgImageRefused()},
		{rest.JSONErrorCodeInvalidFileUploaded, http.StatusBadRequest, msgImageRefused()},
		{rest.JSONErrorCodeMissingAccess, http.StatusForbidden, msgMissingPermission()},
		{rest.JSONErrorCodeLackPermissionsToPerformAction, http.StatusForbidden, msgMissingPermission()},
		{0, http.StatusBadRequest, msgImageRefused()}, // 400 without a JSON code: over the size, say
	} {
		t.Run(fmt.Sprint(tt.code), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.rest.Fail(discordtest.MethodCreateEmoji, discordtest.RESTError(tt.status, tt.code))
			e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
			_, refusal := e.add(t.Context(), discordInput(emojiA, false, "code"), "")
			if refusal.Kind != Refused || refusal.Msg.ID != tt.want.ID {
				t.Errorf("refusal %+v, want %s", refusal, tt.want.ID)
			}
			if got := e.methods(); !slices.Equal(got, []string{discordtest.MethodGetEmojis, discordtest.MethodCreateEmoji}) {
				t.Errorf("calls %v", got)
			}
			if len(e.posts.all()) != 0 {
				t.Error("logged a refused add")
			}
		})
	}
}

// TestAddMissingPermission: without Create Expressions by the cache, no Discord call.
func TestAddMissingPermission(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID, OwnerID: otherBot}})
	e.caches.AddRole(discord.Role{ID: discordtest.GuildID, GuildID: discordtest.GuildID, Permissions: discord.PermissionSendMessages})
	e.caches.AddMember(discord.Member{User: discord.User{ID: discordtest.SelfID}, GuildID: discordtest.GuildID})
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
	if _, refusal := e.add(t.Context(), discordInput(emojiA, false, "perm"), ""); refusal.Msg.ID != msgMissingPermission().ID {
		t.Errorf("refusal %+v", refusal)
	}
	if got := e.methods(); len(got) != 0 {
		t.Errorf("calls %v", got)
	}
}

// TestAddBackoff: a 429 on the create or the list sets the backoff from Retry-After (the body's
// retry_after without one) at once, with no second request and no wait, and releases the lock;
// the next add is refused before downloading until it passes. The limiter's own deadline with
// the caller's context live backs off 30 s.
func TestAddBackoff(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		method string
		err    error
		wait   time.Duration
	}{
		{"create 429 header", discordtest.MethodCreateEmoji, tooMany("7", ""), 7 * time.Second},
		{"create 429 body", discordtest.MethodCreateEmoji, tooMany("", `{"retry_after": 12.5, "global": false}`), 12500 * time.Millisecond},
		{"create 429 clamped low", discordtest.MethodCreateEmoji, tooMany("0.2", ""), minBackoff},
		{"create 429 clamped high", discordtest.MethodCreateEmoji, tooMany("86400", ""), maxBackoff},
		{"list 429", discordtest.MethodGetEmojis, tooMany("9", ""), 9 * time.Second},
		{"limiter deadline", discordtest.MethodCreateEmoji, fmt.Errorf("lock: %w", fmt.Errorf("%w: %w", restlimit.ErrNotSent, context.DeadlineExceeded)), limiterBackoff},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.rest.Fail(tt.method, tt.err)
				e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
				start := time.Now()
				_, refusal := e.add(t.Context(), discordInput(emojiA, false, "first"), "")
				if refusal.Kind != Paused || !refusal.Until.Equal(start.Add(tt.wait)) {
					t.Fatalf("refusal %+v, want paused until +%v", refusal, tt.wait)
				}
				if waited := time.Since(start); waited != 0 {
					t.Errorf("waited %v", waited)
				}
				calls := e.methods()
				if n := strings.Count(strings.Join(calls, " "), tt.method); n != 1 {
					t.Errorf("calls %v, want one %s", calls, tt.method)
				}
				if !e.m.lock.TryAcquire(1) {
					t.Fatal("lock held")
				}
				e.m.lock.Release(1)
				if h := e.m.Health(t.Context()); healthtest.Figure(&h, "Changes paused until") == "" {
					t.Errorf("health %s", healthtest.Text(&h))
				}
				downloads := len(e.http.urls())
				_, refusal = e.add(t.Context(), discordInput(emojiB, false, "second"), "")
				if refusal.Kind != Paused || refusal.Msg.English() != msgPaused(discordTime(start.Add(tt.wait))).English() {
					t.Errorf("next add %+v", refusal)
				}
				if len(e.http.urls()) != downloads || len(e.methods()) != len(calls) {
					t.Errorf("next add downloaded or called: %v %v", e.http.urls(), e.methods())
				}
				time.Sleep(tt.wait)
				if until := e.m.pausedUntil(); !until.IsZero() {
					t.Errorf("still paused until %v", until)
				}
			})
		})
	}
}

// TestAddLimiterDeadlineCallerGone: the limiter's refusal once the caller's context is gone is
// Not added, with no backoff.
func TestAddLimiterDeadlineCallerGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{rest: func(r *discordtest.Rest) emojiREST {
		return &cancelOnCreate{Rest: r, err: fmt.Errorf("%w: %w", restlimit.ErrNotSent, context.Canceled)}
	}})
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
	ctx, cancel := context.WithCancel(t.Context())
	e.cancelOnCreate().cancel = cancel
	_, refusal := e.add(ctx, discordInput(emojiA, false, "gone"), "")
	if refusal.Msg.ID != msgNotAdded().ID || !e.m.pausedUntil().IsZero() {
		t.Errorf("refusal %+v, paused %v", refusal, e.m.pausedUntil())
	}
}

// cancelOnCreate is the module's REST client, a cancelOnCreate.
func (e *env) cancelOnCreate() *cancelOnCreate {
	e.t.Helper()
	c, ok := e.m.rest.(*cancelOnCreate)
	if !ok {
		e.t.Fatalf("REST %T", e.m.rest)
	}
	return c
}

// cancelOnCreate is the fake, whose CreateEmoji first creates (when create is set), then cancels
// the caller's context and fails with err.
type cancelOnCreate struct {
	*discordtest.Rest
	create bool
	cancel context.CancelFunc
	err    error
}

func (c *cancelOnCreate) CreateEmoji(guildID snowflake.ID, ec discord.EmojiCreate, opts ...rest.RequestOpt) (*discord.Emoji, error) {
	if c.create {
		if _, err := c.Rest.CreateEmoji(guildID, ec, opts...); err != nil {
			return nil, err
		}
	}
	if c.cancel != nil {
		c.cancel()
	}
	return nil, c.err
}

// TestAddAmbiguousCreate: a create that may have landed (a server error, a timeout) is decided
// by the detached re-list, which runs even after the caller's context is gone: the bot's new
// emoji of the name is the result, anything else Not added.
func TestAddAmbiguousCreate(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		landed  bool
		creator snowflake.ID
		found   bool
	}{
		{"landed", true, discordtest.SelfID, true},
		{"never landed", false, discordtest.SelfID, false},
		{"someone else's", true, otherBot, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, envOpts{rest: func(r *discordtest.Rest) emojiREST {
				return &cancelOnCreate{Rest: r, create: tt.landed, err: discordtest.RESTError(http.StatusBadGateway, 0)}
			}})
			e.rest.SetEmojiCreator(tt.creator)
			e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
			ctx, cancel := context.WithCancel(t.Context())
			e.cancelOnCreate().cancel = cancel
			res, refusal := e.add(ctx, discordInput(emojiA, false, "maybe"), "")
			if tt.found != (refusal.Kind == 0 && res.Emoji.Name == "maybe") || !tt.found && refusal.Msg.ID != msgNotAdded().ID {
				t.Fatalf("add %+v %+v, want found %v", res, refusal, tt.found)
			}
			calls := e.rest.Calls()
			last := calls[len(calls)-1]
			if last.Method != discordtest.MethodGetEmojis || last.CtxDone || !last.HasDeadline ||
				strings.Count(strings.Join(e.methods(), " "), discordtest.MethodGetEmojis) != 2 {
				t.Errorf("calls %+v, want a re-list on a live context", calls)
			}
			if got := len(e.posts.all()); got != map[bool]int{true: 1, false: 0}[tt.found] {
				t.Errorf("%d posts", got)
			}
		})
	}
}

// TestAddRelistBackoff: a 429 on the detached re-list pauses adds like one on the list or the
// create; whether the emoji was added stays open.
func TestAddRelistBackoff(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{rest: func(r *discordtest.Rest) emojiREST {
		return &cancelOnCreate{Rest: r, err: discordtest.RESTError(http.StatusBadGateway, 0)}
	}})
	e.cancelOnCreate().cancel = func() { e.rest.Fail(discordtest.MethodGetEmojis, tooMany("30", "")) }
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
	_, refusal := e.add(t.Context(), discordInput(emojiA, false, "maybe"), "")
	if refusal.Kind != Unavailable {
		t.Errorf("refusal %+v", refusal)
	}
	if until := e.m.pausedUntil(); until.Sub(e.m.now()) < 29*time.Second {
		t.Errorf("paused until %v", until)
	}
}

// TestAddCallerGone: a caller whose context is over before the add runs, or ends while the list
// waits, is answered out of time, never Discord unavailable.
func TestAddCallerGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
	p, refusal, err := e.m.Prepare(t.Context(), actor(), discordInput(emojiA, false, "late"), "")
	if err != nil || refusal.Kind != 0 {
		t.Fatalf("prepare %+v %v", refusal, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, refusal, err = p.Run(ctx)
	if err != nil || refusal.Msg.ID != msgOutOfTime().ID || len(e.methods()) != 0 {
		t.Errorf("run %+v %v, calls %v", refusal, err, e.methods())
	}
	// Gone while the list waits.
	waiting := e.rest.Block(discordtest.MethodGetEmojis)
	p, _, err = e.m.Prepare(t.Context(), actor(), discordInput(emojiA, false, "later"), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	go func() {
		<-waiting
		cancel()
	}()
	_, refusal, err = p.Run(ctx)
	if err != nil || refusal.Msg.ID != msgOutOfTime().ID || !e.m.pausedUntil().IsZero() {
		t.Errorf("run during the list %+v %v", refusal, err)
	}
}

// TestAddCreateTimeout: a create that doesn't answer in 10 s is cut and re-listed.
func TestAddCreateTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.rest.Block(discordtest.MethodCreateEmoji)
		e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
		start := time.Now()
		_, refusal := e.add(t.Context(), discordInput(emojiA, false, "slow"), "")
		if refusal.Msg.ID != msgNotAdded().ID {
			t.Errorf("refusal %+v", refusal)
		}
		if took := time.Since(start); took != createTimeout {
			t.Errorf("took %v, want %v", took, createTimeout)
		}
		if got := e.methods(); !slices.Equal(got, []string{discordtest.MethodGetEmojis, discordtest.MethodCreateEmoji, discordtest.MethodGetEmojis}) {
			t.Errorf("calls %v", got)
		}
		if !e.m.pausedUntil().IsZero() {
			t.Error("a timeout set the backoff")
		}
	})
}

// TestAddSlowSourceCut: the downloads share the 15 s budget: a second rendition after an 8 s
// first one is cut at 15 s, not at its own 10 s.
func TestAddSlowSourceCut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(maxImage + 1), delay: 8 * time.Second})
		e.http.serve(rendition(emojiA, false, 96), served{body: pngImage(100), hold: make(chan struct{})})
		start := time.Now()
		_, refusal, err := e.m.Prepare(t.Context(), actor(), discordInput(emojiA, false, "slow"), "")
		if err != nil || refusal.Kind != Unavailable || refusal.Msg.ID != msgDownloadFailed().ID {
			t.Errorf("refusal %+v %v", refusal, err)
		}
		if took := time.Since(start); took != prepareBudget {
			t.Errorf("took %v, want %v", took, prepareBudget)
		}
		if got := e.http.urls(); len(got) != 2 {
			t.Errorf("downloads %v", got)
		}
		if len(e.methods()) != 0 {
			t.Errorf("calls %v", e.methods())
		}
		if !e.m.admit.TryAcquire(admissions) {
			t.Error("admission slot kept")
		}
	})
}

// TestAddBusy: a fourth add while three hold their admission slots is refused Busy with nothing
// downloaded.
func TestAddBusy(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		hold := make(chan struct{})
		ids := []snowflake.ID{emojiA, emojiA + 1, emojiA + 2, emojiA + 3}
		for _, id := range ids {
			e.http.serve(rendition(id, false, 128), served{body: pngImage(100), hold: hold})
		}
		var wg sync.WaitGroup
		results := make([]Refusal, 3)
		for i := range 3 {
			wg.Go(func() {
				_, results[i] = e.add(t.Context(), discordInput(ids[i], false, "e"+itoa(i)), "")
			})
		}
		synctest.Wait()
		_, refusal, err := e.m.Prepare(t.Context(), actor(), discordInput(ids[3], false, "fourth"), "")
		if err != nil || refusal.Kind != Busy || refusal.Msg.ID != msgBusy().ID {
			t.Errorf("fourth %+v %v", refusal, err)
		}
		if got := e.http.urls(); len(got) != 3 || slices.Contains(got, rendition(ids[3], false, 128)) {
			t.Errorf("downloads %v", got)
		}
		close(hold)
		wg.Wait()
		for i, r := range results {
			if r.Kind != 0 {
				t.Errorf("add %d: %+v", i, r)
			}
		}
	})
}

// TestAddLastSlot: two prepared adds race for the last static slot; the lock makes the second
// see the first's emoji.
func TestAddLastSlot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.SetEmojis(discordtest.GuildID, emojis("s", 49, false, 5000))
	e.http.serve(rendition(emojiA, false, 128), served{body: pngImage(100)})
	e.http.serve(rendition(emojiB, false, 128), served{body: pngImage(100)})
	p1, r1, err1 := e.m.Prepare(t.Context(), actor(), discordInput(emojiA, false, "one"), "")
	p2, r2, err2 := e.m.Prepare(t.Context(), actor(), discordInput(emojiB, false, "two"), "")
	if err := errors.Join(err1, err2); err != nil || r1.Kind != 0 || r2.Kind != 0 {
		t.Fatalf("prepare %+v %+v %v", r1, r2, err)
	}
	refusals := make([]Refusal, 2)
	var wg sync.WaitGroup
	for i, p := range []*Prepared{p1, p2} {
		wg.Go(func() {
			var err error
			_, refusals[i], err = p.Run(t.Context())
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	added := 0
	for _, r := range refusals {
		switch {
		case r.Kind == 0:
			added++
		case r.Msg.ID != msgNoStaticSlots().ID:
			t.Errorf("refusal %+v", r)
		}
	}
	if added != 1 || strings.Count(strings.Join(e.methods(), " "), discordtest.MethodCreateEmoji) != 1 {
		t.Errorf("added %d, calls %v", added, e.methods())
	}
}

// TestAddUpload: an attachment is refused over 256 KiB by its Size before any download; under
// it, downloaded as sent and named as given; the dashboard's bytes are never downloaded.
func TestAddUpload(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	link := "https://cdn.discordapp.com/ephemeral-attachments/1/2/cat.avif"
	e.http.serve(link, served{body: avifImage("avis", "avif"), ctype: "image/png"})
	big := Input{Candidate: Candidate{Kind: KindAttachment}, Upload: Upload{URL: link, Size: maxImage + 1, Filename: "cat.avif"}}
	if _, refusal := e.add(t.Context(), big, "cat"); refusal.Msg.ID != msgTooLarge().ID {
		t.Errorf("big %+v", refusal)
	}
	if got := e.http.urls(); len(got) != 0 {
		t.Errorf("downloaded %v", got)
	}
	in := big
	in.Upload.Size = 100
	res, refusal := e.add(t.Context(), in, "cat")
	if refusal.Kind != 0 || res.Emoji.Name != "cat" {
		t.Fatalf("add %+v %+v", res, refusal)
	}
	c := e.rest.Calls()[1]
	if !strings.HasPrefix(e.rest.EmojiCreates()[0].Image.String(), "data:image/avif;base64,") || !strings.HasSuffix(c.Reason, "upload cat.avif") {
		t.Errorf("create %q %q", e.rest.EmojiCreates()[0].Image.String()[:24], c.Reason)
	}
	if _, refusal := e.add(t.Context(), in, ""); refusal.Msg.ID != msgNameInvalid().ID {
		t.Errorf("no name %+v", refusal)
	}
	dash := Input{Candidate: Candidate{Kind: KindAttachment}, Upload: Upload{Data: jpegImage(100), Filename: "x.jpg"}}
	if _, refusal := e.add(t.Context(), dash, "photo"); refusal.Kind != 0 {
		t.Errorf("dashboard upload %+v", refusal)
	}
	if got := e.http.urls(); len(got) != 1 {
		t.Errorf("downloads %v", got)
	}
}

// TestAddDownloadFailures: a gone image, a refused URL and an unavailable host.
func TestAddDownloadFailures(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, refusal := e.add(t.Context(), discordInput(emojiA, false, "gone"), ""); refusal.Msg.ID != msgNotFound().ID {
		t.Errorf("404 %+v", refusal)
	}
	e.http.serve(rendition(emojiB, false, 128), served{status: http.StatusServiceUnavailable})
	if _, refusal := e.add(t.Context(), discordInput(emojiB, false, "down"), ""); refusal.Kind != Unavailable {
		t.Errorf("503 %+v", refusal)
	}
	evil := Input{Candidate: Candidate{Kind: KindAttachment}, Upload: Upload{URL: "https://evil.test/a.png", Size: 10}}
	if _, refusal := e.add(t.Context(), evil, "evil"); refusal.Kind != Refused {
		t.Errorf("evil %+v", refusal)
	}
	if got := e.http.urls(); slices.Contains(got, "https://evil.test/a.png") {
		t.Errorf("fetched %v", got)
	}
}

// TestHealthSlots: the slots from the last list with its age.
func TestHealthSlots(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if h := e.m.Health(t.Context()); len(h.Groups) != 0 || len(h.Problems) != 0 {
		t.Errorf("before a list %+v", h)
	}
	e.m.setList(append(emojis("s", 37, false, 5000), emojis("a", 12, true, 6000)...), e.m.writeGen())
	h := e.m.Health(t.Context())
	if healthtest.Figure(&h, "Static") != "37/50" || healthtest.Figure(&h, "Animated") != "12/50" {
		t.Errorf("health %+v", h)
	}
}

// TestLogsHoldNoText: a failed download is logged without the file's name, a refused search without what
// was searched for.
func TestLogsHoldNoText(t *testing.T) {
	t.Parallel()
	const marker = "canary"
	e := newEnv(t)
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.m.log, e.m.seven.log = log, log
	link := "https://cdn.discordapp.com/ephemeral-attachments/1/2/" + marker + ".png"
	e.http.serve(link, served{err: &url.Error{Op: "Get", URL: link, Err: errors.New("connection refused")}})
	in := Input{Candidate: Candidate{Kind: KindAttachment}, Upload: Upload{URL: link, Size: 100, Filename: marker + ".png"}}
	if _, refusal := e.add(t.Context(), in, "cat"); refusal.Msg.ID != msgDownloadFailed().ID {
		t.Errorf("add: %+v", refusal)
	}
	e.with7TV().set(func(f *fake7TV) {
		f.search = func(map[string]any) served {
			return served{body: []byte(`{"data":null,"errors":[{"message":"bad query ` + marker + `","extensions":{"code":"BAD_REQUEST","status":400}}]}`)}
		}
	})
	if _, err := e.m.seven.search(t.Context(), marker, "", 1, 10); !errors.Is(err, errSourceFailed) {
		t.Errorf("search: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "connection refused") || !strings.Contains(out, "code=BAD_REQUEST status=400") || strings.Contains(out, marker) {
		t.Errorf("log:\n%s", out)
	}
}
