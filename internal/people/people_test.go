package people_test

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/people"
)

const guild snowflake.ID = 100

func ptr[T any](v T) *T { return &v }

// members is a fake member cache of the test guild, iterated in insertion order.
type members struct {
	all  []discord.Member
	byID map[snowflake.ID]int // index in all
}

func newMembers(ms ...discord.Member) *members {
	c := &members{all: ms, byID: make(map[snowflake.ID]int, len(ms))}
	for i := range ms {
		c.byID[ms[i].User.ID] = i
	}
	return c
}

func (c *members) Member(guildID, userID snowflake.ID) (discord.Member, bool) {
	i, ok := c.byID[userID]
	if guildID != guild || !ok {
		return discord.Member{}, false
	}
	return c.all[i], true
}

func (c *members) Members(guildID snowflake.ID) iter.Seq[discord.Member] {
	return func(yield func(discord.Member) bool) {
		if guildID != guild {
			return
		}
		for i := range c.all {
			if !yield(c.all[i]) {
				return
			}
		}
	}
}

// unknownUser is Discord's 404 Unknown User, as disgo returns it.
func unknownUser() error {
	return &rest.Error{
		Response: &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found"},
		Code:     rest.JSONErrorCodeUnknownUser, Message: "Unknown User",
	}
}

var errDiscordDown = errors.New("502 Bad Gateway")

// users is a fake GET /users/{id}: a user it holds, an error set for the ID, else Unknown
// User. With gate set, every call reports itself on started and waits for a receive on gate
// (or its context); it counts the calls in flight and the most at once.
type users struct {
	mu       sync.Mutex
	known    map[snowflake.ID]discord.User
	errs     map[snowflake.ID]error
	panics   map[snowflake.ID]bool
	calls    []snowflake.ID
	gate     chan struct{}
	started  chan snowflake.ID
	inFlight int
	most     int
}

func newUsers(us ...discord.User) *users {
	f := &users{known: map[snowflake.ID]discord.User{}, errs: map[snowflake.ID]error{}, panics: map[snowflake.ID]bool{}}
	for _, u := range us {
		f.known[u.ID] = u
	}
	return f
}

// gated makes calls wait for a receive on the returned channel; each reports on started.
func (f *users) gated() (gate chan struct{}, started chan snowflake.ID) {
	f.gate, f.started = make(chan struct{}), make(chan snowflake.ID, 100)
	return f.gate, f.started
}

func (f *users) GetUser(id snowflake.ID, opts ...rest.RequestOpt) (*discord.User, error) {
	ctx := discordtest.RequestContext(opts)
	if ctx == nil {
		return nil, errors.New("no context")
	}
	f.mu.Lock()
	f.calls = append(f.calls, id)
	f.inFlight++
	f.most = max(f.most, f.inFlight)
	gate, started := f.gate, f.started
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inFlight--
		f.mu.Unlock()
	}()
	if gate != nil {
		started <- id
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panics[id] {
		panic("fake GetUser panicked") //nolint:forbidigo // the panic is what the test sends
	}
	if err := f.errs[id]; err != nil {
		return nil, err
	}
	if u, ok := f.known[id]; ok {
		return &u, nil
	}
	return nil, unknownUser()
}

func (f *users) callsSoFar() []snowflake.ID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// clock is a fake clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newResolver(tb testing.TB, ms *members, us *users, c *clock) *people.Resolver {
	tb.Helper()
	r, err := people.New(people.Deps{Log: slog.New(slog.DiscardHandler), Now: c.Now, GuildID: guild, Members: ms, REST: us})
	if err != nil {
		tb.Fatal(err)
	}
	return r
}

func TestNewRefusesMissing(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	for _, d := range []people.Deps{
		{GuildID: guild, Members: newMembers(), REST: newUsers()},
		{Log: log, Members: newMembers(), REST: newUsers()},
		{Log: log, GuildID: guild, REST: newUsers()},
		{Log: log, GuildID: guild, Members: newMembers()},
	} {
		if _, err := people.New(d); err == nil {
			t.Errorf("New(%+v) succeeded", d)
		}
	}
}

// TestResolveSources: the member cache first, then a hint, then an earlier lookup, then
// Discord; a hint without a name is no hint; 0 and repeats skipped; names and avatars as the
// app shows them.
func TestResolveSources(t *testing.T) {
	t.Parallel()
	ms := newMembers(
		discord.Member{User: discord.User{ID: 1, Username: "ann", GlobalName: ptr("Ann"), Avatar: ptr("ua")}, Nick: ptr("Annie"), Avatar: ptr("ga")},
		discord.Member{User: discord.User{ID: 2, Username: "bob", GlobalName: ptr("Bob"), Avatar: ptr("ub")}, Nick: ptr("")},
		discord.Member{User: discord.User{ID: 3, Username: "cy", GlobalName: ptr("")}},
	)
	us := newUsers(
		discord.User{ID: 1, Username: "discord-ann"},
		discord.User{ID: 4, Username: "dee", Avatar: ptr("ud")},
		discord.User{ID: 5, Username: "eve", GlobalName: ptr("Eve")},
		discord.User{ID: 6, Username: "fay"},
	)
	r := newResolver(t, ms, us, newClock())
	r.Resolve(t.Context(), []snowflake.ID{6}, nil) // an earlier lookup
	hints := map[snowflake.ID]people.Person{
		1: {Name: "stale ann"},
		4: {Name: "recorded dee", Avatar: "avatars/4/old"},
		5: {Name: ""},
		6: {Name: "recorded fay"},
	}
	got := r.Resolve(t.Context(), []snowflake.ID{1, 2, 3, 4, 5, 6, 7, 0, 1, 7}, hints)
	want := map[snowflake.ID]people.Person{
		1: {ID: 1, Name: "Annie", Avatar: "guilds/100/users/1/avatars/ga"},
		2: {ID: 2, Name: "Bob", Avatar: "avatars/2/ub"},
		3: {ID: 3, Name: "cy"},
		4: {ID: 4, Name: "recorded dee", Avatar: "avatars/4/old", Left: true},
		5: {ID: 5, Name: "Eve", Left: true},
		6: {ID: 6, Name: "recorded fay", Left: true},
		7: {ID: 7, Left: true},
	}
	if len(got) != len(want) {
		t.Errorf("got %d people, want %d: %+v", len(got), len(want), got)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%d: %+v, want %+v", id, got[id], w)
		}
	}
	calls := us.callsSoFar()
	slices.Sort(calls)
	if !slices.Equal(calls, []snowflake.ID{5, 6, 7}) {
		t.Errorf("lookups %v, want 5, 6 and 7 once each", calls)
	}
	if len(r.Resolve(t.Context(), nil, nil)) != 0 {
		t.Error("no ids gave people")
	}
}

// TestResolveCache: a found user is kept for an hour, Unknown User for an hour, another failure
// for a minute; each is asked again once its entry expires.
func TestResolveCache(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		ttl  time.Duration
		want people.Person
	}{
		{"found", nil, time.Hour, people.Person{ID: 9, Name: "nia", Left: true}},
		{"unknown user", unknownUser(), time.Hour, people.Person{ID: 9, Left: true}},
		{"other failure", errDiscordDown, time.Minute, people.Person{ID: 9, Left: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			us := newUsers(discord.User{ID: 9, Username: "nia"})
			if tt.err != nil {
				us.errs[9] = tt.err
			}
			c := newClock()
			r := newResolver(t, newMembers(), us, c)
			ids := []snowflake.ID{9}
			if got := r.Resolve(t.Context(), ids, nil)[9]; got != tt.want {
				t.Errorf("first: %+v, want %+v", got, tt.want)
			}
			c.Add(tt.ttl - time.Second)
			if got := r.Resolve(t.Context(), ids, nil)[9]; got != tt.want || len(us.callsSoFar()) != 1 {
				t.Errorf("cached: %+v after %d lookups", got, len(us.callsSoFar()))
			}
			c.Add(time.Second)
			r.Resolve(t.Context(), ids, nil)
			if n := len(us.callsSoFar()); n != 2 {
				t.Errorf("after expiry: %d lookups, want 2", n)
			}
		})
	}
}

// TestResolveLookupCap: one call asks Discord about the first 10 unknown IDs only; the rest
// come back unnamed and aren't cached, so the next call asks about them.
func TestResolveLookupCap(t *testing.T) {
	t.Parallel()
	var ids []snowflake.ID
	us := newUsers()
	for id := snowflake.ID(1); id <= 15; id++ {
		ids = append(ids, id)
		us.known[id] = discord.User{ID: id, Username: "u" + id.String()}
	}
	r := newResolver(t, newMembers(), us, newClock())
	got := r.Resolve(t.Context(), ids, nil)
	calls := us.callsSoFar()
	slices.Sort(calls)
	if !slices.Equal(calls, ids[:people.MaxLookups]) {
		t.Errorf("lookups %v, want the first %d", calls, people.MaxLookups)
	}
	for _, id := range ids {
		named := got[id].Name != ""
		if named != (id <= people.MaxLookups) {
			t.Errorf("%d: %+v", id, got[id])
		}
	}
	if people.CacheLen(r) != people.MaxLookups {
		t.Errorf("cached %d, want %d", people.CacheLen(r), people.MaxLookups)
	}
	got = r.Resolve(t.Context(), ids, nil)
	if n := len(us.callsSoFar()); n != 15 || got[15].Name != "u15" {
		t.Errorf("second call: %d lookups in all, 15 = %+v", n, got[15])
	}
}

// TestResolveInFlight: one lookup sends at a time across concurrent calls (disgo serialises the
// route on one bucket anyway).
func TestResolveInFlight(t *testing.T) {
	t.Parallel()
	us := newUsers()
	for id := snowflake.ID(1); id <= 10; id++ {
		us.known[id] = discord.User{ID: id, Username: "u" + id.String()}
	}
	gate, started := us.gated()
	r := newResolver(t, newMembers(), us, newClock())
	people.SetBudget(r, func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
		return context.WithCancel(ctx) // no budget: the gate decides
	})
	var wg sync.WaitGroup
	results := make([]map[snowflake.ID]people.Person, 2)
	for i, ids := range [][]snowflake.ID{{1, 2, 3, 4, 5}, {6, 7, 8, 9, 10}} {
		wg.Go(func() { results[i] = r.Resolve(t.Context(), ids, nil) })
	}
	// One starts; each release lets the next start, until all ten have run.
	<-started
	for range 9 {
		gate <- struct{}{}
		<-started
	}
	gate <- struct{}{}
	wg.Wait()
	us.mu.Lock()
	most := us.most
	us.mu.Unlock()
	if most != 1 {
		t.Errorf("at most %d in flight, want 1", most)
	}
	for _, res := range results {
		for id, p := range res {
			if p.Name != "u"+id.String() {
				t.Errorf("%d: %+v", id, p)
			}
		}
	}
}

// TestResolveOneLookupPerUser: a call asking about a user another call is looking up waits for
// that lookup instead of asking again.
func TestResolveOneLookupPerUser(t *testing.T) {
	t.Parallel()
	us := newUsers(discord.User{ID: 7, Username: "gil"})
	gate, started := us.gated()
	r := newResolver(t, newMembers(), us, newClock())
	people.SetBudget(r, func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
		return context.WithCancel(ctx)
	})
	joined := make(chan snowflake.ID, 2)
	people.SetJoined(r, func(id snowflake.ID) { joined <- id })
	var wg sync.WaitGroup
	results := make([]people.Person, 2)
	wg.Go(func() { results[0] = r.Resolve(t.Context(), []snowflake.ID{7}, nil)[7] })
	<-started
	<-joined
	wg.Go(func() { results[1] = r.Resolve(t.Context(), []snowflake.ID{7}, nil)[7] })
	<-joined
	gate <- struct{}{}
	wg.Wait()
	want := people.Person{ID: 7, Name: "gil", Left: true}
	if results[0] != want || results[1] != want {
		t.Errorf("results %+v, want %+v twice", results, want)
	}
	if n := len(us.callsSoFar()); n != 1 {
		t.Errorf("%d lookups, want 1", n)
	}
}

// manualBudgets makes each call's budget a context the test ends: the n-th call's cancel
// arrives on the returned channel.
func manualBudgets(tb testing.TB, r *people.Resolver) <-chan context.CancelFunc {
	tb.Helper()
	ends := make(chan context.CancelFunc, 10)
	people.SetBudget(r, func(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
		if d != time.Second {
			tb.Errorf("budget %v, want 1s", d)
		}
		ctx, end := context.WithCancel(ctx)
		ends <- end
		return ctx, end
	})
	return ends
}

// hooks reports each hook's user on its channel.
func hooks(r *people.Resolver) (joined, answered, fetched <-chan snowflake.ID) {
	j, a, f := make(chan snowflake.ID, 20), make(chan snowflake.ID, 20), make(chan snowflake.ID, 20)
	people.SetJoined(r, func(id snowflake.ID) { j <- id })
	people.SetAnswered(r, func(id snowflake.ID) { a <- id })
	people.SetFetched(r, func(id snowflake.ID) { f <- id })
	return j, a, f
}

// TestResolveBudget: when the budget ends, the call returns what it has and the rest unnamed;
// the lookups it stopped waiting for run on and land in the cache.
func TestResolveBudget(t *testing.T) {
	t.Parallel()
	us := newUsers(discord.User{ID: 1, Username: "ann"}, discord.User{ID: 2, Username: "bob"}, discord.User{ID: 3, Username: "cy"})
	gate, started := us.gated()
	r := newResolver(t, newMembers(), us, newClock())
	ends := manualBudgets(t, r)
	_, answered, fetched := hooks(r)
	done := make(chan map[snowflake.ID]people.Person)
	go func() { done <- r.Resolve(t.Context(), []snowflake.ID{1, 2, 3}, nil) }()
	end := <-ends
	<-started
	gate <- struct{}{} // the first lookup answers
	named := <-answered
	<-started // the next takes the slot
	end()     // the budget runs out with one lookup sending and one waiting
	got := <-done
	names := map[snowflake.ID]string{1: "ann", 2: "bob", 3: "cy"}
	for _, id := range []snowflake.ID{1, 2, 3} {
		want := people.Person{ID: id, Left: true}
		if id == named {
			want.Name = names[id]
		}
		if got[id] != want {
			t.Errorf("%d: %+v, want %+v", id, got[id], want)
		}
	}
	gate <- struct{}{}
	<-started
	gate <- struct{}{}
	for range 3 {
		<-fetched
	}
	got = r.Resolve(t.Context(), []snowflake.ID{1, 2, 3}, nil)
	for id, name := range names {
		if got[id].Name != name {
			t.Errorf("after the lookups ended, %d: %+v", id, got[id])
		}
	}
	if n := len(us.callsSoFar()); n != 3 {
		t.Errorf("%d lookups, want 3", n)
	}
}

// TestResolveBudgetWaitingForSlot: a call whose budget ends while its lookup waits for the slot
// returns it unnamed; the lookup runs once the slot frees, and the next call finds its answer.
func TestResolveBudgetWaitingForSlot(t *testing.T) {
	t.Parallel()
	us := newUsers(discord.User{ID: 1, Username: "ann"}, discord.User{ID: 3, Username: "cy"})
	gate, started := us.gated()
	r := newResolver(t, newMembers(), us, newClock())
	ends := manualBudgets(t, r)
	joined, _, fetched := hooks(r)
	holding := make(chan map[snowflake.ID]people.Person)
	go func() { holding <- r.Resolve(t.Context(), []snowflake.ID{1}, nil) }()
	endHolding := <-ends
	<-started // the slot taken
	<-joined
	waiting := make(chan map[snowflake.ID]people.Person)
	go func() { waiting <- r.Resolve(t.Context(), []snowflake.ID{3}, nil) }()
	endWaiting := <-ends
	<-joined // 3's lookup waits for the slot
	endWaiting()
	if got := (<-waiting)[3]; got != (people.Person{ID: 3, Left: true}) {
		t.Errorf("waiting call: %+v, want 3 unnamed", got)
	}
	gate <- struct{}{}
	if got := (<-holding)[1]; got.Name != "ann" {
		t.Errorf("holding call: %+v", got)
	}
	endHolding()
	<-started // 3's lookup got the slot
	gate <- struct{}{}
	<-fetched
	<-fetched
	if got := r.Resolve(t.Context(), []snowflake.ID{3}, nil)[3]; got.Name != "cy" {
		t.Errorf("next call: %+v", got)
	}
	if n := len(us.callsSoFar()); n != 2 {
		t.Errorf("%d lookups, want 2", n)
	}
}

// TestResolvePendingCap: at most 32 lookups are in progress; a call past that starts none and
// returns those users unnamed, and they are never asked about.
func TestResolvePendingCap(t *testing.T) {
	t.Parallel()
	us := newUsers()
	for id := snowflake.ID(1); id <= 40; id++ {
		us.known[id] = discord.User{ID: id, Username: "u" + id.String()}
	}
	gate, started := us.gated()
	r := newResolver(t, newMembers(), us, newClock())
	ends := manualBudgets(t, r)
	joined, _, fetched := hooks(r)
	results := make(chan map[snowflake.ID]people.Person, 4)
	cancels := make([]context.CancelFunc, 0, 4)
	for call := range 4 {
		ids := make([]snowflake.ID, 0, 10)
		for i := range 10 {
			ids = append(ids, snowflake.ID(call*10+i+1))
		}
		go func() { results <- r.Resolve(t.Context(), ids, nil) }()
		cancels = append(cancels, <-ends)
		for range min(10, 32-call*10) {
			<-joined
		}
	}
	for _, end := range cancels {
		end()
	}
	for range 4 {
		got := <-results
		for id, p := range got {
			if id > 32 && p != (people.Person{ID: id, Left: true}) {
				t.Errorf("%d past the cap: %+v", id, p)
			}
		}
	}
	for range 32 {
		<-started
		gate <- struct{}{}
	}
	for range 32 {
		<-fetched
	}
	calls := us.callsSoFar()
	slices.Sort(calls)
	want := make([]snowflake.ID, 0, 32)
	for id := snowflake.ID(1); id <= 32; id++ {
		want = append(want, id)
	}
	if !slices.Equal(calls, want) {
		t.Errorf("lookups %v, want 1 to 32", calls)
	}
	if n := len(joined); n != 0 {
		t.Errorf("%d more lookups joined past the cap", n)
	}
}

// TestResolveJoinerOutlivesFirstCaller: the first caller's budget ending doesn't end the
// lookup; a later caller joining it gets the answer.
func TestResolveJoinerOutlivesFirstCaller(t *testing.T) {
	t.Parallel()
	us := newUsers(discord.User{ID: 7, Username: "gil"})
	gate, started := us.gated()
	r := newResolver(t, newMembers(), us, newClock())
	ends := manualBudgets(t, r)
	joined, _, fetched := hooks(r)
	first := make(chan people.Person)
	go func() { first <- r.Resolve(t.Context(), []snowflake.ID{7}, nil)[7] }()
	endFirst := <-ends
	<-started
	<-joined
	endFirst()
	if got := <-first; got.Name != "" {
		t.Errorf("first caller: %+v, want unnamed", got)
	}
	second := make(chan people.Person)
	go func() { second <- r.Resolve(t.Context(), []snowflake.ID{7}, nil)[7] }()
	<-ends
	<-joined
	gate <- struct{}{}
	if got := <-second; got != (people.Person{ID: 7, Name: "gil", Left: true}) {
		t.Errorf("joiner: %+v", got)
	}
	<-fetched
	if n := len(us.callsSoFar()); n != 1 {
		t.Errorf("%d lookups, want 1", n)
	}
}

// TestResolveBucketFull: disgo refusing at once because its bucket won't reset in time logs one
// record (no warning per user), caches nothing, and starts no lookup for 5 s.
func TestResolveBucketFull(t *testing.T) {
	t.Parallel()
	us := newUsers(discord.User{ID: 1, Username: "ann"}, discord.User{ID: 2, Username: "bob"}, discord.User{ID: 3, Username: "cy"})
	us.errs[1], us.errs[2] = context.DeadlineExceeded, context.DeadlineExceeded
	c := newClock()
	l := &records{}
	r, err := people.New(people.Deps{Log: slog.New(l), Now: c.Now, GuildID: guild, Members: newMembers(), REST: us})
	if err != nil {
		t.Fatal(err)
	}
	got := r.Resolve(t.Context(), []snowflake.ID{1, 2}, nil)
	if got[1].Name != "" || got[2].Name != "" || people.CacheLen(r) != 0 {
		t.Errorf("%+v, cached %d", got, people.CacheLen(r))
	}
	if l.count(slog.LevelInfo, "user lookups backing off") != 1 || l.count(slog.LevelWarn, "") != 0 {
		t.Errorf("logs %v", l.all())
	}
	before := len(us.callsSoFar())
	c.Add(5*time.Second - time.Nanosecond)
	if got := r.Resolve(t.Context(), []snowflake.ID{3}, nil)[3]; got.Name != "" || len(us.callsSoFar()) != before {
		t.Errorf("during the backoff: %+v after %d lookups", got, len(us.callsSoFar()))
	}
	c.Add(time.Nanosecond)
	if got := r.Resolve(t.Context(), []snowflake.ID{3}, nil)[3]; got.Name != "cy" {
		t.Errorf("after the backoff: %+v", got)
	}
}

// TestResolvePanic: a lookup that panics is logged, caches nothing and is tried again.
func TestResolvePanic(t *testing.T) {
	t.Parallel()
	us := newUsers(discord.User{ID: 1, Username: "ann"})
	us.panics[1] = true
	l := &records{}
	r, err := people.New(people.Deps{Log: slog.New(l), Now: newClock().Now, GuildID: guild, Members: newMembers(), REST: us})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Resolve(t.Context(), []snowflake.ID{1}, nil)[1]; got.Name != "" || people.CacheLen(r) != 0 {
		t.Errorf("%+v, cached %d", got, people.CacheLen(r))
	}
	if l.count(slog.LevelError, "look up user panicked") != 1 {
		t.Errorf("logs %v", l.all())
	}
	us.mu.Lock()
	us.panics[1] = false
	us.mu.Unlock()
	if got := r.Resolve(t.Context(), []snowflake.ID{1}, nil)[1]; got.Name != "ann" {
		t.Errorf("retry: %+v", got)
	}
}

// TestResolveHintBeforeCache: a hint wins over an earlier lookup; without one the lookup's
// answer is used, and Discord isn't asked again.
func TestResolveHintBeforeCache(t *testing.T) {
	t.Parallel()
	us := newUsers(discord.User{ID: 6, Username: "fay"})
	r := newResolver(t, newMembers(), us, newClock())
	r.Resolve(t.Context(), []snowflake.ID{6}, nil)
	hinted := r.Resolve(t.Context(), []snowflake.ID{6}, map[snowflake.ID]people.Person{6: {Name: "recorded fay"}})[6]
	plain := r.Resolve(t.Context(), []snowflake.ID{6}, nil)[6]
	if hinted.Name != "recorded fay" || plain.Name != "fay" || len(us.callsSoFar()) != 1 {
		t.Errorf("hinted %+v, plain %+v, %d lookups", hinted, plain, len(us.callsSoFar()))
	}
}

// records is a slog handler keeping every record's level and message.
type records struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (h *records) Enabled(context.Context, slog.Level) bool { return true }
func (h *records) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.recs = append(h.recs, r)
	return nil
}
func (h *records) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *records) WithGroup(string) slog.Handler      { return h }

// count is how many records have level and msg ("" any message).
func (h *records) count(level slog.Level, msg string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for i := range h.recs {
		if r := &h.recs[i]; r.Level == level && (msg == "" || r.Message == msg) {
			n++
		}
	}
	return n
}

func (h *records) all() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, 0, len(h.recs))
	for i := range h.recs {
		out = append(out, h.recs[i].Level.String()+" "+h.recs[i].Message)
	}
	return out
}

// TestResolve429RealClient: a 429 without a bucket header, which disgo retries back to back up
// to its retry limit, starts the backoff: only the first lookup sends, the other users aren't
// asked about, nothing is cached, and one record says so.
func TestResolve429RealClient(t *testing.T) {
	t.Parallel()
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("X-RateLimit-Global", "true")
		w.Header().Set("Retry-After", "5")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"You are being rate limited.","retry_after":5,"global":true}`))
	}))
	t.Cleanup(srv.Close)
	client := rest.NewClient("test-token", rest.WithURL(srv.URL+"/api/v10"), rest.WithLogger(slog.New(slog.DiscardHandler)))
	t.Cleanup(func() { client.Close(t.Context()) })
	l := &records{}
	c := newClock()
	r, err := people.New(people.Deps{Log: slog.New(l), Now: c.Now, GuildID: guild, Members: newMembers(), REST: rest.New(client)})
	if err != nil {
		t.Fatal(err)
	}
	ids := []snowflake.ID{1, 2, 3, 4, 5}
	people.SetBudget(r, func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
		return context.WithCancel(ctx) // wait for every lookup to end
	})
	got := r.Resolve(t.Context(), ids, nil)
	for _, id := range ids {
		if got[id] != (people.Person{ID: id, Left: true}) {
			t.Errorf("%d: %+v", id, got[id])
		}
	}
	if n, most := requests.Load(), int64(client.RateLimiter().MaxRetries()); n > most {
		t.Errorf("%d requests, want at most %d (one lookup's retries)", n, most)
	}
	if people.CacheLen(r) != 0 || l.count(slog.LevelInfo, "user lookups backing off") != 1 || l.count(slog.LevelWarn, "") != 0 {
		t.Errorf("cached %d, logs %v", people.CacheLen(r), l.all())
	}
	before := requests.Load()
	r.Resolve(t.Context(), ids, nil)
	if requests.Load() != before {
		t.Errorf("%d requests during the backoff", requests.Load()-before)
	}
}
