package updates

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// lost posts a draft whose answer never comes, landed says whether Discord made it.
func (e *env) lost(landed bool) update {
	e.t.Helper()
	f := fate{lost: true}
	if !landed {
		f = fate{err: errLost}
	}
	e.rest.next(discordtest.MethodCreateMessage, f)
	return e.wantStatus(e.post(e.draft(input("Title", alpha))), StatusNotConfirmed)
}

// TestNotReady: while the server isn't there, what staff change is stored, nothing is decided on the empty caches,
// and the job does the rest.
func TestNotReady(t *testing.T) {
	t.Parallel()
	away := func(e *env) { e.client.Caches.RemoveGuild(discordtest.GuildID) }
	t.Run("send again", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := e.lost(true)
		away(e)
		if n := e.calls(func() {
			if _, _, err := e.m.again(t.Context(), u.id); !errors.Is(err, errNotCached) {
				t.Errorf("sent: %v", err)
			}
		}); len(n) != 0 {
			t.Errorf("calls %q", n)
		}
	})
	t.Run("end", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := e.lost(true)
		e.advance(late + time.Second)
		away(e)
		if n := e.calls(func() { e.end(u) }); len(n) != 0 {
			t.Errorf("calls %q", n)
		}
		e.wantStatus(u, StatusRemoving)
		seedCaches(t, e.client)
		e.check()
		e.wantStatus(u, StatusEnded)
		e.wantPosts(news)
	})
	t.Run("edit", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		in := input("Title", alpha)
		in.Publish = false
		u := e.up(in)
		away(e)
		e.advance(time.Second)
		in.Publish = true
		if _, _, err := e.m.rewrite(t.Context(), u.id, otherID, u.updatedAt, &in); !errors.Is(err, errNotCached) {
			t.Errorf("publish turned on: %v", err)
		}
		in.Title, in.Publish = "New", false
		if n := e.calls(func() { u = e.edit(u, in) }); len(n) != 0 {
			t.Errorf("calls %q", n)
		}
		seedCaches(t, e.client)
		e.check()
		e.wantPosts(news, u)
	})
}

// TestLimitNotSent: a call the client's own limiter stops, as the wait is past its time, waits as one Discord
// limits; it isn't one without an answer.
func TestLimitNotSent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.next(discordtest.MethodCrosspostMessage, fate{err: fmt.Errorf("%w: %w", restlimit.ErrNotSent, context.DeadlineExceeded)})
	u := e.post(e.draft(input("Title", alpha)))
	if why := e.m.problem(&u).why; !u.unpublished() || why.ID != "" {
		t.Errorf("published %v, problem %q", u.published(), why.English())
	}
	if wait := e.check(); wait != holdNotSent {
		t.Errorf("waits %s", wait)
	}
	e.advance(holdNotSent)
	e.check()
	if u = e.again(u); !u.published() {
		t.Error("not published")
	}
}

// TestUnreadable: without Read Message History Discord's answer to a look says nothing.
func TestUnreadable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Title", alpha))
	addChannel[discord.GuildNewsChannel](t, e.client, news, discord.ChannelTypeGuildNews, discord.PermissionReadMessageHistory)
	e.restart()
	if n := e.calls(func() { e.check() }); len(n) != 0 {
		t.Errorf("calls %q", n)
	}
	u = e.wantStatus(u, StatusUp)
	if got := e.m.problem(&u).why.English(); got != "Missing: Read Message History." {
		t.Errorf("problem %q", got)
	}
	addChannel[discord.GuildNewsChannel](t, e.client, news, discord.ChannelTypeGuildNews, 0)
	e.advance(retryMissing)
	if n := e.calls(func() { e.check() }); !slices.Equal(n, []string{discordtest.MethodGetMessage}) {
		t.Errorf("calls %q", n)
	}
	if u = e.again(u); e.m.problem(&u).why.ID != "" {
		t.Error("still a problem")
	}
}

// TestEditLost: an edit without an answer may have been made, so one back to what the post said is made too.
func TestEditLost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Title", alpha))
	e.list(repoA, "2.0", alpha)
	e.rest.next(discordtest.MethodUpdateMessage, fate{lost: true})
	e.advance(time.Minute)
	e.check()
	if u = e.again(u); !u.outdated("Updated") {
		t.Error("an edit without an answer counts as made")
	}
	e.list(repoA, "1.4.1", alpha)
	e.advance(time.Minute)
	e.check()
	e.wantPosts(news, u)
}

// TestChannelDeletedDuringPost: a refused post leaves its draft, though the channel's deletion cleared the post first.
func TestChannelDeletedDuringPost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.draft(input("Title", alpha))
	e.advance(time.Second)
	e.rest.next(discordtest.MethodCreateMessage, fate{err: discordtest.ErrUnknownChannel, during: func() {
		deliver(e, discordtest.ChannelDelete(e.client, discordtest.GuildID, news, discord.GuildNewsChannel{}))
	}})
	_, _, err := e.m.put(t.Context(), d.id, d.updatedAt)
	wantRefused(t, err, "Channel deleted.")
	if got := e.wantStatus(d, StatusDraft); !got.updatedAt.Equal(d.updatedAt) || !got.postedAt.IsZero() {
		t.Errorf("times %v, %v", got.updatedAt, got.postedAt)
	}
}

// TestSendAgainDeleted: Discord may answer a second try with the first message, though it was deleted since.
func TestSendAgainDeleted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.set.Set(Settings{Channel: text}) // no publishing, which would tell
	u := e.lost(false)
	e.rest.next(discordtest.MethodCreateMessage, fate{during: func() { e.rest.RemoveMessage(e.posted(text)[0].ID) }})
	got, _, err := e.m.again(t.Context(), u.id)
	must(e, got, err)
	e.wantStatus(u, StatusGone)
}

// TestSendAgainLooksFromThen: a post sent once more without an answer is looked for from then on, however much was
// said in the channel since the first try.
func TestSendAgainLooksFromThen(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.lost(false)
	e.advance(time.Minute)
	for i := range 100 {
		e.rest.SetMessage(discord.Message{ID: e.nextID() + snowflake.ID(i), ChannelID: news, Content: "Hello", Author: discord.User{ID: staffID}})
	}
	e.advance(time.Minute)
	e.rest.next(discordtest.MethodCreateMessage, fate{lost: true})
	got, _, err := e.m.again(t.Context(), u.id)
	must(e, got, err)
	e.wantStatus(u, StatusNotConfirmed)
	e.advance(retryFirst)
	e.check()
	e.wantStatus(u, StatusUp)
}

// overlap runs do while the call it is given to is under way, and fails the test when do ends before it: they
// didn't take turns. It gives what to wait for after the call.
func (e *env) overlap(what string, do func()) (during, wait func()) {
	done := make(chan struct{})
	return func() {
			go func() {
				defer close(done)
				do()
			}()
			select {
			case <-done:
				e.t.Errorf("%s didn't wait for the turn", what)
			case <-time.After(300 * time.Millisecond):
			}
		}, func() {
			<-done
		}
}

// TestTurn: the job waits while a request changes an update, and a request while the job does.
func TestTurn(t *testing.T) {
	t.Parallel()
	t.Run("job", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := e.up(input("Title", alpha))
		other := e.up(input("Other", beta))
		e.list(repoA, "2", alpha, beta)
		during, wait := e.overlap("the job", func() { e.check() })
		e.rest.next(discordtest.MethodUpdateMessage, fate{during: during})
		e.advance(time.Second)
		u = e.edit(u, input("New", alpha))
		wait()
		e.wantPosts(news, u, other)
	})
	t.Run("request", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := e.up(input("Title", alpha))
		e.list(repoA, "2", alpha)
		e.advance(time.Second)
		during, wait := e.overlap("the request", func() { u = e.edit(u, input("New", alpha)) })
		e.rest.next(discordtest.MethodUpdateMessage, fate{during: during})
		e.check()
		wait()
		e.wantPosts(news, u)
	})
}

// TestCutRequest: a request whose client goes away while Discord is asked is done to its end.
func TestCutRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.draft(input("Title", alpha))
	ctx, cut := context.WithCancel(t.Context())
	defer cut()
	e.rest.next(discordtest.MethodCreateMessage, fate{during: cut})
	u, _, err := e.m.put(ctx, d.id, d.updatedAt)
	u = must(e, u, err)
	if !u.published() || !e.published(u.post.message) {
		t.Error("not published")
	}
	e.wantPosts(news, u)
}

// TestStalePost: an update changed since it was read isn't posted.
func TestStalePost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.draft(input("Title", alpha))
	e.advance(time.Second)
	changed := e.edit(d, input("New", alpha))
	stale := func(what string, base time.Time) {
		t.Helper()
		if n := e.calls(func() {
			if _, _, err := e.m.put(t.Context(), d.id, base); !errors.Is(err, errStale) {
				t.Errorf("%s: %v", what, err)
			}
		}); len(n) != 0 {
			t.Errorf("%s: calls %q", what, n)
		}
	}
	stale("a draft", d.updatedAt)
	e.advance(time.Second)
	up := e.post(changed)
	e.gone(up)
	stale("one whose post is gone", changed.updatedAt)
	e.advance(time.Second)
	e.end(up)
	stale("an ended one", up.updatedAt)
}

// TestGoneAsAnswer: Discord's answer to an edit or a publish says that the post is gone, without an event.
func TestGoneAsAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Title", alpha))
	e.rest.RemoveMessage(u.post.message)
	e.advance(time.Second)
	e.wantStatus(e.edit(u, input("New", alpha)), StatusGone)

	e.rest.next(discordtest.MethodCrosspostMessage, fate{err: discordtest.ErrUnknownMessage})
	e.wantStatus(e.post(e.draft(input("Other", alpha))), StatusGone)
}

// TestWake: the job goes on at once after a change, and after deletions that were missed or not stored.
func TestWake(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Title", alpha))
	woken := func(what string, do func()) {
		t.Helper()
		select {
		case <-e.m.wake:
		default:
		}
		do()
		select {
		case <-e.m.wake:
		default:
			t.Errorf("no wake after %s", what)
		}
	}
	e.advance(time.Second)
	woken("a change", func() { u = e.edit(u, input("New", alpha)) })
	woken("a new session", func() { deliver(e, ready()) })
	e.check()
	e.rest.RemoveMessage(u.post.message)
	failed := errors.New("no connection")
	woken("a deletion that wasn't stored", func() {
		if err := e.m.onDeleted(t.Context(), func(context.Context) (int64, error) { return 0, failed }); !errors.Is(err, failed) {
			t.Error(err)
		}
	})
	e.wantStatus(u, StatusUp)
	e.check()
	e.wantStatus(u, StatusGone)
}

// TestSessionDuringCall: a session that starts while a call is under way may have missed a deletion since, so the
// post is looked for again.
func TestSessionDuringCall(t *testing.T) {
	t.Parallel()
	for method, do := range map[string]func(e *env, u update){
		discordtest.MethodGetMessage:       func(e *env, _ update) { deliver(e, ready()); e.check() },
		discordtest.MethodUpdateMessage:    func(e *env, u update) { e.advance(time.Second); e.edit(u, input("New", alpha)) },
		discordtest.MethodCrosspostMessage: func(e *env, _ update) { e.post(e.draft(input("Other", beta))) },
	} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			u := e.up(input("Title", alpha))
			e.rest.next(method, fate{during: func() { deliver(e, ready()) }})
			calls := e.calls(func() { do(e, u) })
			at := slices.Index(calls, method)
			if !slices.Contains(calls[at+1:], discordtest.MethodGetMessage) {
				t.Errorf("not looked for again: %q", calls)
			}
		})
	}
}

// TestWaits: a call without an answer is made again after twice as long each time, up to the longest wait.
func TestWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Title", alpha))
	e.advance(time.Second)
	e.rest.next(discordtest.MethodUpdateMessage, fate{err: down()})
	u = e.edit(u, input("New", alpha))
	for _, want := range []time.Duration{10, 20, 40, 80, 160, 320, 600, 600} {
		want *= time.Second
		if got := e.m.problem(&u).again.Sub(e.m.now()); got != want {
			t.Errorf("waits %s, want %s", got, want)
		}
		e.advance(want - time.Second)
		if n := e.calls(func() { e.check() }); len(n) != 0 {
			t.Errorf("early after %s: %q", want, n)
		}
		e.advance(time.Second)
		e.rest.next(discordtest.MethodUpdateMessage, fate{err: down()})
		e.check()
	}
}

// TestRenamed: an extension's new name reaches the post as a new version does, and one too long for it with an edit.
func TestRenamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Title", alpha))
	rename := func(name string) {
		t.Helper()
		if _, err := e.pool.Exec(t.Context(), `UPDATE extindex_packages SET name = $1 WHERE pkg = $2`, name, alpha); err != nil {
			t.Fatal(err)
		}
	}
	shows := func(u update, want string) {
		t.Helper()
		now := e.wantStatus(u, StatusUp)
		if !strings.HasSuffix(now.post.sent, "· "+want+" 1.4.1") {
			t.Errorf("post %q, want %q", now.post.sent, want)
		}
		if !now.updatedAt.Equal(u.updatedAt) {
			t.Error("the update changed")
		}
	}
	rename("Omega")
	e.advance(time.Minute)
	if got, changed, err := e.m.rewrite(t.Context(), u.id, otherID, u.updatedAt, new(input("Title", alpha))); err != nil || changed {
		t.Errorf("the same text is a change: %+v, %v", got, err)
	}
	e.check()
	shows(u, "Omega")
	rename("Sigma")
	u = e.edit(u, input("New", alpha))
	shows(u, "Sigma")

	in := input("Full", alpha)
	f, _, err := e.m.clean(t.Context(), &in, nil)
	must(e, f, err)
	in.Text += strings.Repeat("x", MaxPost-f.room())
	full := e.up(in)
	rename("Sigma Two")
	e.advance(time.Minute)
	e.check()
	shows(full, "Sigma")
	shows(u, "Sigma Two")

	// Nor does it stand in the way of an edit, on the page or here.
	if got := ask[Update](e, "", http.MethodGet, PathUpdate, full.id.String(), "", nil).Extensions[0]; got.Name != "Sigma" || got.Room != roomOf("Sigma") {
		t.Errorf("the page has %+v", got)
	}
	in.Short = "Another short answer."
	full = e.edit(full, in)
	shows(full, "Sigma")
	in.Text = "Short."
	e.advance(time.Second)
	shows(e.edit(full, in), "Sigma Two")
}

// TestPublished: a published post stays so, whatever an edit says; one is published in the channel it is in.
func TestPublished(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Title", alpha))
	in := input("Title", alpha)
	in.Publish = false
	e.advance(time.Second)
	if got, changed, err := e.m.rewrite(t.Context(), u.id, otherID, u.updatedAt, &in); err != nil || changed || !got.publish {
		t.Errorf("changed %v, publish %v, %v", changed, got.publish, err)
	}
	e.set.Set(Settings{Channel: text})
	get := func(u update) Update { return ask[Update](e, "", http.MethodGet, PathUpdate, u.id.String(), "", nil) }
	if got := get(u); !got.News || !got.Published {
		t.Errorf("news %v, published %v", got.News, got.Published)
	}
	if got := get(e.up(input("Other", alpha))); got.News || got.Published {
		t.Errorf("in a text channel: news %v, published %v", got.News, got.Published)
	}
}
