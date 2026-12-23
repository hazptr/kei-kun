package binding_test

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/healthtest"
)

// t0 is Discord's clock at the first check: far from the bubble's clock, so a test that passes
// can't be reading the local one.
var t0 = time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC) //nolint:gochecknoglobals // test fixture, never written

var errCheck = errors.New("dial tcp: connection refused")

// result is one application check's outcome.
type result struct {
	a   binding.Answer
	err error
}

func private(at time.Time) result { return result{a: binding.Answer{Date: at}} }
func public(at time.Time) result  { return result{a: binding.Answer{Public: true, Date: at}} }
func failed() result              { return result{err: errCheck} }

// fakeCheck answers in order, repeating the last answer; onCall, if set, runs during each
// call with its number (from 1).
type fakeCheck struct {
	mu      sync.Mutex
	answers []result
	calls   int
	onCall  func(n int)
	// clockFrom, when set, dates each answer t0 plus the bubble's time since clockFrom.
	clockFrom time.Time
}

func (f *fakeCheck) Check(ctx context.Context) (binding.Answer, error) {
	f.mu.Lock()
	r := f.answers[min(f.calls, len(f.answers)-1)]
	f.calls++
	n, hook := f.calls, f.onCall
	f.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	if err := ctx.Err(); err != nil {
		return binding.Answer{}, err
	}
	if !f.clockFrom.IsZero() && r.err == nil {
		r.a.Date = t0.Add(time.Since(f.clockFrom).Truncate(time.Second))
	}
	return r.a, r.err
}

func (f *fakeCheck) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fakeStore binds the first server it is asked for; failNext fails that many calls first.
type fakeStore struct {
	mu       sync.Mutex
	failNext int
	stored   snowflake.ID
	binds    []snowflake.ID
	onBind   func()
	// timeout is the deadline Bind's context carried, from the call.
	timeout time.Duration
}

func (f *fakeStore) Bind(ctx context.Context, guild snowflake.ID) (binding.Binding, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.binds = append(f.binds, guild)
	if f.onBind != nil {
		f.onBind()
	}
	if dl, ok := ctx.Deadline(); ok {
		f.timeout = time.Until(dl)
	}
	if err := ctx.Err(); err != nil {
		return binding.Binding{}, false, err
	}
	if f.failNext > 0 {
		f.failNext--
		return binding.Binding{}, false, errors.New("commit: connection reset")
	}
	inserted := f.stored == 0
	if inserted {
		f.stored = guild
	}
	return binding.Binding{Guild: f.stored, Via: binding.ViaJoin}, inserted, nil
}

func (f *fakeStore) calls() []snowflake.ID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.binds)
}

// fakeRest records leaves; fail holds errors to return per server, one per call; a leave of a
// server in gate waits until its channel is closed; each leave takes delay.
type fakeRest struct {
	mu    sync.Mutex
	fail  map[snowflake.ID][]error
	gate  map[snowflake.ID]chan struct{}
	delay time.Duration
	calls []snowflake.ID
}

func (f *fakeRest) LeaveGuild(id snowflake.ID, _ ...rest.RequestOpt) error {
	f.mu.Lock()
	gate, delay := f.gate[id], f.delay
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	time.Sleep(delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, id)
	if errs := f.fail[id]; len(errs) > 0 {
		f.fail[id] = errs[1:]
		return errs[0]
	}
	return nil
}

func (f *fakeRest) left() []snowflake.ID {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.calls)
	slices.Sort(out)
	return out
}

// fakeCaches is the servers the caches know.
type fakeCaches struct {
	guilds      []discord.CacheGuild
	unready     []snowflake.ID
	unavailable []snowflake.ID
}

func (f *fakeCaches) Guild(id snowflake.ID) (discord.CacheGuild, bool) {
	for i := range f.guilds {
		if f.guilds[i].ID == id {
			return f.guilds[i], true
		}
	}
	return discord.CacheGuild{}, false
}
func (f *fakeCaches) Guilds() iter.Seq[discord.CacheGuild] { return slices.Values(f.guilds) }
func (f *fakeCaches) UnreadyGuildIDs() []snowflake.ID      { return f.unready }
func (f *fakeCaches) UnavailableGuildIDs() []snowflake.ID  { return f.unavailable }

// fakeChunker records member requests; with block set, each waits until released.
type fakeChunker struct {
	mu      sync.Mutex
	block   bool
	calls   []snowflake.ID
	ctxs    []context.Context
	release []chan struct{}
}

func (f *fakeChunker) RequestMembersWithQuery(ctx context.Context, id snowflake.ID, _ bool, _ string, _ int) ([]discord.Member, error) {
	f.mu.Lock()
	f.calls = append(f.calls, id)
	f.ctxs = append(f.ctxs, ctx)
	ch := make(chan struct{})
	f.release = append(f.release, ch)
	block := f.block
	f.mu.Unlock()
	if block {
		<-ch
	}
	return nil, nil
}

func (f *fakeChunker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeChunker) done(i int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.release[i])
}

func (f *fakeChunker) ctx(i int) context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ctxs[i]
}

// logs records each record as "LEVEL message key=value …", the logger's own attributes last.
type logs struct {
	mu  sync.Mutex
	all []string
}

func (l *logs) Enabled(context.Context, slog.Level) bool { return true }
func (l *logs) Handle(ctx context.Context, r slog.Record) error {
	return logHandler{l: l}.Handle(ctx, r)
}
func (l *logs) WithAttrs(as []slog.Attr) slog.Handler { return logHandler{l: l, attrs: as} }
func (l *logs) WithGroup(string) slog.Handler         { return l }

// logHandler is logs with the logger's attributes.
type logHandler struct {
	l     *logs
	attrs []slog.Attr
}

func (h logHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h logHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Level.String() + " " + r.Message)
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
		return true
	})
	for _, a := range h.attrs {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
	}
	h.l.mu.Lock()
	h.l.all = append(h.l.all, b.String())
	h.l.mu.Unlock()
	return nil
}

func (h logHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return logHandler{l: h.l, attrs: slices.Concat(h.attrs, as)}
}
func (h logHandler) WithGroup(string) slog.Handler { return h }

// count is the number of records containing s.
func (l *logs) count(s string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, r := range l.all {
		if strings.Contains(r, s) {
			n++
		}
	}
	return n
}

type env struct {
	g      *binding.Guard
	check  *fakeCheck
	store  *fakeStore
	rest   *fakeRest
	caches *fakeCaches
	chunk  *fakeChunker
	logs   *logs
	// jump is added to the guard's clock: a clock step the ticker doesn't see.
	jump atomic.Int64
}

func newEnv(tb testing.TB, bound snowflake.ID, answers ...result) *env {
	tb.Helper()
	if len(answers) == 0 {
		answers = []result{failed()}
	}
	e := &env{
		check:  &fakeCheck{answers: answers},
		store:  &fakeStore{},
		rest:   &fakeRest{fail: map[snowflake.ID][]error{}, gate: map[snowflake.ID]chan struct{}{}},
		caches: &fakeCaches{},
		chunk:  &fakeChunker{},
		logs:   &logs{},
	}
	g, err := binding.NewGuard(binding.GuardDeps{
		Now: func() time.Time { return time.Now().Add(time.Duration(e.jump.Load())) },
		Log: slog.New(e.logs), Bound: bound, Store: e.store, Check: e.check,
		Rest: e.rest, Caches: e.caches, Members: e.chunk,
	})
	if err != nil {
		tb.Fatal(err)
	}
	e.g = g
	return e
}

// job is a running guard job.
type job struct {
	cancel context.CancelFunc
	done   chan error
}

// start runs the guard's job on a goroutine and lets it settle.
func (e *env) start(tb testing.TB) *job {
	tb.Helper()
	jobs := e.g.Jobs()
	if len(jobs) != 1 || jobs[0].Name != "guard" {
		tb.Fatalf("jobs = %+v", jobs)
	}
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{cancel: cancel, done: make(chan error, 1)}
	go func() { j.done <- jobs[0].Run(ctx) }()
	synctest.Wait()
	return j
}

// ended returns the job's result if it returned by itself.
func (j *job) ended(tb testing.TB) (bool, error) {
	tb.Helper()
	synctest.Wait()
	select {
	case err := <-j.done:
		j.cancel()
		return true, err
	default:
		return false, nil
	}
}

// stop cancels the job and returns its result.
func (j *job) stop() error {
	j.cancel()
	return <-j.done
}

func guild(id snowflake.ID, joined time.Time) discord.CacheGuild {
	return discord.CacheGuild{Guild: discord.Guild{ID: id, Name: fmt.Sprintf("server %d", id)}, JoinedAt: joined}
}

func joinEv(id snowflake.ID, joined time.Time) bot.Event {
	return &events.GuildJoin{GenericGuild: &events.GenericGuild{GuildID: id}, Guild: guild(id, joined)}
}

func readyEv(id snowflake.ID, joined time.Time) bot.Event {
	return &events.GuildReady{GenericGuild: &events.GenericGuild{GuildID: id}, Guild: guild(id, joined)}
}

func leaveEv(id snowflake.ID) bot.Event {
	return &events.GuildLeave{GenericGuild: &events.GenericGuild{GuildID: id}, Guild: guild(id, time.Time{})}
}

func availableEv(id snowflake.ID, joined time.Time) bot.Event {
	return &events.GuildAvailable{GenericGuild: &events.GenericGuild{GuildID: id}, Guild: guild(id, joined)}
}

func sessionEv() bot.Event { return &events.Ready{} }

func wantHealth(tb testing.TB, g *binding.Guard, state core.State, detail string) core.Health {
	tb.Helper()
	h := g.Health(context.Background())
	if h.Worst() != state || healthtest.Problems(&h) != detail {
		tb.Errorf("health = %v %q, want %v %q", h.Worst(), healthtest.Problems(&h), state, detail)
	}
	return h
}

// TestBindLiveJoin: a live join after privateSince binds once; Bound returns, the job returns,
// every other server the caches know is marked other_server; a job started bound then leaves
// them and requests the members once.
func TestBindLiveJoin(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const target, cached, unready, unavailable = 10, 20, 30, 40
		e := newEnv(t, 0, private(t0), private(t0.Add(time.Minute)))
		e.caches.guilds = []discord.CacheGuild{guild(cached, t0.Add(-time.Hour))}
		e.caches.unready = []snowflake.ID{unready}
		e.caches.unavailable = []snowflake.ID{unavailable}
		e.g.OnEvent(sessionEv())
		if e.g.Chunk(target) {
			t.Error("Chunk before binding")
		}
		j := e.start(t)
		wantHealth(t, e.g, core.StateDegraded, "Not in a server yet. Add the bot to yours")
		e.g.OnEvent(joinEv(target, t0.Add(30*time.Second)))
		ended, err := j.ended(t)
		if !ended || err != nil {
			t.Fatalf("job ended %v with %v, want nil", ended, err)
		}
		if got, err := e.g.Bound(t.Context()); got != target || err != nil {
			t.Errorf("Bound = %d, %v", got, err)
		}
		if got := e.store.calls(); !slices.Equal(got, []snowflake.ID{target}) || e.store.timeout != 5*time.Second {
			t.Errorf("binds = %v, timeout %v", got, e.store.timeout)
		}
		want := map[snowflake.ID]string{cached: "leave other_server", unready: "leave other_server", unavailable: "leave other_server"}
		if got := binding.Pending(e.g); !maps.Equal(got, want) {
			t.Errorf("pending = %v, want %v", got, want)
		}
		if len(e.rest.left()) != 0 || e.chunk.count() != 0 {
			t.Errorf("setup job left %v and requested members %d times", e.rest.left(), e.chunk.count())
		}
		if !e.g.Chunk(target) || e.g.Chunk(cached) {
			t.Error("Chunk not the bound server only")
		}
		if st := e.g.State(); st != (binding.State{Known: true, Bound: target}) {
			t.Errorf("State = %+v", st)
		}
		if e.logs.count("INFO binding: bound guild_id=10 guild_name=server 10 via=join") != 1 {
			t.Errorf("logs = %q", e.logs.all)
		}

		j = e.start(t)
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{cached, unready, unavailable}) {
			t.Errorf("left = %v", got)
		}
		if e.chunk.count() != 1 {
			t.Errorf("member requests = %d, want 1", e.chunk.count())
		}
		if e.logs.count("WARN binding: left server") != 3 || e.logs.count("reason=other_server") != 3 {
			t.Errorf("logs = %q", e.logs.all)
		}
		h := wantHealth(t, e.g, core.StateOK, "")
		if healthtest.Figure(&h, "Servers left") != "3" {
			t.Errorf("health = %s", healthtest.Text(&h))
		}
		if err := j.stop(); err != nil {
			t.Errorf("stop = %v", err)
		}
		if e.check.count() != 2 {
			t.Errorf("checks = %d, want 2 (none bound)", e.check.count())
		}
	})
}

// TestPrivateSinceFromDate: privateSince is the first private answer's Date plus 3 s.
func TestPrivateSinceFromDate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		joined time.Time
		bound  bool
	}{
		{name: "at Date: left", joined: t0},
		{name: "at Date + 2 s: left", joined: t0.Add(2 * time.Second)},
		{name: "at Date + 3 s: bound", joined: t0.Add(3 * time.Second), bound: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, 0, private(t0))
				j := e.start(t)
				e.g.OnEvent(joinEv(5, tt.joined))
				ended, _ := j.ended(t)
				if ended != tt.bound || e.g.Chunk(5) != tt.bound {
					t.Errorf("bound = %v, want %v", ended, tt.bound)
				}
				if !tt.bound {
					if e.logs.count("reason=joined_before_check") != 1 || e.check.count() != 1 {
						t.Errorf("checks %d, logs = %q", e.check.count(), e.logs.all)
					}
					_ = j.stop()
				}
			})
		})
	}
}

// TestJoinWhilePublic: a join while public is left without a fresh check.
func TestJoinWhilePublic(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, public(t0))
		e.g.OnEvent(sessionEv())
		j := e.start(t)
		e.g.OnEvent(joinEv(5, t0.Add(time.Hour)))
		synctest.Wait()
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{5}) || e.logs.count("reason=public_bot") != 1 {
			t.Errorf("left %v, logs = %q", got, e.logs.all)
		}
		if st := e.g.State(); st != (binding.State{Known: true, PublicBot: true}) {
			t.Errorf("State = %+v", st)
		}
		if e.check.count() != 1 || len(e.store.calls()) != 0 || e.logs.count("WARN binding: public bot on") != 1 {
			t.Errorf("checks %d, binds %v, logs %q", e.check.count(), e.store.calls(), e.logs.all)
		}
		wantHealth(t, e.g, core.StateDegraded, "Public Bot is on. Turn it off in the Discord developer portal")
		_ = j.stop()
	})
}

// TestLeftWithoutCheck: a join outside the current private run is left with no check spent.
func TestLeftWithoutCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		answer result
		joined time.Time
		reason string
	}{
		{name: "joined before privateSince", answer: private(t0), joined: t0.Add(-time.Minute), reason: "joined_before_check"},
		{name: "unset after a failed check", answer: failed(), joined: t0, reason: "joined_before_check"},
		{name: "unset after a public answer", answer: public(t0), joined: t0.Add(time.Hour), reason: "public_bot"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, 0, tt.answer)
				j := e.start(t)
				e.g.OnEvent(joinEv(5, tt.joined))
				synctest.Wait()
				if e.logs.count("reason="+tt.reason) != 1 || e.check.count() != 1 || e.g.Chunk(5) {
					t.Errorf("checks %d, logs = %q", e.check.count(), e.logs.all)
				}
				_ = j.stop()
			})
		})
	}
}

// TestPrivateSinceRestarts: a public answer or a failed check between private ones restarts
// privateSince; a server joined in the first run is left, one joined after the restart binds.
func TestPrivateSinceRestarts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		middle result
	}{
		{name: "private, public, private", middle: public(t0.Add(time.Minute))},
		{name: "private, failed, private", middle: failed()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, 0, private(t0), tt.middle, private(t0.Add(2*time.Minute)), private(t0.Add(3*time.Minute)))
				j := e.start(t)
				time.Sleep(time.Minute)
				synctest.Wait()
				time.Sleep(time.Minute)
				synctest.Wait()
				if e.check.count() != 3 {
					t.Fatalf("checks = %d, want 3", e.check.count())
				}
				e.g.OnEvent(joinEv(5, t0.Add(30*time.Second)))
				synctest.Wait()
				if e.logs.count("guild_id=5 guild_name=server 5 reason=joined_before_check") != 1 || e.check.count() != 3 {
					t.Errorf("checks %d, logs = %q", e.check.count(), e.logs.all)
				}
				e.g.OnEvent(joinEv(6, t0.Add(2*time.Minute+3*time.Second)))
				if ended, _ := j.ended(t); !ended || !e.g.Chunk(6) {
					t.Errorf("not bound after the restart; logs = %q", e.logs.all)
				}
			})
		})
	}
}

// TestFreshCheck: the check at the decision overrules the last tick.
func TestFreshCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		fresh  result
		reason string
	}{
		{name: "fails", fresh: failed(), reason: "check_failed"},
		{name: "says public", fresh: public(t0.Add(time.Minute)), reason: "public_bot"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, 0, private(t0), tt.fresh)
				j := e.start(t)
				e.g.OnEvent(joinEv(5, t0.Add(30*time.Second)))
				synctest.Wait()
				if e.logs.count("reason="+tt.reason) != 1 || e.check.count() != 2 || len(e.store.calls()) != 0 {
					t.Errorf("checks %d, binds %v, logs = %q", e.check.count(), e.store.calls(), e.logs.all)
				}
				_ = j.stop()
			})
		})
	}
}

// TestStoreFails: a failed commit is the job's error; the server stays pending and nothing is
// left; the retry binds it.
func TestStoreFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		e.store.failNext = 1
		e.g.OnEvent(joinEv(5, t0.Add(3*time.Second)))
		j := e.start(t)
		ended, err := j.ended(t)
		if !ended || err == nil || !strings.Contains(err.Error(), "bind 5") {
			t.Fatalf("job ended %v with %v, want the bind error", ended, err)
		}
		if got := binding.Pending(e.g); !maps.Equal(got, map[snowflake.ID]string{5: "decision"}) || len(e.rest.left()) != 0 {
			t.Errorf("pending %v, left %v", got, e.rest.left())
		}
		j = e.start(t)
		if ended, err := j.ended(t); !ended || err != nil || !e.g.Chunk(5) {
			t.Errorf("retry ended %v with %v", ended, err)
		}
	})
}

// TestTwoJoins: of two bindable joins the earlier JoinedAt binds, the other is left.
func TestTwoJoins(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		e.g.OnEvent(joinEv(5, t0.Add(20*time.Second)))
		e.g.OnEvent(joinEv(6, t0.Add(10*time.Second)))
		j := e.start(t)
		if ended, _ := j.ended(t); !ended || !e.g.Chunk(6) {
			t.Fatalf("not bound to the earlier join; binds %v", e.store.calls())
		}
		if got := binding.Pending(e.g); !maps.Equal(got, map[snowflake.ID]string{5: "leave other_server"}) {
			t.Errorf("pending = %v", got)
		}
	})
}

// TestReadyAtSetupStart: the servers READY lists at setup start are all left, no check spent.
func TestReadyAtSetupStart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		e.g.OnEvent(sessionEv())
		for i, ago := range []time.Duration{24 * time.Hour, time.Hour, time.Second} {
			e.g.OnEvent(readyEv(snowflake.ID(i+1), t0.Add(-ago)))
		}
		j := e.start(t)
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{1, 2, 3}) {
			t.Errorf("left = %v", got)
		}
		if e.logs.count("reason=joined_before_check") != 3 || e.check.count() != 1 {
			t.Errorf("checks %d, logs = %q", e.check.count(), e.logs.all)
		}
		_ = j.stop()
	})
}

// TestBoundEvents: bound, other servers are left; the bound server's live join requests the
// members; its GuildLeave keeps the binding; GuildUnavailable changes nothing; its GuildAvailable
// (back from an outage) requests the members again.
func TestBoundEvents(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const bound, joined, readied, other = 1, 2, 3, 4
		e := newEnv(t, bound)
		e.g.OnEvent(sessionEv())
		j := e.start(t)
		e.g.OnEvent(readyEv(bound, t0))
		synctest.Wait()
		if e.chunk.count() != 0 {
			t.Errorf("GuildReady of the bound server requested members (disgo's filter does)")
		}
		e.g.OnEvent(joinEv(joined, t0))
		e.g.OnEvent(readyEv(readied, t0))
		e.g.OnEvent(joinEv(bound, t0))
		synctest.Wait()
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{joined, readied}) || e.chunk.count() != 1 {
			t.Errorf("left %v, member requests %d", got, e.chunk.count())
		}
		e.g.OnEvent(leaveEv(bound))
		for _, id := range []snowflake.ID{bound, other} {
			e.g.OnEvent(&events.GuildUnavailable{GenericGuild: &events.GenericGuild{GuildID: id}})
		}
		e.g.OnEvent(availableEv(bound, t0))
		synctest.Wait()
		if got, err := e.g.Bound(t.Context()); got != bound || err != nil || !e.g.Chunk(bound) {
			t.Errorf("Bound = %d, %v", got, err)
		}
		if len(e.rest.left()) != 2 || e.chunk.count() != 2 || len(binding.Pending(e.g)) != 0 {
			t.Errorf("left %v, member requests %d, pending %v", e.rest.left(), e.chunk.count(), binding.Pending(e.g))
		}
		if e.logs.count("WARN binding: removed from bound server guild_id=1") != 1 || e.check.count() != 0 {
			t.Errorf("checks %d, logs = %q", e.check.count(), e.logs.all)
		}
		_ = j.stop()
	})
}

// TestLeaveRetry: a failed leave stays pending until the tick; Unknown Guild counts as left.
func TestLeaveRetry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const bound, flaky, gone = 1, 2, 3
		e := newEnv(t, bound)
		e.rest.fail[flaky] = []error{&rest.Error{Response: &http.Response{StatusCode: http.StatusInternalServerError, Status: "500"}}}
		e.rest.fail[gone] = []error{&rest.Error{Code: rest.JSONErrorCodeUnknownGuild, Message: "Unknown Guild"}}
		j := e.start(t)
		e.g.OnEvent(joinEv(flaky, t0))
		e.g.OnEvent(joinEv(gone, t0))
		synctest.Wait()
		h := wantHealth(t, e.g, core.StateDegraded, "Leaving 1 other server")
		if healthtest.Figure(&h, "Servers left") != "1" {
			t.Errorf("health = %s", healthtest.Text(&h))
		}
		e.g.OnEvent(sessionEv()) // a wake
		synctest.Wait()
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{flaky, gone}) {
			t.Errorf("left = %v, want no retry before the tick", got)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{flaky, flaky, gone}) {
			t.Errorf("left = %v, want one retry", got)
		}
		h = wantHealth(t, e.g, core.StateOK, "")
		if healthtest.Figure(&h, "Servers left") != "2" {
			t.Errorf("health = %s", healthtest.Text(&h))
		}
		_ = j.stop()
	})
}

// TestBurst: OnEvent never blocks with the job stopped; 1000 events lose none and leave one
// wake waiting.
func TestBurst(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0)
		for i := range 1000 {
			e.g.OnEvent(joinEv(snowflake.ID(i+1), t0))
		}
		if binding.WakeLen(e.g) != 1 || len(binding.Pending(e.g)) != 1000 {
			t.Fatalf("wakes %d, pending %d", binding.WakeLen(e.g), len(binding.Pending(e.g)))
		}
		j := e.start(t)
		if len(e.rest.left()) != 1000 || binding.WakeLen(e.g) != 0 {
			t.Errorf("left %d, wakes %d", len(e.rest.left()), binding.WakeLen(e.g))
		}
		_ = j.stop()
	})
}

// TestTwoHosts: pending decisions and leaves survive the job's restart; only the job started
// bound requests members.
func TestTwoHosts(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const target, stale = 1, 2
		e := newEnv(t, 0, private(t0))
		e.store.failNext = 1
		e.g.OnEvent(readyEv(stale, t0.Add(-time.Hour)))
		e.g.OnEvent(joinEv(target, t0.Add(3*time.Second)))
		j := e.start(t)
		if ended, _ := j.ended(t); !ended {
			t.Fatal("setup job didn't return the store error")
		}
		j = e.start(t)
		if ended, _ := j.ended(t); !ended || !e.g.Chunk(target) {
			t.Fatal("restarted setup job didn't bind")
		}
		if got := binding.Pending(e.g); !maps.Equal(got, map[snowflake.ID]string{stale: "leave joined_before_check"}) {
			t.Errorf("pending = %v", got)
		}
		if e.chunk.count() != 0 {
			t.Errorf("setup job requested members")
		}
		j = e.start(t)
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{stale}) || e.chunk.count() != 1 {
			t.Errorf("left %v, member requests %d", got, e.chunk.count())
		}
		_ = j.stop()
	})
}

// TestMemberRequest: one request at a time per gateway session; the job's end waits for it at
// most 5 s and doesn't cancel it.
func TestMemberRequest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const bound = 1
		e := newEnv(t, bound)
		e.chunk.block = true
		e.g.OnEvent(sessionEv())
		j := e.start(t)
		e.g.OnEvent(joinEv(bound, t0))
		synctest.Wait()
		e.g.OnEvent(joinEv(bound, t0))
		synctest.Wait()
		if e.chunk.count() != 1 {
			t.Fatalf("member requests = %d, want 1 while one runs", e.chunk.count())
		}
		e.g.OnEvent(sessionEv())
		e.g.OnEvent(joinEv(bound, t0))
		synctest.Wait()
		if e.chunk.count() != 2 {
			t.Fatalf("member requests = %d, want a new one in a new session", e.chunk.count())
		}
		e.g.OnEvent(joinEv(bound, t0)) // due while the second runs
		e.chunk.done(0)
		synctest.Wait()
		if e.chunk.count() != 2 {
			t.Errorf("member requests = %d after the stale one ended", e.chunk.count())
		}
		e.chunk.done(1)
		synctest.Wait()
		if e.chunk.count() != 3 {
			t.Fatalf("member requests = %d, want the due one started", e.chunk.count())
		}
		start := time.Now()
		if err := j.stop(); err != nil {
			t.Errorf("stop = %v", err)
		}
		if waited := time.Since(start); waited != 5*time.Second {
			t.Errorf("job end waited %v, want 5s", waited)
		}
		if err := e.chunk.ctx(2).Err(); err != nil {
			t.Errorf("request context ended with the job: %v", err)
		}
		e.chunk.done(2)
	})
}

// TestMemberRequestEndsBeforeWait: the job's end returns once the request ends.
func TestMemberRequestEndsBeforeWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 1)
		e.chunk.block = true
		e.g.OnEvent(sessionEv())
		j := e.start(t)
		e.g.OnEvent(joinEv(1, t0))
		synctest.Wait()
		start := time.Now()
		j.cancel()
		time.Sleep(time.Second)
		e.chunk.done(0)
		if err := <-j.done; err != nil {
			t.Errorf("job = %v", err)
		}
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("job end waited %v, want 1s", waited)
		}
	})
}

// TestChunkAndBound: Chunk is true for the bound server only, before and after binding, read
// concurrently with the binding; Bound returns ctx's error while unbound.
func TestChunkAndBound(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if got, err := e.g.Bound(ctx); got != 0 || !errors.Is(err, context.Canceled) {
			t.Errorf("Bound = %d, %v", got, err)
		}
		j := e.start(t)
		e.g.OnEvent(joinEv(7, t0.Add(3*time.Second)))
		_ = e.g.Chunk(7) // concurrently with the job's binding
		if ended, _ := j.ended(t); !ended {
			t.Fatal("not bound")
		}
		for id, want := range map[snowflake.ID]bool{0: false, 7: true, 8: false} {
			if e.g.Chunk(id) != want {
				t.Errorf("Chunk(%d) = %v", id, !want)
			}
		}
	})
	b := newEnv(t, 9)
	if !b.g.Chunk(9) || b.g.Chunk(0) || b.g.Chunk(10) {
		t.Error("Chunk of a guard started bound")
	}
}

// TestState: Known needs a READY and, unbound, an answered check.
func TestState(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 0, private(t0))
	if st := e.g.State(); st.Known {
		t.Errorf("State = %+v before READY", st)
	}
	if !binding.Refresh(t.Context(), e.g) {
		t.Fatal("check failed")
	}
	if st := e.g.State(); st.Known {
		t.Errorf("State = %+v before READY", st)
	}
	e.g.OnEvent(sessionEv())
	if st := e.g.State(); st != (binding.State{Known: true}) {
		t.Errorf("State = %+v", st)
	}
}

// TestNewGuardDeps: a missing dependency is refused.
func TestNewGuardDeps(t *testing.T) {
	t.Parallel()
	if _, err := binding.NewGuard(binding.GuardDeps{}); err == nil {
		t.Error("NewGuard without dependencies succeeded")
	}
}

// TestOtherWriterWon: Bind returns another writer's binding; the guard binds to it and leaves
// the joined server.
func TestOtherWriterWon(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		e.store.stored = 8
		j := e.start(t)
		e.g.OnEvent(joinEv(5, t0.Add(3*time.Second)))
		if ended, _ := j.ended(t); !ended || !e.g.Chunk(8) || e.g.Chunk(5) {
			t.Fatal("not bound to the stored server")
		}
		if got := binding.Pending(e.g); !maps.Equal(got, map[snowflake.ID]string{5: "leave other_server"}) {
			t.Errorf("pending = %v", got)
		}
	})
}

// TestLeaveSkipsReadded: a server re-added while the leave list is walked isn't left, and binds.
func TestLeaveSkipsReadded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		e.g.OnEvent(readyEv(1, t0.Add(-time.Hour)))
		e.g.OnEvent(readyEv(2, t0.Add(-time.Hour)))
		gate := make(chan struct{})
		e.rest.gate[1] = gate
		j := e.start(t) // leaving 1, 2 next in the list
		e.g.OnEvent(joinEv(2, t0.Add(10*time.Second)))
		close(gate)
		if ended, err := j.ended(t); !ended || err != nil || !e.g.Chunk(2) {
			t.Fatalf("re-added server not bound: ended %v, %v; logs %q", ended, err, e.logs.all)
		}
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{1}) {
			t.Errorf("left = %v, want 1 only", got)
		}
	})
}

// TestCheckGapRestartsRun: answered checks more than 90 s apart start a new run, so a server
// joined in the gap is left.
func TestCheckGapRestartsRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0), private(t0.Add(200*time.Second)), private(t0.Add(300*time.Second)))
		e.g.OnEvent(readyEv(1, t0.Add(-time.Hour)))
		gate := make(chan struct{})
		e.rest.gate[1] = gate
		j := e.start(t)
		time.Sleep(3 * time.Minute) // the job is stuck in a leave
		close(gate)
		synctest.Wait()
		if e.check.count() != 2 {
			t.Fatalf("checks = %d, want 2", e.check.count())
		}
		e.g.OnEvent(joinEv(2, t0.Add(100*time.Second)))
		synctest.Wait()
		if e.logs.count("guild_id=2 guild_name=server 2 reason=joined_before_check") != 1 {
			t.Errorf("logs = %q", e.logs.all)
		}
		e.g.OnEvent(joinEv(3, t0.Add(203*time.Second)))
		if ended, _ := j.ended(t); !ended || !e.g.Chunk(3) {
			t.Errorf("join after the new run's start not bound; logs = %q", e.logs.all)
		}
	})
}

// TestLongLeaveBacklog: while unbound, checks fall due between leaves, so a backlog longer than
// the gap keeps the run of answered checks.
func TestLongLeaveBacklog(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		e.check.clockFrom = time.Now()
		e.rest.delay = 5 * time.Second
		for i := range 50 {
			e.g.OnEvent(readyEv(snowflake.ID(i+1), t0.Add(-time.Hour)))
		}
		j := e.start(t)
		time.Sleep(232 * time.Second)
		synctest.Wait()
		if len(e.rest.left()) != 46 || e.check.count() != 4 {
			t.Errorf("after 232 s: left %d, checks %d; want 46, 4", len(e.rest.left()), e.check.count())
		}
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if len(e.rest.left()) != 50 {
			t.Fatalf("left %d", len(e.rest.left()))
		}
		e.g.OnEvent(joinEv(100, t0.Add(10*time.Second)))
		if ended, _ := j.ended(t); !ended || !e.g.Chunk(100) {
			t.Errorf("run broken by the backlog; logs = %q", e.logs.all)
		}
	})
}

// TestLeaveDuringFreshCheck: a GuildLeave during the fresh check drops the decision.
func TestLeaveDuringFreshCheck(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		e.check.onCall = func(n int) {
			if n == 2 {
				e.g.OnEvent(leaveEv(5))
			}
		}
		j := e.start(t)
		e.g.OnEvent(joinEv(5, t0.Add(3*time.Second)))
		synctest.Wait()
		if len(e.store.calls()) != 0 || len(e.rest.left()) != 0 || len(binding.Pending(e.g)) != 0 || e.g.Chunk(5) {
			t.Errorf("binds %v, left %v, pending %v", e.store.calls(), e.rest.left(), binding.Pending(e.g))
		}
		_ = j.stop()
	})
}

// TestGuildAvailable: GuildAvailable of a server the guard has no entry for counts as a join;
// of one it has, changes nothing.
func TestGuildAvailable(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		e.g.OnEvent(readyEv(6, t0.Add(-time.Hour)))
		e.g.OnEvent(availableEv(6, t0.Add(time.Hour))) // known: the READY's entry stays
		j := e.start(t)
		e.g.OnEvent(availableEv(5, t0.Add(-time.Hour)))
		synctest.Wait()
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{5, 6}) || e.g.Chunk(6) {
			t.Errorf("left = %v; logs = %q", got, e.logs.all)
		}
		_ = j.stop()
	})
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 1)
		j := e.start(t)
		e.g.OnEvent(availableEv(2, t0))
		synctest.Wait()
		if got := e.rest.left(); !slices.Equal(got, []snowflake.ID{2}) || e.logs.count("reason=other_server") != 1 {
			t.Errorf("bound: left = %v; logs = %q", got, e.logs.all)
		}
		_ = j.stop()
	})
}

// TestBoundLeaveStalesRequest: the bound server's GuildLeave marks the running member request
// stale, so a re-add requests the members again.
func TestBoundLeaveStalesRequest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 1)
		e.chunk.block = true
		e.g.OnEvent(sessionEv())
		j := e.start(t)
		e.g.OnEvent(joinEv(1, t0))
		synctest.Wait()
		e.g.OnEvent(leaveEv(1))
		e.g.OnEvent(joinEv(1, t0))
		synctest.Wait()
		if e.chunk.count() != 2 {
			t.Errorf("member requests = %d, want a second after the re-add", e.chunk.count())
		}
		e.chunk.done(0)
		e.chunk.done(1)
		_ = j.stop()
	})
}

// TestCancelledCheck: a check cut by the job's end is no failed check: privateSince stays and
// nothing is marked check_failed.
func TestCancelledCheck(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0), private(t0), private(t0.Add(30*time.Second)))
		var j *job
		e.check.onCall = func(n int) {
			if n == 2 {
				j.cancel()
			}
		}
		j = e.start(t)
		e.g.OnEvent(joinEv(5, t0.Add(3*time.Second)))
		if err := <-j.done; err != nil {
			t.Fatalf("job = %v", err)
		}
		if got := binding.Pending(e.g); !maps.Equal(got, map[snowflake.ID]string{5: "decision"}) || e.logs.count("check") != 0 {
			t.Errorf("pending %v, logs %q", got, e.logs.all)
		}
		j = e.start(t)
		if ended, _ := j.ended(t); !ended || !e.g.Chunk(5) {
			t.Errorf("privateSince lost; logs = %q", e.logs.all)
		}
	})
}

// TestBindCancelled: a Bind cut by the job's end isn't the job's error; the server stays pending.
func TestBindCancelled(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		var j *job
		e.store.onBind = func() { j.cancel() }
		j = e.start(t)
		e.g.OnEvent(joinEv(5, t0.Add(3*time.Second)))
		if err := <-j.done; err != nil {
			t.Errorf("job = %v, want nil", err)
		}
		if got := binding.Pending(e.g); !maps.Equal(got, map[snowflake.ID]string{5: "decision"}) {
			t.Errorf("pending = %v", got)
		}
	})
}

// TestPublicThenFailed: public_bot only when the last check answered public.
func TestPublicThenFailed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, public(t0), failed())
		j := e.start(t)
		time.Sleep(time.Minute)
		synctest.Wait()
		e.g.OnEvent(joinEv(5, t0.Add(time.Hour)))
		synctest.Wait()
		if e.logs.count("reason=joined_before_check") != 1 || e.logs.count("reason=public_bot") != 0 {
			t.Errorf("logs = %q", e.logs.all)
		}
		_ = j.stop()
	})
}

// TestCacheGoneNotCounted: Unknown Guild for a server marked from the caches at the bind isn't
// counted as left.
func TestCacheGoneNotCounted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0))
		e.caches.guilds = []discord.CacheGuild{guild(20, t0.Add(-time.Hour))}
		e.rest.fail[20] = []error{&rest.Error{Code: rest.JSONErrorCodeUnknownGuild, Message: "Unknown Guild"}}
		j := e.start(t)
		e.g.OnEvent(joinEv(10, t0.Add(3*time.Second)))
		if ended, _ := j.ended(t); !ended {
			t.Fatal("not bound")
		}
		j = e.start(t)
		h := wantHealth(t, e.g, core.StateOK, "")
		if healthtest.Figure(&h, "Servers left") != "0" || e.logs.count("binding: left server") != 0 || len(e.rest.left()) != 1 {
			t.Errorf("fields %s, left %v, logs %q", healthtest.Text(&h), e.rest.left(), e.logs.all)
		}
		_ = j.stop()
	})
}

// TestFreshCheckAfterJump: a fresh check that starts a new run after a clock jump (served on a
// wake before the tick) leaves a join from before the new run.
func TestFreshCheckAfterJump(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, private(t0), private(t0.Add(10*time.Minute)))
		j := e.start(t)
		e.jump.Store(int64(10 * time.Minute))
		e.g.OnEvent(joinEv(5, t0.Add(30*time.Second)))
		synctest.Wait()
		if e.check.count() != 2 || len(e.store.calls()) != 0 || e.logs.count("guild_id=5 guild_name=server 5 reason=joined_before_check") != 1 {
			t.Errorf("checks %d, binds %v, logs %q", e.check.count(), e.store.calls(), e.logs.all)
		}
		_ = j.stop()
	})
}

// TestCheckFailing: the first failed check of a run is a warning, later ones aren't; health
// names the failure while checks fail.
func TestCheckFailing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, 0, failed(), failed(), private(t0.Add(2*time.Minute)), failed())
		j := e.start(t)
		time.Sleep(time.Minute)
		synctest.Wait()
		if e.logs.count("WARN binding: application check failed") != 1 || e.logs.count("DEBUG binding: application check failed") != 1 {
			t.Errorf("logs = %q", e.logs.all)
		}
		wantHealth(t, e.g, core.StateDegraded, "Discord doesn't answer the check of the application")
		time.Sleep(time.Minute)
		synctest.Wait()
		wantHealth(t, e.g, core.StateDegraded, "Not in a server yet. Add the bot to yours")
		time.Sleep(time.Minute)
		synctest.Wait()
		if e.logs.count("WARN binding: application check failed") != 2 {
			t.Errorf("logs = %q", e.logs.all)
		}
		_ = j.stop()
	})
}
