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

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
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
// flight, the most at once, and the users whose fetch gave up and after how long.
type fetchGate struct {
	open chan struct{}

	mu       sync.Mutex
	inFlight int
	most     int
	gaveUp   []snowflake.ID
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
		g.held = append(g.held, time.Since(start))
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (g *fetchGate) state() (most int, gaveUp []snowflake.ID, held []time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.most, slices.Clone(g.gaveUp), slices.Clone(g.held)
}

// chainHost is a host whose chain is m's step alone, without its job, on shards as in
// production: a step that waited would hold its shard and fill its queue.
func chainHost(t *testing.T, m *Module) *host.Host {
	t.Helper()
	hst := host.New(host.Config{GuildID: guildID, Intents: gateway.IntentGuildMessages}, m.log)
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
// owners no longer in the server, while Discord holds every member fetch (ADR 0014 G2's hard
// case). The chain decides every message at once; the uncached owners' fetches give up after
// memberFetchTimeout each, at most maxBanActions at once, releasing their claims; the cached
// raiders' bans go on at about half the ban bucket's rate; once the fetches answer (10007),
// every owner still queued is banned. With repeats, each departed owner's further messages form a
// delete batch that fetches again after their honeypot action gave up: a second 5 s hold, on any
// worker, and a second warning.
func TestRaidStalledFetch(t *testing.T) {
	t.Parallel()
	for _, perDeparted := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d per departed owner", perDeparted), func(t *testing.T) {
			t.Parallel()
			raidStalledFetch(t, perDeparted)
		})
	}
}

func raidStalledFetch(t *testing.T, perDeparted int) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		gate := newFetchGate()
		r := &fakeREST{ban: banBucket(), member: gate.fetch}
		m, logs, c := fakeModuleClient(r, nil)
		startQueue(t, m.queue)
		hst := chainHost(t, m)

		const raiders = 40 // even: cached, odd: departed
		user := func(i int) snowflake.ID { return snowflake.ID(1215000000000200000 + i) }
		cached := map[snowflake.ID]bool{}
		appMsg := map[snowflake.ID]snowflake.ID{}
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
				}
				hst.OnEvent(discordtest.GuildMessage(client, msg))
			}
		}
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
		most, gaveUp, held := gate.state()
		if limit := map[bool]int{true: maxBanActions, false: actionWorkers}[perDeparted == 1]; most > limit {
			t.Errorf("%d fetches at once, want at most %d", most, limit)
		}
		for _, d := range held {
			if d != memberFetchTimeout {
				t.Errorf("a fetch gave up after %v, want %v", d, memberFetchTimeout)
			}
		}
		if len(gaveUp) == 0 {
			t.Fatal("no fetch gave up during the stall")
		}
		if n := len(logs.warnings(unknownSender)); n != len(gaveUp) {
			t.Errorf("warnings = %d, want one per give-up (%d)", n, len(gaveUp))
		}
		var cachedBans int
		for _, u := range r.bannedIDs() {
			if !cached[u] {
				t.Errorf("departed owner %d banned during the stall", u)
			}
			cachedBans++
		}
		rate := float64(cachedBans) / stretch.Seconds()
		t.Logf("in %v: %d cached bans (%.2f a second), %d give-ups, at most %d fetches at once; messages per departed owner: %d",
			stretch, cachedBans, rate, len(gaveUp), most, perDeparted)
		if cachedBans == 0 || rate > 0.6 {
			t.Errorf("cached bans at %.2f a second, want above 0 and about 0.5 at most", rate)
		}
		gaveUp = slices.Compact(slices.Sorted(slices.Values(gaveUp))) // a batch's give-up repeats its owner
		if perDeparted > 1 && len(gaveUp) == len(held) {
			t.Error("no delete batch fetched again after its honeypot action gave up")
		}
		for _, u := range gaveUp {
			token, free := m.recent.claimHoneypot(u, time.Now())
			if !free {
				t.Errorf("owner %d gave up but kept the claim", u)
				continue
			}
			m.recent.releaseHoneypot(u, token) // the check's own claim
		}

		// One of them posts again: a new honeypot action.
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
		deleted := r.deletedIDs()
		for _, u := range want {
			if !slices.Contains(deleted, appMsg[u]) {
				t.Errorf("app message %d of banned %d not deleted", appMsg[u], u)
			}
		}
	})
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
			m, _ := fakeModule(r, nil)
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
			m, logs := fakeModule(r, nil)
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
		m, logs := fakeModule(r, nil)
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
		if _, _, fields := m.queue.Health(t.Context()); field(fields, "Failed actions") != "1" {
			t.Errorf("health fields = %v, want 1 failed action", fields)
		}
		if n := len(logs.warnings(unknownSender)); n != 0 {
			t.Errorf("unknown-sender warnings = %d, want none", n)
		}
		if logs.errors() == 0 {
			t.Error("no error log, want the action failed")
		}
	})
}
