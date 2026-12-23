package botprofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// source is a shared group whose saves count.
type source struct {
	mu  sync.Mutex
	bot core.BotProfile
	rev int64
}

func newSource(b core.BotProfile) *source { return &source{bot: b, rev: 1} }

func (s *source) Current() core.Shared {
	s.mu.Lock()
	defer s.mu.Unlock()
	return core.Shared{Bot: s.bot}
}

func (s *source) revision() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rev
}

func (s *source) save(b core.BotProfile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bot = b
	s.rev++
}

// noApplication fails the test when the application is read or written.
type noApplication struct{ t *testing.T }

func (n noApplication) GetCurrentApplication(...rest.RequestOpt) (*discord.Application, error) {
	n.t.Error("application read")
	return nil, errors.New("not expected")
}

func (n noApplication) UpdateCurrentApplication(discord.ApplicationUpdate, ...rest.RequestOpt) (*discord.Application, error) {
	n.t.Error("application written")
	return nil, errors.New("not expected")
}

// fakeSender records the presences sent; err is its answer.
type fakeSender struct {
	t      *testing.T
	err    error
	sent   []string
	during func() // runs in Send
}

func (f *fakeSender) Send(_ context.Context, op gateway.Opcode, d gateway.MessageData) error {
	if op != gateway.OpcodePresenceUpdate {
		f.t.Errorf("sent op %d", op)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		f.t.Fatal(err)
	}
	if f.during != nil {
		f.during()
	}
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, presenceOf(f.t, raw))
	return nil
}

// presenceHarness is a module after its first identify, on a clock the test moves.
type presenceHarness struct {
	t    *testing.T
	set  *source
	gw   *fakeSender
	m    *Module
	hook identifyHook
	now  time.Time
}

func newPresenceHarness(t *testing.T) *presenceHarness {
	t.Helper()
	h := &presenceHarness{t: t, set: newSource(core.BotProfile{}), gw: &fakeSender{t: t}, now: time.Unix(1000, 0)}
	p := NewPresence()
	p.identify = &gateway.MessageDataPresenceUpdate{}
	h.hook = identifyHook{gateway.NewNoopIdentifyRateLimiter(), p}
	h.m = New(Deps{
		Settings: h.set, Revision: h.set.revision, Presence: p, Gateway: h.gw, REST: noApplication{t},
		Now: func() time.Time { return h.now }, Log: slog.New(slog.DiscardHandler),
	})
	h.identify()
	return h
}

func (h *presenceHarness) identify() {
	h.t.Helper()
	if err := h.hook.Wait(h.t.Context(), 0); err != nil {
		h.t.Fatal(err)
	}
}

func (h *presenceHarness) save(text string) {
	h.set.save(core.BotProfile{StatusType: core.BotStatusPlaying, StatusText: text})
}

// run runs the job for d, a second at a time.
func (h *presenceHarness) run(d time.Duration) {
	h.t.Helper()
	for ; d >= 0; d -= time.Second {
		if err := h.m.sendPresence(h.t.Context()); err != nil {
			h.t.Fatal(err)
		}
		h.now = h.now.Add(time.Second)
	}
}

func (h *presenceHarness) want(sent ...string) {
	h.t.Helper()
	if !slices.Equal(h.gw.sent, sent) {
		h.t.Errorf("sent %q, want %q", h.gw.sent, sent)
	}
}

// TestPresenceQuickSaves: a save goes out at once, those within the spacing wait and only the last
// is sent; never more than Discord's 5 in 20 s.
func TestPresenceQuickSaves(t *testing.T) {
	t.Parallel()
	h := newPresenceHarness(t)
	h.run(time.Minute)
	h.want() // the identify carried it
	h.save("a")
	h.run(0)
	h.want("online|0|a|")
	h.save("b")
	h.run(0)
	h.save("c")
	h.run(0)
	h.want("online|0|a|")
	h.run(presenceEvery)
	h.want("online|0|a|", "online|0|c|")
	h.run(time.Minute)

	h.gw.sent = nil
	for range 20 {
		h.save(h.now.String())
		h.run(0)
	}
	if n := len(h.gw.sent); n == 0 || n > 5 {
		t.Errorf("%d updates in 20 s, want 1 to 5", n)
	}
}

// TestPresenceRetries: an update the gateway didn't take is sent once it does, one offline without
// waiting for the spacing; one a new session overtook is sent to that session.
func TestPresenceRetries(t *testing.T) {
	t.Parallel()
	h := newPresenceHarness(t)
	h.save("a")
	for _, err := range []error{discord.ErrShardNotReady, discord.ErrShardNotConnected, discord.ErrNoGateway} {
		h.gw.err = err
		h.run(0)
	}
	h.gw.err = nil
	h.run(0)
	h.want("online|0|a|")

	h.now = h.now.Add(time.Minute)
	h.save("b")
	h.gw.err = errors.New("broken pipe")
	h.run(0)
	h.gw.err = nil
	h.run(3 * time.Second)
	h.want("online|0|a|") // spaced
	h.run(presenceEvery)
	h.want("online|0|a|", "online|0|b|")

	h.now = h.now.Add(time.Minute)
	h.save("c")
	h.gw.during = func() { h.save("d"); h.identify(); h.save("c") }
	h.run(0)
	h.gw.during = nil
	h.run(2 * presenceEvery)
	h.want("online|0|a|", "online|0|b|", "online|0|c|", "online|0|c|")
}

// TestPresenceUnusedText: with no status its text is not sent, so a change of it sends nothing.
func TestPresenceUnusedText(t *testing.T) {
	t.Parallel()
	h := newPresenceHarness(t)
	h.set.save(core.BotProfile{StatusType: core.BotStatusNone, StatusText: "a"})
	h.identify()
	h.set.save(core.BotProfile{StatusType: core.BotStatusNone, StatusText: "b"})
	h.run(time.Minute)
	h.want()
}

// TestPresenceResume: a resume sends again only what an update set.
func TestPresenceResume(t *testing.T) {
	t.Parallel()
	h := newPresenceHarness(t)
	h.m.presence.OnEvent(&events.Resumed{})
	h.run(time.Minute)
	h.want()
	h.save("a")
	h.run(time.Minute)
	h.m.presence.OnEvent(&events.Ready{})
	h.run(time.Minute)
	h.want("online|0|a|")
	h.m.presence.OnEvent(&events.Resumed{})
	h.run(time.Minute)
	h.want("online|0|a|", "online|0|a|")
}

// TestPresenceDefaults: the defaults, once the settings are there, are no change.
func TestPresenceDefaults(t *testing.T) {
	t.Parallel()
	h := newPresenceHarness(t)
	h.set.save(core.BotProfile{StatusType: core.BotStatusNone, Presence: core.BotOnline})
	h.run(time.Minute)
	h.want()
}

// slowLogins saves while an identify waits, then lets it go or not.
type slowLogins struct {
	gateway.IdentifyRateLimiter
	save func()
	err  error
}

func (l slowLogins) Wait(context.Context, int) error { l.save(); return l.err }

// TestPresenceAfterLoginWait: an identify that had to wait carries what was saved meanwhile; one that
// isn't sent changes nothing.
func TestPresenceAfterLoginWait(t *testing.T) {
	t.Parallel()
	h := newPresenceHarness(t)
	h.hook.IdentifyRateLimiter = slowLogins{save: func() { h.save("meanwhile") }}
	h.identify()
	if a := h.m.presence.identify.Activities; len(a) != 1 || a[0].Name != "meanwhile" {
		t.Errorf("identify carries %+v", a)
	}
	h.run(time.Minute)
	h.want()

	stopped := errors.New("stopped")
	h.hook.IdentifyRateLimiter = slowLogins{save: func() { h.save("later") }, err: stopped}
	if err := h.hook.Wait(t.Context(), 0); !errors.Is(err, stopped) {
		t.Errorf("Wait = %v", err)
	}
	h.run(time.Minute)
	h.want("online|0|later|")
}

func TestProfileMessage(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		typ      core.BotStatusType
		presence core.BotPresence
		want     string
	}{
		{"", "", "online"}, // the stand-in while the shared group is invalid
		{core.BotStatusNone, core.BotOnline, "online"},
		{core.BotStatusCustom, core.BotIdle, "idle|4|Custom Status|x"},
		{core.BotStatusPlaying, core.BotDND, "dnd|0|x|"},
		{core.BotStatusWatching, core.BotOnline, "online|3|x|"},
		{core.BotStatusListening, core.BotOnline, "online|2|x|"},
		{core.BotStatusCompeting, core.BotOnline, "online|5|x|"},
	} {
		raw, err := json.Marshal(profile{online: tt.presence, status: tt.typ, text: "x"}.message())
		if err != nil {
			t.Fatal(err)
		}
		if got := presenceOf(t, raw); got != tt.want {
			t.Errorf("%s, %s: %q, want %q", tt.typ, tt.presence, got, tt.want)
		}
	}
}

// fakeApplication is /applications/@me over HTTP, called through disgo's client as main builds it.
type fakeApplication struct {
	mu          sync.Mutex
	description string
	getStatus   int // 0: 200
	patchStatus int
	body        string // a failure's
	calls       []string
}

func (f *fakeApplication) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body) // a short body shows in the call
	f.calls = append(f.calls, strings.TrimSpace(r.Method+" "+string(body)))
	status := f.getStatus
	if r.Method == http.MethodPatch {
		status = f.patchStatus
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Via", "1.1 google") // Discord's answer, not Cloudflare's
	if status != 0 {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, f.body) // test server
		return
	}
	if r.Method == http.MethodPatch {
		var u struct {
			Description string `json:"description"`
		}
		_ = json.Unmarshal(body, &u) // checked in calls
		f.description = u.Description
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "name": "bot", "description": f.description}) // test server
}

func (f *fakeApplication) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

func (f *fakeApplication) answer(get, patch int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getStatus, f.patchStatus, f.body = get, patch, body
}

func newDescriptionModule(t *testing.T, set *source, f http.Handler) *Module {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	log := slog.New(slog.DiscardHandler)
	limiter := restlimit.NoRetry(restlimit.New(rest.NewRateLimiter(rest.WithRateLimiterLogger(log)), time.Now, log))
	return New(Deps{
		Settings: set, Revision: set.revision, Presence: NewPresence(), Gateway: &fakeSender{t: t},
		REST: rest.New(rest.NewClient("token", rest.WithURL(srv.URL), rest.WithRateLimiter(limiter), rest.WithLogger(log))),
		Now:  time.Now, Log: log,
	})
}

// runs runs the description job a few times and returns the calls it made.
func runs(t *testing.T, m *Module, f *fakeApplication) []string {
	t.Helper()
	for range 3 {
		if err := m.writeDescription(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return f.take()
}

// TestDescription: unset nothing is read or written; set, it is written once and alone when Discord
// has another one; cleared, what Discord has stays, and the same text set again is written again.
func TestDescription(t *testing.T) {
	t.Parallel()
	set, f := newSource(core.BotProfile{}), &fakeApplication{description: "portal"}
	m := newDescriptionModule(t, set, f)
	check := func(step string, want ...string) {
		t.Helper()
		if got := runs(t, m, f); !slices.Equal(got, want) {
			t.Errorf("%s: calls %q, want %q", step, got, want)
		}
		if h := m.Health(t.Context()); len(h.Problems) != 0 {
			t.Errorf("%s: %+v", step, h.Problems)
		}
	}
	check("unset")
	set.save(core.BotProfile{Description: "one\ntwo"})
	check("set", "GET", `PATCH {"description":"one\ntwo"}`)
	set.save(core.BotProfile{Description: "one\ntwo", StatusText: "x"})
	check("another setting saved")
	set.save(core.BotProfile{})
	check("cleared")
	if f.description != "one\ntwo" {
		t.Errorf("after clearing: %q", f.description)
	}
	f.description = "portal"
	set.save(core.BotProfile{Description: "one\ntwo"})
	check("set again", "GET", `PATCH {"description":"one\ntwo"}`)
	m = newDescriptionModule(t, set, f)
	check("restart, same", "GET")
	f.description = "portal"
	m = newDescriptionModule(t, set, f)
	check("restart, differs", "GET", `PATCH {"description":"one\ntwo"}`)
}

const (
	readCall  = "GET"
	patchCall = `PATCH {"description":"x"}`
)

// failure is how Discord answers the read or the write, and what the health then says.
type failure struct {
	name       string
	get, patch int
	body       string
	want       string
}

// calls are those of a try that ends in the failure.
func (f failure) calls() []string {
	if f.get != 0 {
		return []string{readCall}
	}
	return []string{readCall, patchCall}
}

// TestDescriptionFailed: a failed call shows in the health with the reason and is made once. A
// refused one is made again after the next save only, whichever setting that changed; a temporary
// one also by itself, after a wait that doubles up to an hour and starts over with a save.
func TestDescriptionFailed(t *testing.T) {
	t.Parallel()
	refused := []failure{
		{"400", 0, 400, `{"code":50035,"message":"Invalid Form Body","errors":{"description":{"_errors":[{"code":"C","message":"Must be 400 or fewer in length."}]}}}`, "Refused by Discord: Must be 400 or fewer in length."},
		{"400 without errors", 0, 400, `{"code":50035,"message":"Invalid Form Body"}`, "Refused by Discord: Invalid Form Body"},
		{"400 without a body", 0, 400, ``, "HTTP 400"},
		{"401", 401, 0, `{"code":0,"message":"401: Unauthorized"}`, "Refused by Discord: 401: Unauthorized"},
		{"unreadable", 200, 0, `<html>`, "Answer can't be read"},
	}
	temporary := []failure{
		{"429", 0, 429, `{"message":"You are being rate limited.","retry_after":0,"global":false}`, "Asked to wait (HTTP 429)"},
		{"500", 0, 500, `oops`, "Server error (HTTP 500)"},
		{"503 on the read", 503, 0, ``, "Server error (HTTP 503)"},
	}
	all := slices.Concat(refused, temporary)
	cases := make([]healthtest.Case, 0, len(all)+1)
	for i, tt := range all {
		set, f := newSource(core.BotProfile{Description: "x"}), &fakeApplication{}
		f.answer(tt.get, tt.patch, tt.body)
		m := newDescriptionModule(t, set, f)
		now := time.Unix(1000, 0)
		m.now = func() time.Time { return now }
		check := func(step string, want []string) {
			t.Helper()
			if got := runs(t, m, f); !slices.Equal(got, want) {
				t.Errorf("%s, %s: calls %q, want %q", tt.name, step, got, want)
			}
		}
		check("first", tt.calls())
		h := m.Health(t.Context())
		if len(h.Problems) != 1 || h.Problems[0].Text.English() != tt.want {
			t.Errorf("%s: %s, want %q", tt.name, healthtest.Text(&h), tt.want)
		}
		cases = append(cases, healthtest.Case{Name: tt.name, Health: h})

		if i < len(refused) {
			now = now.Add(24 * time.Hour)
			check("a day later", nil)
		} else {
			waits := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60}
			for _, w := range waits {
				now = now.Add(w*time.Minute - time.Second)
				check(fmt.Sprintf("before %d min", w), nil)
				now = now.Add(time.Second)
				check(fmt.Sprintf("after %d min", w), tt.calls())
			}
		}

		set.save(core.BotProfile{Description: "x", StatusText: "other"})
		check("saved", tt.calls())
		f.answer(0, 0, "")
		check("not saved", nil)
		if i < len(refused) {
			set.save(core.BotProfile{Description: "x"})
		} else {
			now = now.Add(retryFirst)
		}
		check("Discord takes it", []string{readCall, patchCall})
		if h = m.Health(t.Context()); len(h.Problems) != 0 {
			t.Errorf("%s: still %s", tt.name, healthtest.Text(&h))
		}
		now = now.Add(24 * time.Hour)
		check("once written", nil)
	}
	cases = append(cases, healthtest.Case{Name: "written"})
	healthtest.Golden(t, cases)
}

// TestDescriptionReadRecovers: Discord is down at the start and has the text already: the problem
// ends by itself, without a write.
func TestDescriptionReadRecovers(t *testing.T) {
	t.Parallel()
	f := &fakeApplication{description: "x"}
	f.answer(503, 0, "")
	m := newDescriptionModule(t, newSource(core.BotProfile{Description: "x"}), f)
	now := time.Unix(1000, 0)
	m.now = func() time.Time { return now }
	runs(t, m, f)
	f.answer(0, 0, "")
	now = now.Add(retryFirst)
	if got, h := runs(t, m, f), m.Health(t.Context()); !slices.Equal(got, []string{readCall}) || len(h.Problems) != 0 {
		t.Errorf("calls %q, %+v", got, h.Problems)
	}
}

// TestReasonNotSent: a retry the limiter still holds back is Discord's wait, not a missing answer.
func TestReasonNotSent(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("update application: %w: %w", restlimit.ErrNotSent, context.DeadlineExceeded)
	if got := reason(err).English(); got != "Asked to wait (HTTP 429)" {
		t.Errorf("reason = %q", got)
	}
}

func TestTemporary(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{context.DeadlineExceeded, true},
		{io.ErrUnexpectedEOF, true},
		{fmt.Errorf("%w: %w", restlimit.ErrNotSent, context.DeadlineExceeded), true},
		{context.Canceled, false},
		{errors.New("read application: empty answer"), false},
	} {
		if got := temporary(fmt.Errorf("call: %w", tt.err)); got != tt.want {
			t.Errorf("%v: %v, want %v", tt.err, got, tt.want)
		}
	}
}

// TestDescriptionRefusedThenCleared: clearing a refused description ends its problem.
func TestDescriptionRefusedThenCleared(t *testing.T) {
	t.Parallel()
	set, f := newSource(core.BotProfile{Description: "x"}), &fakeApplication{}
	f.answer(0, 400, `{}`)
	m := newDescriptionModule(t, set, f)
	runs(t, m, f)
	set.save(core.BotProfile{})
	if got, h := runs(t, m, f), m.Health(t.Context()); got != nil || len(h.Problems) != 0 {
		t.Errorf("calls %q, %+v", got, h.Problems)
	}
}

// TestDescriptionStopped: a call the shutdown cut off is no problem.
func TestDescriptionStopped(t *testing.T) {
	t.Parallel()
	f := &fakeApplication{}
	m := newDescriptionModule(t, newSource(core.BotProfile{Description: "x"}), f)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.writeDescription(ctx); err != nil {
		t.Fatal(err)
	}
	if h := m.Health(t.Context()); len(h.Problems) != 0 {
		t.Errorf("%+v", h.Problems)
	}
}

func TestReasonBounded(t *testing.T) {
	t.Parallel()
	err := &rest.Error{Message: strings.Repeat("é", 5000), Response: &http.Response{StatusCode: http.StatusBadRequest}}
	if n := len([]rune(discordText(err))); n != maxReason {
		t.Errorf("%d characters, want %d", n, maxReason)
	}
}
