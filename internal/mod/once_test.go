package mod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestSentAgain: an action sent again with its dialog's ID opens no second case and sends
// no second DM; the answer and the audit trail are the first one's.
func TestSentAgain(t *testing.T) {
	t.Parallel()
	user := memberID.String()
	for _, tt := range []struct {
		name          string
		send          change
		other         string // the same ID with another text
		answer, audit string
		dms           int
	}{
		{
			"warn",
			change{path: PathWarn, value: user, body: `{"reason":"rude","once":"a"}`},
			`{"reason":"rude!","once":"a"}`,
			`{"case":1,"dm":"sent","problem":"","change":""}`, "warning: " + user + ", case 1", 1,
		},
		{
			"note",
			change{path: PathNote, value: user, body: `{"text":"watch","once":"a"}`},
			`{"text":"watched","once":"a"}`,
			`{"case":1,"dm":"","problem":"","change":""}`, "note: " + user + ", case 1", 0,
		},
		{
			"tempban",
			change{path: PathTempban, value: user, body: `{"duration":"1h","once":"a"}`},
			`{"duration":"2h","once":"a"}`,
			`{"case":1,"dm":"sent","problem":"","change":""}`, "temporary ban: " + user + ", case 1", 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.discordMember(memberID)
			for range 2 {
				if got := e.send(t, tt.send); got.status != http.StatusOK || got.body != tt.answer || got.summary != tt.audit {
					t.Errorf("%+v, want %s, audit %q", got, tt.answer, tt.audit)
				}
			}
			other := tt.send
			other.body = tt.other
			if got := e.send(t, other).problem(t); got != "409 refused: Already done: case 1." {
				t.Errorf("another text: %s", got)
			}
			if n := e.countCases(t); n != 1 || len(e.dms(memberID)) != tt.dms {
				t.Errorf("%d cases, DMs %+v", n, e.dms(memberID))
			}
		})
	}
	t.Run("member actions", func(t *testing.T) {
		t.Parallel()
		for action, send := range memberRoutes() {
			t.Run(action, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				e.ready(action)
				send.body = strings.Replace(send.body, "{", `{"once":"a",`, 1)
				first := e.send(t, send)
				calls := len(actionCalls(e))
				again := e.send(t, send)
				if first.status != http.StatusOK || again != first {
					t.Errorf("first %+v, again %+v", first, again)
				}
				if n := len(actionCalls(e)); n != calls || e.countCases(t) != 1 {
					t.Errorf("%d calls then %d, %d cases", calls, n, e.countCases(t))
				}
			})
		}
	})
	t.Run("no answer from Discord", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.discordMember(memberID)
		e.rest.Fail(discordtest.MethodRemoveMember, errors.New("connection reset"))
		kick := change{path: PathKick, value: user, body: `{"once":"a"}`}
		first := e.send(t, kick)
		other := kick
		other.body = `{"reason":"rude","once":"a"}`
		if got := e.send(t, kick); got != first || got.status != http.StatusBadGateway || got.summary == "" {
			t.Errorf("%+v, want the first answer %+v", got, first)
		}
		// Whatever else asks with that ID gets the answer, and no line about what it didn't do.
		first.summary = ""
		for _, c := range []change{
			other, {path: PathKick, value: "4004", body: `{"once":"a"}`}, {path: PathNote, value: "4004", body: `{"text":"hi","once":"a"}`},
		} {
			if got := e.send(t, c); got != first {
				t.Errorf("%+v, want %+v", got, first)
			}
		}
		if n := e.calls(discordtest.MethodRemoveMember); n != 1 || len(e.dms(memberID)) != 1 {
			t.Errorf("%d kicks, %d DMs; want one of each", n, len(e.dms(memberID)))
		}
		kick.body = `{"once":"b"}`
		e.send(t, kick)
		if e.calls(discordtest.MethodRemoveMember) != 2 {
			t.Error("another dialog's kick wasn't tried")
		}
	})
	t.Run("refused by Discord", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.discordMember(memberID)
		var up atomic.Bool
		e.rest.FailWhere(discordtest.MethodRemoveMember, refusal(rest.JSONErrorCodeLackPermissionsToPerformAction),
			func(discordtest.Call) bool { return !up.Load() })
		kick := change{path: PathKick, value: user, body: `{"once":"a"}`}
		if got := e.send(t, kick); got.status != http.StatusBadGateway {
			t.Errorf("%+v", got)
		}
		up.Store(true)
		if got := e.send(t, kick); got.status != http.StatusOK || e.countCases(t) != 1 {
			t.Errorf("%+v, want it done now", got)
		}
	})
	t.Run("spaces", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.discordMember(memberID)
		pad := strings.Repeat(" ", 1000)
		for _, text := range []string{pad + "watch" + pad, "watch"} {
			got := e.send(t, change{path: PathNote, value: "0" + user, body: fmt.Sprintf(`{"text":%q,"once":"a"}`, text)})
			if got.status != http.StatusOK || got.summary != "note: "+user+", case 1" {
				t.Errorf("%+v", got)
			}
		}
		for _, kept := range e.mod.once.entries {
			if want := (onceAsk{action: ActionNote, user: memberID, options: Options{Reason: "watch"}}); kept.ask != want {
				t.Errorf("kept %+v, want %+v", kept.ask, want)
			}
		}
		long := change{path: PathTimeout, value: user, body: fmt.Sprintf(`{"duration":"%s1h","once":"b"}`, strings.Repeat("0", maxDurationText))}
		if got := e.send(t, long); got.status != http.StatusConflict || len(e.mod.once.entries) != 1 {
			t.Errorf("a long duration: %+v, %d kept", got, len(e.mod.once.entries))
		}
	})
	t.Run("after a failure", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.discordMember(memberID)
		var up atomic.Bool
		e.rest.FailWhere(discordtest.MethodGetMember, errors.New("connection reset"), func(c discordtest.Call) bool {
			return c.UserID == memberID && !up.Load()
		})
		warn := change{path: PathWarn, value: user, body: `{"reason":"rude","once":"a"}`}
		if got := e.send(t, warn); got.status != http.StatusServiceUnavailable {
			t.Errorf("%+v", got)
		}
		up.Store(true)
		if got := e.send(t, warn); got.status != http.StatusOK || e.countCases(t) != 1 {
			t.Errorf("%+v, want it done now", got)
		}
	})
}

// TestOnceConcurrent: of requests at the same moment one runs, and the others wait for its result;
// when it fails the next runs.
func TestOnceConcurrent(t *testing.T) {
	t.Parallel()
	s := newOnceStore()
	var runs, failed atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			out, same, err := s.do(t.Context(), onceKey{viewer: staffID, id: "a"}, onceAsk{action: ActionWarn}, func() (Outcome, error) {
				if n := runs.Add(1); n < 3 {
					return Outcome{}, errors.New("no case")
				}
				return Outcome{Case: 7}, nil
			})
			switch {
			case err != nil:
				failed.Add(1)
			case out.Case != 7 || !same:
				t.Errorf("%+v %v", out, same)
			}
		})
	}
	wg.Wait()
	if runs.Load() != 3 || failed.Load() != 2 {
		t.Errorf("%d runs, %d failed; want 3 and 2", runs.Load(), failed.Load())
	}
}

// TestOnceEnds: who waited for a request that Discord refused, or gave no clear answer, gets that
// answer; a later one is tried again only after a refusal.
func TestOnceEnds(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		code  string
		later int // runs after one more request
	}{{CodeDiscordFailed, 2}, {CodeDiscordNoAnswer, 1}} {
		t.Run(tt.code, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newOnceStore()
				runs, end := 0, make(chan struct{})
				check := func() {
					_, _, err := s.do(t.Context(), onceKey{viewer: staffID, id: "a"}, onceAsk{}, func() (Outcome, error) {
						runs++
						<-end
						return Outcome{Asked: ActionKick}, &webapi.Error{Status: http.StatusBadGateway, Code: tt.code}
					})
					if e := (*webapi.Error)(nil); !errors.As(err, &e) || e.Code != tt.code {
						t.Errorf("%v, want %s", err, tt.code)
					}
				}
				for range 8 {
					go check()
				}
				synctest.Wait()
				close(end)
				synctest.Wait()
				if runs != 1 {
					t.Errorf("%d runs for eight at once, want 1", runs)
				}
				check()
				if runs != tt.later {
					t.Errorf("%d runs after a later one, want %d", runs, tt.later)
				}
			})
		})
	}
}

// TestOnceKeys: another viewer or another ID is another request, a wait ends with its context, a
// panic wakes who waits, and the oldest is forgotten past the bound.
func TestOnceKeys(t *testing.T) {
	t.Parallel()
	s := newOnceStore()
	runs := 0
	do := func(ctx context.Context, k onceKey, fn func()) error {
		_, _, err := s.do(ctx, k, onceAsk{}, func() (Outcome, error) {
			runs++
			fn()
			return Outcome{}, nil
		})
		return err
	}
	nothing := func() {}
	for _, k := range []onceKey{{staffID, "a"}, {ownerID, "a"}, {staffID, "b"}, {staffID, "a"}} {
		if err := do(t.Context(), k, nothing); err != nil {
			t.Error(err)
		}
	}
	if runs != 3 {
		t.Errorf("%d runs, want 3", runs)
	}
	c := onceKey{staffID, "c"}
	e, _ := s.enter(c, onceAsk{})
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if err := do(ended, c, nothing); !errors.Is(err, context.Canceled) {
		t.Errorf("waiting past the context: %v", err)
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = s.run(c, e, func() (Outcome, error) {
			panic("boom") //nolint:forbidigo // the panic is what the test sends
		})
	}()
	select {
	case <-e.done:
	default:
		t.Error("a panic leaves who waits waiting")
	}
	runs = 0
	for i := range maxOnce {
		if err := do(t.Context(), onceKey{memberID, fmt.Sprint(i)}, nothing); err != nil {
			t.Error(err)
		}
	}
	if len(s.entries) != maxOnce || len(s.order) != maxOnce {
		t.Errorf("%d entries, %d ordered; want %d", len(s.entries), len(s.order), maxOnce)
	}
	for _, k := range []onceKey{{memberID, "0"}, {staffID, "a"}} { // kept, forgotten
		if err := do(t.Context(), k, nothing); err != nil {
			t.Error(err)
		}
	}
	if runs != maxOnce+1 {
		t.Errorf("%d runs, want %d", runs, maxOnce+1)
	}
}
