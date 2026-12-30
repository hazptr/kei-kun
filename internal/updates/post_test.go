package updates

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/ownpost"
)

// TestPost: a draft is posted in the settings' channel, pings nobody, says what it is about with the versions
// known, and is published where that can be.
func TestPost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	in := input("Search is down", alpha, beta)
	in.Text = "Search is broken @everyone.\n"
	u := e.up(in)
	date := fmt.Sprintf("<t:%d:D>", e.clk.Now().Unix())
	got := e.rest.Created()
	if want := "## Search is down\nSearch is broken @everyone.\n-# Updated " + date + " · Alpha 1.4.1 · Beta 1.4.1"; got[0].Message.Content != want {
		t.Errorf("post %q, want %q", got[0].Message.Content, want)
	}
	if m := got[0].Message; m.AllowedMentions == nil || len(m.AllowedMentions.Parse) != 0 || m.Nonce == "" || !m.EnforceNonce {
		t.Errorf("message %+v", m)
	}
	if !e.published(u.post.message) || u.unpublished() {
		t.Error("not published")
	}
	if n := e.calls(func() { e.check() }); len(n) != 0 {
		t.Errorf("nothing was left to do, but %q", n)
	}

	// Pressed twice.
	if again, posted, err := e.m.put(t.Context(), u.id, time.Time{}); err != nil || posted || again.post.message != u.post.message {
		t.Errorf("posted again: %v, %v", posted, err)
	}

	// Without a version all repositories agree on, none is shown; a text channel can't be published.
	e.set.Set(Settings{Channel: text})
	e.list(repoB, "1.4.2", gamma)
	u = e.up(input("Other", gamma))
	if want := "## Other\nSearch is broken.\n-# Updated " + fmt.Sprintf("<t:%d:D>", e.clk.Now().Unix()); u.post.sent != want {
		t.Errorf("post %q, want %q", u.post.sent, want)
	}
	if e.published(u.post.message) || u.unpublished() {
		t.Error("a text channel's post waits to be published")
	}
	if n := len(e.posted(news)); n != 1 {
		t.Errorf("%d posts in the first channel", n)
	}
}

// TestCrash: the bot crashes before or after each call to Discord. After the start the job finishes what was
// begun, and there are never two posts; one that didn't go out waits for staff.
func TestCrash(t *testing.T) {
	t.Parallel()
	post := func(e *env, u update) { _, _, _ = e.m.put(e.t.Context(), u.id, u.updatedAt) }
	edit := func(e *env, u update) {
		in := input("New title", beta)
		_, _, _ = e.m.rewrite(e.t.Context(), u.id, otherID, u.updatedAt, &in)
	}
	end := func(e *env, u update) { _, _, _ = e.m.finish(e.t.Context(), u.id, otherID, time.Time{}) }
	for _, tt := range []struct {
		name   string
		isUp   bool
		do     func(e *env, u update)
		method string
		want   Status
		title  string
	}{
		{"post", false, post, discordtest.MethodCreateMessage, StatusUp, "Title"},
		{"publish", false, post, discordtest.MethodCrosspostMessage, StatusUp, "Title"},
		{"edit", true, edit, discordtest.MethodUpdateMessage, StatusUp, "New title"},
		{"end", true, end, discordtest.MethodDeleteMessage, StatusEnded, "Title"},
	} {
		for _, before := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, before the call %v", tt.name, before), func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				u := e.draft(input("Title", alpha))
				if tt.isUp {
					u = e.post(u)
				}
				e.advance(time.Minute)
				e.rest.next(tt.method, fate{crashBefore: before, crashAfter: !before})
				e.crash(func() { tt.do(e, u) })
				e.advance(time.Minute)
				e.check()
				if tt.name == "post" && before {
					e.wantStatus(u, StatusNotConfirmed)
					if n := len(e.posted(news)); n != 0 {
						t.Fatalf("%d posts, sent by the job", n)
					}
					if _, _, err := e.m.again(t.Context(), u.id); err != nil {
						t.Fatal(err)
					}
				}
				u = e.wantStatus(u, tt.want)
				if u.title != tt.title {
					t.Errorf("title %q", u.title)
				}
				if tt.want == StatusEnded {
					e.wantPosts(news)
					return
				}
				e.wantPosts(news, u)
				if !e.published(u.post.message) || u.unpublished() {
					t.Error("not published")
				}
				if n := e.calls(func() { e.check() }); len(n) != 0 {
					t.Errorf("done, but %q", n)
				}
			})
		}
	}
}

// TestCrashThenEdit: an edit whose call was made, or not, before a crash, then changed back before the job ran:
// the post says what the row does in the end.
func TestCrashThenEdit(t *testing.T) {
	t.Parallel()
	for _, before := range []bool{true, false} {
		t.Run(fmt.Sprintf("before the call %v", before), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			first := input("Title", alpha)
			u := e.up(first)
			e.rest.next(discordtest.MethodUpdateMessage, fate{crashBefore: before, crashAfter: !before})
			second := input("Wrong", alpha)
			e.crash(func() { _, _, _ = e.m.rewrite(t.Context(), u.id, otherID, u.updatedAt, &second) })
			e.advance(time.Second)
			u = e.edit(e.again(u), first)
			e.wantPosts(news, u)
			e.check()
			e.wantPosts(news, u)
		})
	}
}

// TestRefused: a post Discord refuses leaves the update as it was, with its text and times.
func TestRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.draft(input("Title", alpha))
	e.advance(time.Minute)
	refuse := func(u update, err error, want string) {
		t.Helper()
		e.rest.next(discordtest.MethodCreateMessage, fate{err: err})
		_, _, got := e.m.put(t.Context(), u.id, u.updatedAt)
		wantRefused(t, got, want)
	}
	refuse(d, discordtest.ErrInvalidForm, "Discord: "+ownpost.Reason(discordtest.ErrInvalidForm))
	refuse(d, forbidden(), "Discord: Forbidden")
	refuse(d, discordtest.ErrUnknownChannel, "Channel deleted.")
	got := e.wantStatus(d, StatusDraft)
	if !got.updatedAt.Equal(d.updatedAt) || !got.postedAt.IsZero() || got.text != d.text {
		t.Errorf("%+v, want %+v", got, d)
	}

	// One that has ended, and one whose post is gone.
	u := e.end(e.post(d))
	e.advance(time.Minute)
	refuse(u, discordtest.ErrInvalidForm, "Discord: "+ownpost.Reason(discordtest.ErrInvalidForm))
	if got := e.wantStatus(u, StatusEnded); !got.updatedAt.Equal(u.updatedAt) || !got.postedAt.Equal(u.postedAt) {
		t.Errorf("times %v, %v; want %v, %v", got.updatedAt, got.postedAt, u.updatedAt, u.postedAt)
	}
	u = e.post(u)
	e.gone(u)
	refuse(e.again(u), discordtest.ErrInvalidForm, "Discord: "+ownpost.Reason(discordtest.ErrInvalidForm))
	e.wantStatus(u, StatusGone)

	for _, tt := range []struct {
		set  Settings
		want string
	}{
		{Settings{}, "No channel set."},
		{Settings{Channel: unknown}, "Channel deleted."},
		{Settings{Channel: mute}, "Missing: Send Messages."},
		{Settings{Channel: blind}, "Missing: Read Message History."},
	} {
		e.set.Set(tt.set)
		_, _, err := e.m.put(t.Context(), u.id, u.updatedAt)
		wantRefused(t, err, tt.want)
	}
}

// gone deletes u's post in Discord and tells the bot.
func (e *env) gone(u update) {
	e.t.Helper()
	e.rest.RemoveMessage(u.post.message)
	deliver(e, discordtest.GuildMessageDelete(e.client, discordtest.GuildID, u.post.channel, u.post.message))
}

// TestPostAgain: ended and posted again at once, there is a new message: Discord must not take it for the first.
// While the old one isn't deleted it is refused.
func TestPostAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	first := e.up(input("Title", alpha))
	second := e.post(e.end(first))
	e.wantPosts(news, second)
	if second.post.message == first.post.message || second.post.message == 0 {
		t.Errorf("message %d, the first %d", second.post.message, first.post.message)
	}

	e.rest.next(discordtest.MethodDeleteMessage, fate{err: down()})
	u := e.end(second)
	e.wantStatus(u, StatusRemoving)
	if _, _, err := e.m.put(t.Context(), u.id, u.updatedAt); !errors.Is(err, errRemoving) {
		t.Errorf("post while removing: %v", err)
	}
	if got := e.m.problem(&u).why.English(); got != "No answer from Discord." {
		t.Errorf("problem %q", got)
	}
	e.advance(retryFirst)
	e.check()
	e.wantStatus(u, StatusEnded)
	e.wantPosts(news)
	if got, ended, err := e.m.finish(t.Context(), u.id, staffID, time.Time{}); err != nil || ended || got.endedBy != otherID {
		t.Errorf("ended twice: %v, %v", ended, err)
	}
}

// TestNotConfirmed: a post without an answer is found by the job when it is there; when it isn't, staff send it
// again, and an end looks for it first.
func TestNotConfirmed(t *testing.T) {
	t.Parallel()
	lost := func(e *env, landed bool) update {
		f := fate{lost: true}
		if !landed {
			f = fate{err: errLost}
		}
		e.rest.next(discordtest.MethodCreateMessage, f)
		return e.wantStatus(e.post(e.draft(input("Title", alpha))), StatusNotConfirmed)
	}
	t.Run("found", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := lost(e, true)
		if n := e.calls(func() { e.check() }); len(n) != 0 {
			t.Errorf("looked at once: %q", n)
		}
		e.advance(retryFirst)
		e.check()
		e.wantPosts(news, u)
		if !e.published(e.again(u).post.message) {
			t.Error("not published")
		}
	})
	t.Run("another update's post says the same", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		lost(e, false)
		u := e.post(e.draft(input("Title", alpha)))
		e.advance(retryFirst)
		e.check()
		if got := e.posted(news); len(got) != 1 || got[0].ID != u.post.message {
			t.Errorf("posts %q", contents(got))
		}
	})
	t.Run("sent again", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := lost(e, false)
		// A change before it is there goes out as an edit: what was sent first may still arrive.
		e.advance(time.Second)
		u = e.edit(u, input("New", alpha))
		e.wantStatus(u, StatusNotConfirmed)
		e.advance(time.Minute)
		got, sent, err := e.m.again(t.Context(), u.id)
		must(e, got, err)
		if !sent {
			t.Error("not sent")
		}
		e.wantPosts(news, u)
		if created := e.rest.Created(); len(created) != 1 || !strings.HasPrefix(created[0].Message.Content, "## Title") {
			t.Errorf("created %+v", created)
		}
		if got, sent, err := e.m.again(t.Context(), u.id); err != nil || sent || got.status() != StatusUp {
			t.Errorf("again: %v, %v", sent, err)
		}
	})
	t.Run("sent again, there after all", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := lost(e, true)
		if _, _, err := e.m.again(t.Context(), u.id); err != nil {
			t.Fatal(err)
		}
		e.wantPosts(news, u)
	})
	t.Run("sent again, refused", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := lost(e, false)
		e.rest.next(discordtest.MethodGetMessages, fate{err: discordtest.RESTError(http.StatusTooManyRequests, 0)})
		_, _, err := e.m.again(t.Context(), u.id)
		wantRefused(t, err, "No answer from Discord.")
		e.wantStatus(u, StatusNotConfirmed)
		e.rest.next(discordtest.MethodCreateMessage, fate{err: discordtest.ErrInvalidForm})
		_, _, err = e.m.again(t.Context(), u.id)
		wantRefused(t, err, "Discord: "+ownpost.Reason(discordtest.ErrInvalidForm))
		if got := e.m.problem(&u); got.why.English() != "Discord: "+ownpost.Reason(discordtest.ErrInvalidForm) || !got.again.IsZero() {
			t.Errorf("problem %+v", got)
		}
		// The first one arrives after all: the job finds it, and there is no second.
		e.wantStatus(u, StatusNotConfirmed)
		e.rest.SetMessage(discord.Message{
			ID: e.nextID(), ChannelID: news, Content: e.again(u).post.sent, Author: discord.User{ID: discordtest.SelfID, Bot: true},
		})
		e.advance(retryFirst)
		e.check()
		e.wantPosts(news, u)
		if u = e.again(u); e.m.problem(&u).why.ID != "" {
			t.Error("the refusal is still a problem")
		}
	})
	t.Run("ended, there", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := e.end(lost(e, true))
		e.wantStatus(u, StatusEnded)
		e.wantPosts(news)
	})
	t.Run("ended, not there", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := e.end(lost(e, false))
		e.wantStatus(u, StatusRemoving) // it may be late
		e.advance(late + time.Second)
		e.check()
		e.wantStatus(u, StatusEnded)
	})
	t.Run("ended, late", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := e.end(lost(e, false))
		e.advance(20 * time.Second)
		e.rest.SetMessage(discord.Message{
			ID: e.nextID(), ChannelID: news, Content: e.again(u).post.sent, Author: discord.User{ID: discordtest.SelfID, Bot: true},
		})
		e.check()
		e.wantStatus(u, StatusEnded)
		e.wantPosts(news)
	})
	t.Run("can't be looked for", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		u := lost(e, true)
		addChannel[discord.GuildNewsChannel](t, e.client, news, discord.ChannelTypeGuildNews, discord.PermissionReadMessageHistory)
		_, _, err := e.m.again(t.Context(), u.id)
		wantRefused(t, err, "Missing: Read Message History.")
		if n := len(e.posted(news)); n != 1 {
			t.Errorf("%d posts", n)
		}
	})
}

// TestVersions: the last line follows the version all repositories list, without changing the update.
func TestVersions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.list(repoB, "1.4.1", alpha)
	u := e.up(input("Title", alpha))
	shows := func(what, want string) {
		t.Helper()
		e.advance(time.Minute)
		e.check()
		now := e.wantStatus(u, StatusUp)
		if !strings.HasSuffix(now.post.sent, "· Alpha "+want) {
			t.Errorf("%s: post %q, want version %s", what, now.post.sent, want)
		}
		if !now.updatedAt.Equal(u.updatedAt) || !now.date().Equal(u.date()) {
			t.Errorf("%s: the update changed", what)
		}
		e.wantPosts(news, u)
	}
	e.list(repoA, "1.4.2", alpha)
	shows("one repository is ahead", "1.4.1")
	e.list(repoB, "1.4.2", alpha)
	shows("they agree", "1.4.2")
	e.list(repoB, "1.4.3", alpha)
	e.advance(time.Second)
	u = e.edit(e.again(u), input("Edited", alpha))
	shows("edited while they differ", "1.4.2")

	// An editor who opened the page before a new version saves without a conflict, over the version.
	e.list(repoA, "1.4.3", alpha)
	in := input("While the version changes", alpha)
	e.rest.next(discordtest.MethodUpdateMessage, fate{during: func() { e.m.wake.Signal() }})
	done := make(chan error, 1)
	go func() {
		_, err := e.m.check(context.WithoutCancel(t.Context()))
		done <- err
	}()
	u = e.edit(u, in)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	shows("with an edit at the same time", "1.4.3")
}

// TestRebuild: every extension gets a new version while 50 updates are up. Each post is edited once, and the
// posts Discord holds back later, by when it says.
func TestRebuild(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pkgs := make([]string, 1800)
	for i := range pkgs {
		pkgs[i] = fmt.Sprintf("app.example.en.ext%d", i)
	}
	e.list(repoA, "1.0", pkgs...)
	us := make([]update, MaxUp)
	for i := range us {
		us[i] = e.up(input(fmt.Sprintf("Title %d", i), pkgs[i*3:i*3+3]...))
	}
	e.list(repoA, "1.1", pkgs...)
	e.advance(2 * time.Hour)
	for range 5 {
		e.rest.next(discordtest.MethodUpdateMessage, fate{})
	}
	e.rest.next(discordtest.MethodUpdateMessage, fate{err: discordtest.ErrEditLimit()})
	calls := e.calls(func() {
		if wait := e.check(); wait > 3*time.Second {
			t.Errorf("waits %s", wait)
		}
	})
	if len(calls) != 5 {
		t.Fatalf("%d calls before the limit: %q", len(calls), calls)
	}
	e.advance(3 * time.Second)
	if calls := e.calls(func() { e.check() }); len(calls) != MaxUp-5 {
		t.Errorf("%d calls after it", len(calls))
	}
	e.wantPosts(news, us...)
}

// TestPublish: a limit is waited out as long as Discord says, and holds no edit up; a post that is published
// already counts.
func TestPublish(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	limited := discordtest.RESTError(http.StatusTooManyRequests, 0)
	if re, ok := errors.AsType[*rest.Error](limited); ok {
		re.Response.Header = http.Header{"Retry-After": {"3000"}}
	}
	e.rest.next(discordtest.MethodCrosspostMessage, fate{err: limited})
	u := e.up(input("Title", alpha))
	if !u.unpublished() || e.m.problem(&u).why.ID != "" {
		t.Errorf("published, or a problem: %+v", u.post)
	}
	other := e.up(input("Other", alpha)) // the limit is the channel's
	if !other.unpublished() {
		t.Error("the other one was published")
	}
	u = e.edit(u, input("New", alpha))
	e.wantPosts(news, u, other)
	if n := e.calls(func() { e.check() }); len(n) != 0 {
		t.Errorf("asked again: %q", n)
	}
	e.advance(3000 * time.Second)
	e.check()
	for _, u := range []update{u, other} {
		if u = e.again(u); u.unpublished() || !e.published(u.post.message) {
			t.Errorf("%q not published", u.title)
		}
	}

	// Published by a member, or by a call whose answer was lost.
	e.rest.next(discordtest.MethodCrosspostMessage, fate{lost: true})
	u = e.up(input("Third", alpha))
	if !u.unpublished() {
		t.Error("published without an answer")
	}
	e.advance(retryFirst)
	e.check()
	if u = e.again(u); u.unpublished() {
		t.Error("already published isn't published")
	}

	// Refused: told, and asked again later.
	e.rest.next(discordtest.MethodCrosspostMessage, fate{err: forbidden()})
	u = e.up(input("Fourth", alpha))
	if got := e.m.problem(&u).why.English(); got != "Discord: Forbidden" {
		t.Errorf("problem %q", got)
	}
	in := input("Fourth", alpha)
	in.Publish = false
	e.advance(time.Second)
	if u = e.edit(u, in); u.unpublished() || e.published(u.post.message) {
		t.Error("published, though that is off")
	}
	e.advance(time.Second)
	if u = e.edit(u, input("Fourth", alpha)); u.unpublished() || !e.published(u.post.message) {
		t.Error("not published once it is on again")
	}
}

// TestEditRefused: an edit Discord holds back keeps the change, and is made when Discord says; one it refuses
// is told.
func TestEditRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Title", alpha))
	e.advance(2 * time.Hour)
	e.rest.next(discordtest.MethodUpdateMessage, fate{err: discordtest.ErrEditLimit()})
	u = e.edit(u, input("New", alpha))
	if !u.outdated("Updated") || u.title != "New" {
		t.Errorf("%+v", u)
	}
	if wait := e.check(); wait != 3*time.Second {
		t.Errorf("waits %s", wait)
	}
	e.advance(3 * time.Second)
	e.check()
	e.wantPosts(news, u)

	addChannel[discord.GuildNewsChannel](t, e.client, news, discord.ChannelTypeGuildNews, discord.PermissionViewChannel)
	e.rest.next(discordtest.MethodUpdateMessage, fate{err: forbidden()})
	u = e.edit(u, input("Newer", alpha))
	if got := e.m.problem(&u).why.English(); got != "Missing: View Channels." {
		t.Errorf("problem %q", got)
	}
	e.advance(retryMissing)
	e.check()
	e.wantPosts(news, u)
}

// TestGone: a post deleted in Discord, by an event or while the bot was away; what isn't a clear answer doesn't
// count.
func TestGone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	us := make([]update, 4)
	for i := range us {
		us[i] = e.up(input(fmt.Sprintf("Title %d", i), alpha))
	}
	e.gone(us[0])
	e.wantStatus(us[0], StatusGone)
	e.rest.RemoveMessage(us[1].post.message)
	deliver(e, discordtest.BulkDelete(e.client, discordtest.GuildID, news, us[1].post.message, 7))
	e.wantStatus(us[1], StatusGone)
	e.wantStatus(us[2], StatusUp)

	// Away: no answer and missing permissions say nothing, then it is looked for again.
	e.rest.RemoveMessage(us[2].post.message)
	e.restart()
	e.rest.next(discordtest.MethodGetMessage, fate{err: down()})
	e.rest.next(discordtest.MethodGetMessage, fate{err: forbidden()})
	e.check()
	e.wantStatus(us[2], StatusUp)
	e.wantStatus(us[3], StatusUp)
	e.advance(retryMissing)
	e.check()
	e.wantStatus(us[2], StatusGone)
	e.wantStatus(us[3], StatusUp)
	if n := e.calls(func() { e.advance(time.Minute); e.check() }); len(n) != 0 {
		t.Errorf("looked again: %q", n)
	}

	// Posted again, then its channel is deleted.
	u := e.post(e.again(us[0]))
	e.wantPosts(news, u, us[3])
	deliver(e, discordtest.ChannelDelete(e.client, discordtest.GuildID, news, discord.GuildNewsChannel{}))
	e.wantStatus(u, StatusGone)
	e.wantStatus(us[3], StatusGone)
	e.end(u)
	e.wantStatus(u, StatusEnded)
}

// TestDeletedWhilePosted: a post deleted before the bot knows its ID isn't up.
func TestDeletedWhilePosted(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.next(discordtest.MethodCreateMessage, fate{during: func() {
		id := e.posted(news)[0].ID
		e.rest.RemoveMessage(id)
		deliver(e, discordtest.GuildMessageDelete(e.client, discordtest.GuildID, news, id))
	}})
	in := input("Title")
	in.Publish = false
	e.wantStatus(e.post(e.draft(in)), StatusGone)
}

// TestTurns: staff, the job and deletions at once leave each post as its row says.
func TestTurns(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	us := make([]update, 3)
	for i := range us {
		us[i] = e.up(input(fmt.Sprintf("Title %d", i), alpha))
	}
	ctx, stop := context.WithCancel(t.Context())
	job := make(chan error, 1)
	go func() { job <- e.m.Jobs()[0].Run(ctx) }()
	done := make(chan struct{})
	for i := range us {
		go func() {
			defer func() { done <- struct{}{} }()
			u := us[i]
			for n := range 5 {
				in := input(fmt.Sprintf("Title %d.%d", i, n), alpha)
				e.clk.Advance(time.Second)
				got, _, err := e.m.rewrite(t.Context(), u.id, staffID, u.updatedAt, &in)
				if err != nil {
					t.Error(err)
					return
				}
				u = got
			}
		}()
	}
	go func() {
		defer func() { done <- struct{}{} }()
		for n := range 3 {
			e.list(repoA, fmt.Sprintf("2.%d", n), alpha)
			e.m.wake.Signal()
		}
	}()
	for range len(us) + 1 {
		<-done
	}
	stop()
	if err := <-job; err != nil {
		t.Fatal(err)
	}
	e.advance(time.Minute)
	e.check()
	e.wantPosts(news, us...)
	for i, u := range us {
		if got := e.again(u); got.title != fmt.Sprintf("Title %d.4", i) || !strings.HasSuffix(got.post.sent, "Alpha 2.2") {
			t.Errorf("post %q", got.post.sent)
		}
	}
}

// TestOff: nothing is done in Discord; drafts can be written, changed and discarded.
func TestOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(input("Up", alpha))
	e.restart()
	e.m.EnterOff(t.Context())
	calls := e.calls(func() {
		d := e.draft(input("Draft", alpha))
		e.advance(time.Second)
		d = e.edit(d, input("Draft 2", alpha))
		in := input("New", alpha)
		for name, err := range map[string]error{
			"post": errOf(e.m.put(t.Context(), d.id, d.updatedAt)), "send": errOf(e.m.again(t.Context(), u.id)),
			"end": errOf(e.m.finish(t.Context(), u.id, staffID, time.Time{})), "edit": errOf(e.m.rewrite(t.Context(), u.id, staffID, u.updatedAt, &in)),
		} {
			if !errors.Is(err, errOff) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if _, err := e.m.drop(t.Context(), d.id, time.Time{}); err != nil {
			t.Error(err)
		}
	})
	if len(calls) != 0 {
		t.Errorf("calls %q", calls)
	}
	e.wantPosts(news, u)
}

func errOf(_ update, _ bool, err error) error { return err }

// TestNonces: each post has its own nonce, and sending an unconfirmed one again keeps it.
func TestNonces(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.next(discordtest.MethodCreateMessage, fate{lost: true})
	e.rest.next(discordtest.MethodGetMessages, fate{during: func() {}})
	u := e.post(e.draft(input("Title")))
	attempt := u.post.attempt
	first := e.posted(news)[0]
	e.rest.RemoveMessage(first.ID) // the look doesn't find it
	if _, _, err := e.m.again(t.Context(), u.id); err != nil {
		t.Fatal(err)
	}
	created := e.rest.Created()
	if len(created) != 2 || created[0].Message.Nonce != created[1].Message.Nonce || created[0].Message.Nonce != ownpost.Nonce(attempt) {
		t.Errorf("nonces %q, %q", created[0].Message.Nonce, created[1].Message.Nonce)
	}
	if attempt == uuid.Nil() || attempt == u.id {
		t.Errorf("attempt %s", attempt)
	}
}
