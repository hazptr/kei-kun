package updates

import (
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// typedInput is input for the typed name title, with short as the short answer.
func typedInput(title, short string) Input {
	in := input(title)
	in.Names, in.Short = []string{title}, short
	return in
}

// told is the short answer of what is told about name; "" for nothing.
func (e *env) told(name string) string {
	e.t.Helper()
	named := e.status.Current().Find(extissues.NewSnapshot(extissues.NewCatalog(nil, nil), true), name)
	if len(named) == 0 {
		return ""
	}
	return named[0].Update.Short
}

func (e *env) wantTold(what, name, want string) {
	e.t.Helper()
	if got := e.told(name); got != want {
		e.t.Errorf("%s: told %q, want %q", what, got, want)
	}
}

// TestTell: hints are told of an update from the moment its post is confirmed until it ends, is gone or the bot
// stops, as it says at the time, without waiting for the job.
func TestTell(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.draft(typedInput("Old Toons", "Moved."))
	e.wantTold("a draft", "Old Toons", "")
	e.advance(time.Second)
	u := e.post(d)
	want := extstatus.Update{
		ID: u.id.String(), Names: []extstatus.Name{{Name: "Old Toons"}}, Short: "Moved.",
		URL: discord.MessageURL(discordtest.GuildID, news, u.post.message), Channel: news, At: e.clk.Now(),
	}
	if got, ok := e.status.Current().Get(want.ID); !ok || fmt.Sprint(*got) != fmt.Sprint(want) {
		t.Errorf("posted: %+v, want %+v", got, want)
	}
	e.advance(time.Second)
	u = e.edit(u, typedInput("Old Toons", "Back soon."))
	e.wantTold("edited", "Old Toons", "Back soon.")
	if got, _ := e.status.Current().Get(want.ID); !got.At.Equal(e.clk.Now()) {
		t.Errorf("edited: of %v", got.At)
	}

	e.restart()
	e.wantTold("before the job runs", "Old Toons", "")
	e.check()
	e.wantTold("after a restart", "Old Toons", "Back soon.")

	e.rest.next(discordtest.MethodDeleteMessage, fate{during: func() { e.wantTold("while its post is deleted", "Old Toons", "") }})
	u = e.end(u)
	e.wantTold("ended", "Old Toons", "")
	u = e.post(u)
	e.wantTold("posted again", "Old Toons", "Back soon.")
	e.gone(u)
	e.wantTold("gone", "Old Toons", "")
	u = e.post(e.again(u))
	e.rest.RemoveMessage(u.post.message)
	e.m.missed()
	e.check()
	e.wantTold("found to be gone", "Old Toons", "")
}

// TestTellNotConfirmed: a post without an answer is told of once it is found.
func TestTellNotConfirmed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.next(discordtest.MethodCreateMessage, fate{lost: true})
	e.post(e.draft(typedInput("Old Toons", "Moved.")))
	e.wantTold("not confirmed", "Old Toons", "")
	e.advance(retryFirst)
	e.check()
	e.wantTold("found", "Old Toons", "Moved.")
}

// TestTellUnread: when the updates can't be read none is told of, as one may have ended, until they can.
func TestTellUnread(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.up(typedInput("Old Toons", "Moved."))
	rename := func(from, to string) {
		t.Helper()
		if _, err := e.pool.Exec(t.Context(), "ALTER TABLE "+from+" RENAME TO "+to); err != nil {
			t.Fatal(err)
		}
	}
	rename("status_updates", "elsewhere")
	if _, err := e.m.check(t.Context()); err == nil {
		t.Error("read")
	}
	e.wantTold("unread", "Old Toons", "")
	rename("elsewhere", "status_updates")
	e.check()
	e.wantTold("read again", "Old Toons", "Moved.")
}

// TestTellOff: off, nothing is told of, though posts stay up.
func TestTellOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.up(typedInput("Old Toons", "Moved."))
	e.restart()
	e.m.EnterOff(t.Context())
	e.check()
	e.wantTold("off", "Old Toons", "")
}

// TestTellTurns: edits, an end and the job at once leave what is stored as what is told.
func TestTellTurns(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	us := make([]update, 3)
	for i := range us {
		us[i] = e.up(typedInput(fmt.Sprintf("Old Toons %d", i), "Moved."))
	}
	done := make(chan error)
	go func() {
		var err error
		for range 10 {
			_, checked := e.m.check(t.Context())
			err = errors.Join(err, checked)
		}
		done <- err
	}()
	for i := range us {
		go func() {
			u, err := us[i], error(nil)
			for n := range 3 {
				in := typedInput(u.title, fmt.Sprintf("Answer %d", n))
				e.clk.Advance(time.Second)
				if u, _, err = e.m.rewrite(t.Context(), u.id, staffID, u.updatedAt, &in); err != nil {
					break
				}
			}
			if err == nil && i == 0 {
				_, _, err = e.m.finish(t.Context(), u.id, staffID, time.Time{})
			}
			done <- err
		}()
	}
	for range len(us) + 1 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	got := []string{e.told("Old Toons 0"), e.told("Old Toons 1"), e.told("Old Toons 2")}
	if want := []string{"", "Answer 2", "Answer 2"}; !slices.Equal(got, want) {
		t.Errorf("told %q, want %q", got, want)
	}
}

// slowStatus has what is published first arrive after what is published within a moment of it.
type slowStatus struct {
	*extstatus.Service
	slowed atomic.Bool
	later  func()
}

func (s *slowStatus) Publish(snap *extstatus.Snapshot) {
	if s.slowed.CompareAndSwap(false, true) {
		done := make(chan struct{})
		go func() { defer close(done); s.later() }()
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
		}
	}
	s.Service.Publish(snap)
}

// TestTellInTurn: what was read before an update ended isn't published after what was read then.
func TestTellInTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.up(typedInput("Old Toons", "Moved."))
	told := make(chan struct{})
	e.m.status = &slowStatus{Service: e.status, later: func() {
		defer close(told)
		if err := end(t.Context(), e.pool, u.id, staffID, e.clk.Now()); err != nil {
			t.Error(err)
		}
		e.m.tell(t.Context())
	}}
	e.m.tell(t.Context())
	<-told
	e.wantTold("ended meanwhile", "Old Toons", "")
}

// TestHintsProblem: health says that support hints aren't given only while there is an update to tell of.
func TestHintsProblem(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	check := func(what string, want bool) {
		t.Helper()
		got := ""
		for _, p := range e.m.Health(t.Context()).Problems {
			got += healthtest.Value(p.Subject) + ": " + p.Text.English() + "\n"
		}
		if has := got == "Issue hints: Not answering\n"; has != want || !has && got != "" {
			t.Errorf("%s: %q", what, got)
		}
	}
	e.hints = false
	e.up(input("About nothing"))
	check("no name", false)
	e.draft(typedInput("Draft", "Moved."))
	check("a draft", false)
	u := e.up(typedInput("Old Toons", "Moved."))
	check("up", true)
	e.hints = true
	check("answering", false)
	e.hints = false
	e.end(u)
	check("ended", false)
}
