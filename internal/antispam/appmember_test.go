package antispam

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
)

// The member of a user-installed app's owner, fetched by the action (ADR 0014 G2), when
// Discord stalls, pauses or shuts down. These run the module on fakes inside a synctest bubble.

// appOwned is message n posted in channelID through an app user installed and clicked.
func appOwned(n int, user, channelID snowflake.ID) discord.Message {
	return appMessage(n, channelID, spamText, user, owners{discord.ApplicationIntegrationTypeUserInstall: user})
}

// stepApp sends message n of user's app to the honeypot through the chain step.
func stepApp(tb testing.TB, m *Module, n int, user snowflake.ID) {
	tb.Helper()
	ev := discordtest.GuildMessage(nil, appOwned(n, user, honeypotCh))
	if _, err := m.OnMessage(tb.Context(), &core.Message{Event: ev}); err != nil {
		tb.Fatal(err)
	}
}

// fetchGate is GetMember held until opened: then a 10007 for every user (none is in the
// server). A fetch whose context ends first fails with its error. It counts the fetches in
// flight, the most at once, and the users whose fetch gave up, when and after how long.
type fetchGate struct {
	open chan struct{}

	mu       sync.Mutex
	inFlight int
	most     int
	gaveUp   []snowflake.ID
	at       []time.Time
	held     []time.Duration
}

func newFetchGate() *fetchGate { return &fetchGate{open: make(chan struct{})} }

func (g *fetchGate) fetch(ctx context.Context, user snowflake.ID) (*discord.Member, error) {
	g.mu.Lock()
	g.inFlight++
	g.most = max(g.most, g.inFlight)
	g.mu.Unlock()
	start := time.Now()
	defer func() {
		g.mu.Lock()
		g.inFlight--
		g.mu.Unlock()
	}()
	select {
	case <-g.open:
		return nil, discordtest.ErrUnknownMember
	case <-ctx.Done():
		g.mu.Lock()
		g.gaveUp = append(g.gaveUp, user)
		g.at = append(g.at, time.Now())
		g.held = append(g.held, time.Since(start))
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (g *fetchGate) state() (most int, gaveUp []snowflake.ID, at []time.Time, held []time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.most, slices.Clone(g.gaveUp), slices.Clone(g.at), slices.Clone(g.held)
}

// chainHost is a host whose chain is m's step alone, without its job, on shards as in
// production: a step that waited would hold its shard and fill its queue.
func chainHost(t *testing.T, m *Module) *host.Host {
	t.Helper()
	hst := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: guildID, Intents: gateway.IntentGuildMessages}, m.log)
	step := chainStep{m: m}
	if err := hst.Register(step); err != nil {
		t.Fatal(err)
	}
	if err := hst.Chain(step); err != nil {
		t.Fatal(err)
	}
	if err := hst.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := hst.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	return hst
}

// chainStats is the host's measurements of the chain.
func chainStats(t *testing.T, hst *host.Host) core.HostStats {
	t.Helper()
	health := hst.Health(t.Context())
	for i := range health {
		if health[i].Module == "chain" {
			return health[i].Host
		}
	}
	t.Fatal("no chain in the host's health")
	return core.HostStats{}
}

// TestRaidStalledFetch: a raid through user-installed apps, half by cached members and half by
// owners no longer in the server, while Discord holds every member fetch for 30 s (ADR 0014 G2,
// with G3's pause). The chain decides every message at once; the uncached owners'
// fetches give up after memberFetchTimeout each, at most maxBanActions at once, releasing their
// claims, until 5 in a row pause the member route: at most 8 give-ups before the pause, 11 in
// all with the probes. Once paused, the owners still queued are held with their claims (their
// repeats batched behind them and held too, not fetched again), and the cached raiders' bans run
// on every ban slot at the bucket's rate, at least 0.8 a second against 0.53 without the pause. Once the
// fetches answer (10007), the next probe closes the route and every owner still queued is
// banned, each member's calls in order.
func TestRaidStalledFetch(t *testing.T) {
	t.Parallel()
	for _, perDeparted := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d per departed owner", perDeparted), func(t *testing.T) {
			t.Parallel()
			raidStalledFetch(t, perDeparted)
		})
	}
}

// times is when each record with msg was logged.
func (l *logRecorder) times(msg string) []time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []time.Time
	for i := range l.records {
		if l.records[i].Message == msg {
			out = append(out, l.records[i].Time)
		}
	}
	return out
}

// timedBans is the ban bucket, recording when each ban went through.
type timedBans struct {
	bucket func(ctx context.Context) error

	mu sync.Mutex
	at []time.Time
}

func newTimedBans() *timedBans { return &timedBans{bucket: banBucket()} }

func (b *timedBans) ban(ctx context.Context) error {
	if err := b.bucket(ctx); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.at = append(b.at, time.Now())
	return nil
}

// between counts the bans that went through in [from, to).
func (b *timedBans) between(from, to time.Time) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, at := range b.at {
		if !at.Before(from) && at.Before(to) {
			n++
		}
	}
	return n
}

func raidStalledFetch(t *testing.T, perDeparted int) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		gate := newFetchGate()
		bans := newTimedBans()
		r := &fakeREST{ban: bans.ban, member: gate.fetch}
		m, logs, c := fakeModuleClient(r, nil, time.Now)
		startQueue(t, m.queue)
		hst := chainHost(t, m)

		const raiders = 100 // even: cached, odd: departed; enough cached to keep the bans busy
		user := func(i int) snowflake.ID { return snowflake.ID(1215000000000200000 + i) }
		cached := map[snowflake.ID]bool{}
		appMsg := map[snowflake.ID]snowflake.ID{}
		repeats := map[snowflake.ID][]snowflake.ID{}
		for i := range raiders {
			if i%2 == 0 {
				cached[user(i)] = true
				c.Caches.AddMember(discord.Member{
					GuildID: guildID, User: discord.User{ID: user(i), Username: username},
					RoleIDs: []snowflake.ID{plainRole},
				})
			}
		}
		n := 0
		post := func(client *bot.Client, u snowflake.ID, count int) {
			for j := range count {
				n++
				msg := appOwned(n, u, honeypotCh)
				if j == 0 { // the hit; the rest are repeats
					appMsg[u] = msg.ID
				} else {
					repeats[u] = append(repeats[u], msg.ID)
				}
				hst.OnEvent(discordtest.GuildMessage(client, msg))
			}
		}
		start := time.Now()
		for i := range raiders {
			post(c, user(i), map[bool]int{true: 1, false: perDeparted}[cached[user(i)]])
		}
		synctest.Wait()
		if st := chainStats(t, hst); st.Queued != 0 || st.QueuedBytes != 0 || st.Dropped != 0 || st.Handled != int64(n) {
			t.Fatalf("chain = %+v, want every message handled at once, none queued or dropped", st)
		}
		for i := range raiders {
			if _, free := m.recent.claimHoneypot(user(i), time.Now()); free {
				t.Errorf("raider %d: claim free, want it taken by the queued action", i)
			}
		}

		const stretch = 30 * time.Second
		time.Sleep(stretch)
		synctest.Wait()
		end := time.Now()
		most, gaveUp, at, held := gate.state()
		if limit := map[bool]int{true: maxBanActions, false: actionWorkers}[perDeparted == 1]; most > limit {
			t.Errorf("%d fetches at once, want at most %d", most, limit)
		}
		for _, d := range held {
			if d != memberFetchTimeout {
				t.Errorf("a fetch gave up after %v, want %v", d, memberFetchTimeout)
			}
		}
		opened := logs.times("actions paused: transient failures")
		if len(opened) != 1 {
			t.Fatalf("member route opened %d times, want once", len(opened))
		}
		before := 0
		for _, a := range at {
			if !a.After(opened[0]) {
				before++
			}
		}
		if before > 8 || len(gaveUp) > 11 {
			t.Errorf("%d give-ups before the pause, %d in all; want at most 8 and 11", before, len(gaveUp))
		}
		if n := len(logs.warnings(unknownSender)); n != len(gaveUp) {
			t.Errorf("warnings = %d, want one per give-up (%d)", n, len(gaveUp))
		}
		for _, u := range r.bannedIDs() {
			if !cached[u] {
				t.Errorf("departed owner %d banned during the stall", u)
			}
		}
		paused := end.Sub(opened[0])
		rate := float64(bans.between(opened[0], end)) / paused.Seconds()
		t.Logf("route opened after %v; %d give-ups (%d before); cached bans %.2f a second while paused; at most %d fetches at once; messages per departed owner: %d",
			opened[0].Sub(start), len(gaveUp), before, rate, most, perDeparted)
		if rate < 0.8 {
			t.Errorf("cached bans at %.2f a second while the member route was paused, want at least 0.8", rate)
		}

		gaveUp = slices.Compact(slices.Sorted(slices.Values(gaveUp))) // a batch's give-up repeats its owner
		var waiting []snowflake.ID                                    // departed owners still queued
		for i := 1; i < raiders; i += 2 {
			if u := user(i); !slices.Contains(gaveUp, u) {
				waiting = append(waiting, u)
			}
		}
		fetched := map[string]int{}
		for _, call := range r.callLog() {
			fetched[call]++
		}
		for _, u := range waiting {
			if _, free := m.recent.claimHoneypot(u, time.Now()); free {
				t.Errorf("owner %d still queued but released the claim", u)
			}
			if f := fetched[discordtest.MethodGetMember+" "+u.String()]; f > 1 {
				t.Errorf("owner %d fetched %d times while queued, want at most once (a probe)", u, f)
			}
			if perDeparted > 1 {
				m.delMu.Lock()
				b := m.deletes[u]
				m.delMu.Unlock()
				if b == nil || len(b.refs) != perDeparted-1 {
					t.Errorf("owner %d: repeats not batched behind the held action", u)
				}
			}
		}
		for _, u := range gaveUp {
			token, free := m.recent.claimHoneypot(u, time.Now())
			if !free {
				t.Errorf("owner %d gave up but kept the claim", u)
				continue
			}
			m.recent.releaseHoneypot(u, token) // the check's own claim
		}

		// One of them posts again: a new honeypot action, held behind the paused route.
		again := gaveUp[0]
		post(c, again, 1)
		synctest.Wait()
		if _, free := m.recent.claimHoneypot(again, time.Now()); free {
			t.Errorf("owner %d posted again but no action took the claim", again)
		}

		close(gate.open)
		<-m.queue.Settled()
		want := []snowflake.ID{}
		for i := range raiders {
			if u := user(i); cached[u] || !slices.Contains(gaveUp, u) || u == again {
				want = append(want, u)
			}
		}
		got := r.bannedIDs()
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("banned %v, want %v: every cached raider, every owner still queued and the one who posted again", got, want)
		}
		calls := r.callLog()
		deleted := r.deletedIDs()
		for _, u := range want {
			if !slices.Contains(deleted, appMsg[u]) {
				t.Errorf("app message %d of banned %d not deleted", appMsg[u], u)
			}
			if cached[u] {
				continue
			}
			fetch := slices.Index(calls, discordtest.MethodGetMember+" "+u.String())
			ban := slices.Index(calls, discordtest.MethodAddBan+" "+u.String())
			if fetch < 0 || ban < fetch {
				t.Errorf("owner %d: calls out of order, want the fetch, then the ban", u)
			}
		}
		if got := stateOf(m.queue, routeMember); got != "closed" {
			t.Errorf("member route %s after the fetches answered, want closed", got)
		}
	})
}

// stateOf is route's state in q's stats ("closed" if never observed).
func stateOf(q *actionq.Queue, route actionq.Route) string {
	if st, ok := q.Stats().Routes[route]; ok {
		return st.State
	}
	return "closed"
}

// TestOutageAppMember: while a global reset is pending the chain still decides at once and no
// member is fetched; once it passes, each item fetches, then bans. A fetch failing with a 5xx
// does nothing and releases the claim, so the owner's next message acts again.
func TestOutageAppMember(t *testing.T) {
	t.Parallel()
	t.Run("global reset", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			g := &fakeGlobal{}
			r := &fakeREST{}
			m, _ := fakeModule(r, nil, time.Now)
			m.queue = newActionQueue(m.now, actionQueueBytes, g, nil, m.log)
			startQueue(t, m.queue)
			until := time.Now().Add(time.Minute)
			g.set(until)
			owners := []snowflake.ID{1215000000000300001, 1215000000000300002, 1215000000000300003}
			for i, u := range owners {
				stepApp(t, m, i+1, u)
			}
			synctest.Wait()
			if calls := r.callLog(); len(calls) != 0 {
				t.Fatalf("calls during the reset = %v, want none", calls)
			}
			time.Sleep(time.Until(until))
			<-m.queue.Settled()
			calls := r.callLog()
			for _, u := range owners {
				fetch := slices.Index(calls, discordtest.MethodGetMember+" "+u.String())
				ban := slices.Index(calls, discordtest.MethodAddBan+" "+u.String())
				if fetch < 0 || ban < fetch {
					t.Errorf("owner %d: calls %v, want the fetch, then the ban", u, calls)
				}
			}
			if len(calls) != 2*len(owners) {
				t.Errorf("calls = %v, want one fetch and one ban per owner", calls)
			}
		})
	})
	t.Run("5xx", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			var fetches atomic.Int32
			r := &fakeREST{member: func(context.Context, snowflake.ID) (*discord.Member, error) {
				if fetches.Add(1) == 1 {
					return nil, restErr(http.StatusServiceUnavailable)
				}
				return nil, discordtest.ErrUnknownMember
			}}
			m, logs := fakeModule(r, nil, time.Now)
			startQueue(t, m.queue)
			stepApp(t, m, 1, userID)
			<-m.queue.Settled()
			if got := r.bannedIDs(); len(got) != 0 {
				t.Errorf("banned %v after a failed fetch, want nothing done", got)
			}
			if n := logs.count(slog.LevelWarn); n != 1 || len(logs.warnings(unknownSender)) != 1 {
				t.Errorf("warnings = %d, want the one unknown sender", n)
			}
			stepApp(t, m, 2, userID) // the claim was released: acts again
			<-m.queue.Settled()
			if got := r.bannedIDs(); !slices.Equal(got, []snowflake.ID{userID}) {
				t.Errorf("banned %v, want the owner on their next message", got)
			}
		})
	})
}

// TestShutdownUnansweredFetch: Drain with an unresolved item whose GetMember never answers
// returns by its deadline; the item does nothing and gives its claim back.
func TestShutdownUnansweredFetch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{}, 1)
		r := &fakeREST{member: func(ctx context.Context, _ snowflake.ID) (*discord.Member, error) {
			started <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		m, logs := fakeModule(r, nil, time.Now)
		endJob := startQueue(t, m.queue)
		stepApp(t, m, 1, userID)
		<-started
		endJob()
		const budget = 2 * time.Second // under memberFetchTimeout: the drain cuts the fetch
		ctx, cancel := context.WithTimeout(t.Context(), budget)
		defer cancel()
		start := time.Now()
		_ = m.Drain(ctx) // the cancelled item is no drop: nothing left queued
		if took := time.Since(start); took > budget {
			t.Errorf("Drain returned after %v, past its %v", took, budget)
		}
		if got := r.bannedIDs(); len(got) != 0 {
			t.Errorf("banned %v, want nothing done", got)
		}
		if _, free := m.recent.claimHoneypot(userID, time.Now()); !free {
			t.Error("claim kept, want it released")
		}
		// Cut by the drain, it counts as a cancelled action does: failed, not a warning.
		if _, _, q := healthtest.Queue(t, m.queue); q.Failed != 1 {
			t.Errorf("queue = %+v, want 1 failed action", q)
		}
		if n := len(logs.warnings(unknownSender)); n != 0 {
			t.Errorf("unknown-sender warnings = %d, want none", n)
		}
		if logs.errors() == 0 {
			t.Error("no error log, want the action failed")
		}
	})
}
