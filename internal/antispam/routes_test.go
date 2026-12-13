package antispam

import (
	"context"
	"fmt"
	"math/rand/v2"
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
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/dropnote"
)

// Anti-spam's routes on the action queue (ADR 0014 G3c): its calls observed per route, its
// actions held while a route they depend on is paused, and the hard cases at the ADR's numbers.
// These run the module on fakes inside a synctest bubble, through the host's chain where the
// raid's messages matter.

// TestActionPauseConfig: anti-spam pauses a route after 5 transient failures in a row within a
// minute, for 5 s doubling to a minute, and its actions never expire (decision 5's default).
func TestActionPauseConfig(t *testing.T) {
	t.Parallel()
	cfg := actionConfig(actionQueueBytes, nil, nil)
	want := actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute}
	if cfg.Pause != want || cfg.MaxAge != 0 {
		t.Errorf("pause = %+v, max age %v; want %+v and 0", cfg.Pause, cfg.MaxAge, want)
	}
}

// failingBan is AddBan failing with err while err is set, recording when each ban was tried;
// while hold is set, a ban first waits for it to close (or its context to end).
type failingBan struct {
	mu   sync.Mutex
	err  error
	hold chan struct{}
	at   []time.Time
}

// holdNext makes later bans wait until the returned function runs.
func (b *failingBan) holdNext() (release func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hold = make(chan struct{})
	return sync.OnceFunc(func() { close(b.hold) })
}

func (b *failingBan) set(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.err = err
}

func (b *failingBan) ban(ctx context.Context) error {
	b.mu.Lock()
	hold := b.hold
	b.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.at = append(b.at, time.Now())
	return b.err
}

func (b *failingBan) tries() []time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.at)
}

// orderedREST is fakeREST recording each ban and delete, in order, as "ban <user>" and
// "delete <message>", and when the last of them was made.
type orderedREST struct {
	*fakeREST

	mu   sync.Mutex
	seq  []string
	last time.Time
}

func (o *orderedREST) record(entry string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seq = append(o.seq, entry)
	o.last = time.Now()
}

func (o *orderedREST) AddBan(guildID, userID snowflake.ID, span time.Duration, opts ...rest.RequestOpt) error {
	err := o.fakeREST.AddBan(guildID, userID, span, opts...)
	if err == nil {
		o.record("ban " + userID.String())
	}
	return err
}

func (o *orderedREST) DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error {
	err := o.fakeREST.DeleteMessage(channelID, messageID, opts...)
	if err == nil {
		o.record("delete " + messageID.String())
	}
	return err
}

func (o *orderedREST) entries() ([]string, time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.seq), o.last
}

// routeModule is the module on fakes with r as its REST, its alerts and notices recorded and the
// mod log set, and its settings switchable.
func routeModule(r discordREST) (*Module, *logRecorder, *bot.Client, *recordingPoster, *liveSettings) {
	m, logs, c := fakeModuleClient(&fakeREST{}, nil)
	m.rest = r
	live := &liveSettings{v: m.settings.Current()}
	posts := &recordingPoster{}
	m.settings, m.posts = live, posts
	m.shared = core.Fixed(core.Shared{StaffRoles: []snowflake.ID{staffRole}, Logs: core.LogChannels{Mod: alertCh}})
	return m, logs, c, posts, live
}

// raider is raid member i.
func raider(i int) snowflake.ID { return snowflake.ID(1215000000000500000 + i) }

// alertsTitled counts the alerts (posts outside the First lane) whose embed has title.
func alertsTitled(posts *recordingPoster, title string) int {
	n := 0
	all := posts.all()
	for i := range all {
		if p := &all[i]; !p.post.First && len(p.post.Embeds) > 0 && p.post.Embeds[0].Title == title {
			n++
		}
	}
	return n
}

// postHoneypot sends message n of user to the honeypot through hst's chain.
func postHoneypot(hst interface{ OnEvent(bot.Event) }, c *bot.Client, n int, user snowflake.ID) snowflake.ID {
	msg := messageFrom(n, user, honeypotCh, spamText)
	hst.OnEvent(discordtest.GuildMessage(c, msg))
	return msg.ID
}

// tried is the users whose ban was tried, from r's call log.
func tried(r *fakeREST) map[snowflake.ID]bool {
	out := map[snowflake.ID]bool{}
	for _, call := range r.callLog() {
		if id, ok := strings.CutPrefix(call, discordtest.MethodAddBan+" "); ok {
			u, _ := snowflake.Parse(id)
			out[u] = true
		}
	}
	return out
}

// TestOutageHour: bans failing with a 5xx for an hour (ADR 0014 G3's full outage, through the
// host and chain). At most 8 bans fail at the onset; the rest are held with their claims, a
// raider's further honeypot messages batched behind their held ban with no new action; no ban is
// tried until the probe at 5 s, then probes at 5, 15, 35, 75 s and every minute (at most 63 in
// the hour); only the failed bans alert; nothing expires (MaxAge 0); health says which route is
// paused. When Discord answers again every held ban runs, each member's ban before their
// deletes, within 61 s.
func TestOutageHour(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fb := &failingBan{err: restErr(http.StatusServiceUnavailable)}
		r := &orderedREST{fakeREST: &fakeREST{ban: fb.ban}}
		m, logs, c, posts, _ := routeModule(r)
		startQueue(t, m.queue)
		hst := chainHost(t, m)

		const raiders, repeaters = 200, 20
		start := time.Now()
		for i := range raiders {
			postHoneypot(hst, c, i+1, raider(i))
		}
		synctest.Wait()
		onset := len(fb.tries())
		if onset < 5 || onset > 8 {
			t.Errorf("%d bans failed at the onset, want 5 to 8", onset)
		}
		failedAt := tried(r.fakeREST)
		var held []snowflake.ID
		for i := range raiders {
			if !failedAt[raider(i)] {
				held = append(held, raider(i))
			}
		}
		// Repeats from held raiders: batched behind their ban, no new honeypot action.
		repeat := map[snowflake.ID]snowflake.ID{}
		for i, u := range held[len(held)-repeaters:] {
			token := honeypotToken(m, u)
			repeat[u] = postHoneypot(hst, c, raiders+i+1, u)
			synctest.Wait()
			m.delMu.Lock()
			b := m.deletes[u]
			m.delMu.Unlock()
			if honeypotToken(m, u) != token || b == nil {
				t.Errorf("raider %d's repeat: a new action or no batch, want it batched behind the held ban", u)
			}
		}
		state, detail, fields := m.queue.Health(t.Context())
		if wantHeld := fmt.Sprintf("paused: ban failing, %d held, next try ", len(held)); state != core.StateDegraded ||
			!strings.HasPrefix(detail, wantHeld) || !strings.HasPrefix(field(fields, "Paused routes"), "ban until ") {
			t.Errorf("health = %v %q, %v; want Degraded %q", state, detail, fields, wantHeld)
		}
		time.Sleep(4900 * time.Millisecond)
		synctest.Wait()
		if n := len(fb.tries()); n != onset {
			t.Errorf("%d bans tried before the first probe, want only the %d at the onset", n, onset)
		}

		time.Sleep(time.Hour - time.Since(start))
		synctest.Wait()
		probes := fb.tries()[onset:]
		if len(probes) < 60 || len(probes) > 63 {
			t.Errorf("%d probes in the hour, want 60 to 63", len(probes))
		}
		for i, wantAt := range []time.Duration{5 * time.Second, 15 * time.Second, 35 * time.Second, 75 * time.Second, 135 * time.Second} {
			if i < len(probes) && (probes[i].Sub(start) < wantAt || probes[i].Sub(start) > wantAt+time.Second) {
				t.Errorf("probe %d at %v, want %v", i, probes[i].Sub(start), wantAt)
			}
		}
		failed := onset + len(probes)
		if n := alertsTitled(posts, "Honeypot: ban failed"); n != failed {
			t.Errorf("%d failed alerts, want one per failed ban (%d)", n, failed)
		}
		if st := m.queue.Stats(); st.Expired != 0 || st.Dropped != 0 || logs.find("actions expired") != 0 {
			t.Errorf("expired %d, dropped %d after an hour's pause; want none", st.Expired, st.Dropped)
		}
		if n := len(logs.times("actions paused: transient failures")); n != 1 {
			t.Errorf("%d opening warnings, want 1", n)
		}
		failedAt = tried(r.fakeREST)
		var waiting []snowflake.ID
		for _, u := range held {
			if !failedAt[u] {
				waiting = append(waiting, u)
				if _, free := m.recent.claimHoneypot(u, time.Now()); free {
					t.Errorf("raider %d held but released the claim", u)
				}
			}
		}

		fb.set(nil)
		recovered := time.Now()
		<-m.queue.Settled()
		seq, last := r.entries()
		got := r.bannedIDs()
		slices.Sort(got)
		if !slices.Equal(got, waiting) {
			t.Errorf("banned %d after the recovery, want the %d still held", len(got), len(waiting))
		}
		if d := last.Sub(recovered); d > 61*time.Second {
			t.Errorf("the backlog finished %v after the recovery, want within 61 s", d)
		}
		for u, msg := range repeat {
			ban, del := slices.Index(seq, "ban "+u.String()), slices.Index(seq, "delete "+msg.String())
			if failedAt[u] {
				ban = -1 // a probe failed on it: the repeat's batch still runs
			}
			if del < 0 || (ban >= 0 && ban > del) {
				t.Errorf("raider %d: ban at %d, repeat deleted at %d; want the ban first, then the delete", u, ban, del)
			}
		}
		if got := stateOf(m.queue, routeBan); got != "closed" {
			t.Errorf("ban route %s after the recovery, want closed", got)
		}
	})
}

// TestShutdownMidPause: SIGTERM with 400 bans held on an open ban route and 50 deletes queued
// behind them (ADR 0014 G3's hard case). Drain drops the 400 at once (reason shutdown, claims
// released, the G5b notice listing them), runs the deletes and returns, well within its 9 s,
// "routes paused (ban); 400 actions dropped". With the route probing instead, the probe runs and,
// once it succeeds, so does the rest.
func TestShutdownMidPause(t *testing.T) {
	t.Parallel()
	const held, deletes = 400, 50
	setup := func(t *testing.T) (*Module, *failingBan, *fakeREST, *recordingPoster, func(), []snowflake.ID, []snowflake.ID) {
		t.Helper()
		fb := &failingBan{err: restErr(http.StatusBadGateway)}
		r := &fakeREST{ban: fb.ban}
		m, _, c, posts, _ := routeModule(r)
		endJob := startQueue(t, m.queue)
		hst := chainHost(t, m)
		n := 0
		for n < 10 {
			postHoneypot(hst, c, n+1, raider(n))
			n++
		}
		synctest.Wait()
		for n-len(fb.tries()) < held {
			postHoneypot(hst, c, n+1, raider(n))
			n++
		}
		synctest.Wait()
		failed := tried(r)
		var waiting []snowflake.ID
		repeats := make([]snowflake.ID, 0, deletes)
		for i := range n {
			if !failed[raider(i)] {
				waiting = append(waiting, raider(i))
			}
		}
		for i, u := range waiting[:deletes] {
			repeats = append(repeats, postHoneypot(hst, c, n+i+1, u))
		}
		synctest.Wait()
		return m, fb, r, posts, endJob, waiting, repeats
	}
	t.Run("open", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m, _, r, posts, endJob, waiting, repeats := setup(t)
			endJob()
			ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
			defer cancel()
			start := time.Now()
			err := m.Drain(ctx)
			if want := fmt.Sprintf("routes paused (ban); %d actions dropped", held); err == nil || err.Error() != want {
				t.Errorf("drain = %v, want %q", err, want)
			}
			if took := time.Since(start); took >= 9*time.Second {
				t.Errorf("drain took %v, want within its 9 s", took)
			}
			if n := len(r.bannedIDs()); n != 0 {
				t.Errorf("%d banned, want none: the route never answered", n)
			}
			deleted := r.deletedIDs()
			for _, id := range repeats {
				if !slices.Contains(deleted, id) {
					t.Errorf("repeat %d not deleted, want the deletes run once the held ban dropped", id)
				}
			}
			for _, u := range waiting {
				if _, free := m.recent.claimHoneypot(u, time.Now()); !free {
					t.Errorf("raider %d dropped at shutdown but kept the claim", u)
					break
				}
			}
			firsts := posts.firsts()
			if len(firsts) != 1 || len(firsts[0].post.Embeds) != 1 {
				t.Fatalf("notices = %d, want one with the shutdown part", len(firsts))
			}
			e := firsts[0].post.Embeds[0]
			_, block, _ := strings.Cut(e.Description, "\n```\n")
			listed, tail, _ := strings.Cut(block, "```")
			if want := fmt.Sprintf("Actions dropped for %d members", held); e.Title != want ||
				!strings.HasPrefix(e.Description, shutdownHead) || tail != fmt.Sprintf("\n…and %d more", held-dropnote.Listed) {
				t.Errorf("notice %q: %q, want %q", e.Title, e.Description, want)
			}
			for id := range strings.FieldsSeq(listed) {
				if u, _ := snowflake.Parse(id); !slices.Contains(waiting, u) {
					t.Errorf("notice lists %s, not a held raider", id)
				}
			}
		})
	})
	t.Run("probing", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m, fb, r, posts, endJob, waiting, _ := setup(t)
			release := fb.holdNext()
			fb.set(nil)
			time.Sleep(5 * time.Second) // the pause ends: the probe's ban waits at the gate
			synctest.Wait()
			if got := stateOf(m.queue, routeBan); got != "probing" {
				t.Fatalf("ban route %s at the pause's end, want probing", got)
			}
			endJob()
			ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
			defer cancel()
			drained := make(chan error, 1)
			go func() { drained <- m.Drain(ctx) }()
			synctest.Wait() // Drain began with the route probing: nothing dropped
			release()
			if err := <-drained; err != nil {
				t.Errorf("drain = %v, want every held ban run once the probe succeeded", err)
			}
			if n := len(r.bannedIDs()); n != len(waiting) {
				t.Errorf("%d banned, want all %d held", n, len(waiting))
			}
			if n := len(posts.firsts()); n != 0 {
				t.Errorf("%d notices, want none: nothing dropped", n)
			}
		})
	})
}

// TestRouteQueueFull: the ban route open with 1000 honeypot actions held (ADR 0014 G3's trade-off
// with G9c's bound). A duplicate run is dropped at queue full though the timeout route works: its
// claim released, a protected drop, noted into the full period; a repeat's delete is refused at
// the low share. The period's notice waits while the ban route holds: until 10 minutes after the
// route opened while it keeps failing, or until it closes when Discord answers before that.
func TestRouteQueueFull(t *testing.T) {
	t.Parallel()
	fill := func(t *testing.T) (*Module, *failingBan, *recordingPoster, *logRecorder, func(), snowflake.ID, time.Time) {
		t.Helper()
		fb := &failingBan{err: restErr(http.StatusInternalServerError)}
		r := &fakeREST{ban: fb.ban}
		m, logs, c, posts, _ := routeModule(r)
		endJob := startQueue(t, m.queue)
		hst := chainHost(t, m)
		n := 0
		for n < 10 {
			postHoneypot(hst, c, n+1, raider(n))
			n++
		}
		synctest.Wait()
		for n-len(fb.tries()) < actionQueueSize {
			postHoneypot(hst, c, n+1, raider(n))
			n++
		}
		synctest.Wait()
		opened := logs.times("actions paused: transient failures")
		if len(opened) != 1 {
			t.Fatalf("ban route opened %d times, want once", len(opened))
		}
		if st := m.queue.Stats(); st.Dropped != 0 {
			t.Fatalf("dropped %d filling the queue, want none", st.Dropped)
		}

		const duper = snowflake.ID(1215000000000600001)
		for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
			hst.OnEvent(discordtest.GuildMessage(c, messageFrom(5000+i, duper, ch, dupText)))
		}
		synctest.Wait()
		if d := drops(m.queue); d.protected != 1 || d.protWhy != "queue full" || d.dropped != 1 {
			t.Errorf("drops = %+v, want the duplicate run at queue full", d)
		}
		if runHeld(m, duper) {
			t.Error("the dropped duplicate run kept its claim")
		}
		postHoneypot(hst, c, 6000, raider(n-1)) // a held raider's repeat: a new low batch
		synctest.Wait()
		if d := drops(m.queue); d.dropped != 2 || d.protected != 1 || d.why != "low-priority share full" {
			t.Errorf("drops = %+v, want the repeat's delete at the low share", d)
		}
		return m, fb, posts, logs, endJob, duper, opened[0]
	}
	checkNotice := func(t *testing.T, posts *recordingPoster, duper snowflake.ID) time.Time {
		t.Helper()
		firsts := posts.firsts()
		if len(firsts) != 1 || len(firsts[0].post.Embeds) != 1 {
			t.Fatalf("notices = %d, want one", len(firsts))
		}
		e := firsts[0].post.Embeds[0]
		if e.Title != "Actions dropped for 1 member" || !strings.HasPrefix(e.Description, "Anti-spam's queue was full from ") ||
			!strings.Contains(e.Description, duper.String()) {
			t.Errorf("notice %q: %q, want the duplicate run's member", e.Title, e.Description)
		}
		return firsts[0].at
	}
	t.Run("still failing", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m, _, posts, _, endJob, duper, opened := fill(t)
			time.Sleep(time.Until(opened.Add(9 * time.Minute)))
			synctest.Wait()
			if f := posts.firsts(); len(f) != 0 {
				t.Fatalf("notice %v after the route opened, want none in 9 minutes while it holds", f[0].at.Sub(opened))
			}
			time.Sleep(time.Until(opened.Add(routeHoldLimit + time.Second)))
			synctest.Wait()
			at := checkNotice(t, posts, duper)
			if d := at.Sub(opened); d < 9*time.Minute || d > routeHoldLimit+time.Second {
				t.Errorf("notice %v after the route opened, want by 10 minutes", d)
			}
			endJob()
			ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
			defer cancel()
			if err := m.Drain(ctx); err == nil || !strings.HasPrefix(err.Error(), "routes paused (ban); ") {
				t.Errorf("drain = %v, want the held bans dropped", err)
			}
		})
	})
	t.Run("recovers", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m, fb, posts, logs, _, duper, opened := fill(t)
			time.Sleep(time.Until(opened.Add(2 * time.Minute)))
			synctest.Wait()
			if n := len(posts.firsts()); n != 0 {
				t.Fatalf("%d notices while the route holds, want none", n)
			}
			fb.set(nil)
			<-m.queue.Settled()
			closed := logs.times("actions resumed")
			if len(closed) != 1 {
				t.Fatalf("route closed %d times, want once", len(closed))
			}
			time.Sleep(actionTimeout + time.Second)
			synctest.Wait()
			at := checkNotice(t, posts, duper)
			// A route holds while its probe runs, up to the probe's start plus the action timeout,
			// so a probe closing it early can leave the report up to that late (ADR 0014 G3).
			if d := at.Sub(closed[0]); d < 0 || d > actionTimeout {
				t.Errorf("notice %v after the route closed, want once it stopped holding", d)
			}
			if at.Sub(opened) >= routeHoldLimit {
				t.Errorf("notice %v after the route opened, want before the 10-minute limit", at.Sub(opened))
			}
		})
	})
}

// routeHoldLimit is how long after a route first opened it may hold the full period's report
// (actionq's routeHoldMax, ADR 0014 G3).
const routeHoldLimit = 10 * time.Minute

// TestRoutePartialBans: 30 % of bans failing with a 5xx at random (a fixed seed) through a
// 300-member raid at the ban bucket's rate: at least 65 % of the raid's members are banned (the
// 30 % lost as without G3, under 5 % more to pauses), and the pauses add under 5 % to the time.
func TestRoutePartialBans(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		bucket := banBucket()
		rnd := rand.New(rand.NewPCG(2026, 1213)) // drawn in the bucket's order
		var mu sync.Mutex
		r := &fakeREST{ban: func(ctx context.Context) error {
			if err := bucket(ctx); err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			if rnd.Float64() < 0.3 {
				return restErr(http.StatusServiceUnavailable)
			}
			return nil
		}}
		m, logs, c, _, _ := routeModule(r)
		startQueue(t, m.queue)
		hst := chainHost(t, m)
		const raiders = 300
		start := time.Now()
		for i := range raiders {
			postHoneypot(hst, c, i+1, raider(i))
		}
		synctest.Wait() // the chain's shards queue every ban before the queue can settle
		<-m.queue.Settled()
		took := time.Since(start)
		banned := len(r.bannedIDs())
		pauses := len(logs.times("actions paused: transient failures"))
		t.Logf("%d of %d banned in %v, %d pauses", banned, raiders, took, pauses)
		if banned*100 < raiders*65 {
			t.Errorf("%d of %d banned, want at least 65 %%", banned, raiders)
		}
		if took > raiders*time.Second*105/100 {
			t.Errorf("the raid took %v, want under 5 %% more than the %v of the bucket", took, raiders*time.Second)
		}
	})
}

// TestShadowHeld: in shadow mode actions are held during a pause like any other, though they
// would make no call, and alert once it ends: each runs as a probe that observes nothing, so the
// next one probes in turn.
func TestShadowHeld(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fb := &failingBan{err: restErr(http.StatusServiceUnavailable)}
		r := &fakeREST{ban: fb.ban}
		m, _, c, posts, live := routeModule(r)
		startQueue(t, m.queue)
		hst := chainHost(t, m)
		for i := range 8 {
			postHoneypot(hst, c, i+1, raider(i))
		}
		synctest.Wait()
		live.set(func(s *Settings) { s.Shadow = true })
		const shadowed = 10
		for i := range shadowed {
			postHoneypot(hst, c, 100+i, raider(100+i))
		}
		synctest.Wait()
		onset := len(fb.tries())
		heldBefore := 8 - onset
		time.Sleep(4900 * time.Millisecond)
		synctest.Wait()
		const title = "Honeypot: ban skipped (shadow mode)"
		if n := alertsTitled(posts, title); n != 0 {
			t.Errorf("%d shadow alerts during the pause, want none: held", n)
		}
		<-m.queue.Settled()
		if n := alertsTitled(posts, title); n != shadowed+heldBefore {
			t.Errorf("%d shadow alerts after the pause, want %d", n, shadowed+heldBefore)
		}
		if n := len(fb.tries()); n != onset {
			t.Errorf("%d bans tried, want only the %d before shadow mode", n, onset)
		}
	})
}

// TestRoutesPerAction: each action is held only by the routes it lists. With the timeout route
// open, a duplicate run waits while a honeypot ban runs; with the messages route open (deletes
// failing), a ban still runs: a honeypot action's delete of an app's message is observed, not
// listed.
func TestRoutesPerAction(t *testing.T) {
	t.Parallel()
	t.Run("timeout open", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			var failing atomic.Bool
			failing.Store(true)
			r := &fakeREST{timeout: func(context.Context) error {
				if failing.Load() {
					return restErr(http.StatusServiceUnavailable)
				}
				return nil
			}}
			m, _, c, _, _ := routeModule(r)
			startQueue(t, m.queue)
			hst := chainHost(t, m)
			dupRun := func(user snowflake.ID, n int) {
				for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
					hst.OnEvent(discordtest.GuildMessage(c, messageFrom(n+i, user, ch, dupText)))
				}
			}
			for i := range 5 {
				dupRun(raider(i), 10*i+1)
				synctest.Wait()
			}
			if got := stateOf(m.queue, routeTimeout); got != "open" {
				t.Fatalf("timeout route %s after 5 failed timeouts, want open", got)
			}
			dupRun(raider(10), 200)
			postHoneypot(hst, c, 300, raider(11))
			synctest.Wait()
			if got := r.bannedIDs(); !slices.Equal(got, []snowflake.ID{raider(11)}) {
				t.Errorf("banned %v, want the honeypot ban run during the timeout pause", got)
			}
			if n := strings.Count(strings.Join(r.callLog(), "\n"), discordtest.MethodUpdateMember+" "+raider(10).String()); n != 0 {
				t.Error("the held duplicate run timed out during the pause")
			}
			if !runHeld(m, raider(10)) {
				t.Error("the held duplicate run released its claim")
			}
			failing.Store(false) // the next probe, after the pause's 5 s, closes the route
			<-m.queue.Settled()
			if runHeld(m, raider(10)) == false || stateOf(m.queue, routeTimeout) != "closed" {
				t.Errorf("after the pause: claim held %v, route %s; want the run done, kept, route closed",
					runHeld(m, raider(10)), stateOf(m.queue, routeTimeout))
			}
		})
	})
	t.Run("messages open", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &fakeREST{del: func(context.Context) error { return restErr(http.StatusServiceUnavailable) }}
			m, _, c, _, _ := routeModule(r)
			startQueue(t, m.queue)
			hst := chainHost(t, m)
			for i := range 5 { // each raider's app message delete fails
				hst.OnEvent(discordtest.GuildMessage(c, appOwned(i+1, raider(i), honeypotCh)))
				synctest.Wait()
			}
			if got := stateOf(m.queue, routeMessages); got != "open" {
				t.Fatalf("messages route %s after 5 failed deletes, want open", got)
			}
			postHoneypot(hst, c, 100, raider(20))
			synctest.Wait()
			if got := r.bannedIDs(); !slices.Contains(got, raider(20)) {
				t.Errorf("banned %v, want the ban run while deletes fail", got)
			}
		})
	})
}

// TestDeleteBatchesHeld: failed batch deletes, bulk or single, count on the messages route: 5 in a
// row open it, and later delete batches wait on it, an unresolved app owner's too (it lists member
// and messages), without a call or a fetch.
func TestDeleteBatchesHeld(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		per   int // deletes per batch, in one channel: 2 bulk-deletes, 1 deletes singly
		calls func(r *fakeREST) int
	}{
		{"bulk", 2, func(r *fakeREST) int { return r.bulkCalls() }},
		{"single", 1, func(r *fakeREST) int { return r.delCalls() }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				fail := func(context.Context) error { return restErr(http.StatusServiceUnavailable) }
				r := &fakeREST{bulk: fail, del: fail}
				m, _, _, _, _ := routeModule(r)
				n := 0
				batch := func(member snowflake.ID) {
					for range tt.per {
						n++
						d := testDelete(n, chanA, spamReason)
						d.who.User.ID = member
						m.queueDelete(t.Context(), member, d)
					}
				}
				for i := range 5 { // queued before the workers start, so each batch is whole
					batch(raider(i))
				}
				startQueue(t, m.queue)
				synctest.Wait()
				if got := stateOf(m.queue, routeMessages); got != "open" || tt.calls(r) != 5 {
					t.Fatalf("messages route %s after %d failed deletes, want open after 5", got, tt.calls(r))
				}
				batch(raider(10)) // a member's batch: held
				synctest.Wait()
				owner := raider(11)
				msg := appOwned(900, owner, honeypotCh)
				m.queueDelete(t.Context(), owner, pendingDelete{ // an app owner's, unresolved: held too
					guildID: guildID, who: sender{User: discordUser(owner), App: msg.Author.ID, Unresolved: true},
					msg: msg, reason: honeypotReason, honeypot: true, what: "test",
				})
				synctest.Wait()
				if got := tt.calls(r); got != 5 {
					t.Errorf("%d delete calls, want no more while the route is open", got)
				}
				if calls := r.callLog(); slices.Contains(calls, discordtest.MethodGetMember+" "+owner.String()) {
					t.Error("the unresolved owner's batch fetched while messages was open")
				}
				state, detail, _ := m.queue.Health(t.Context())
				if state != core.StateDegraded || !strings.HasPrefix(detail, "paused: messages failing, 2 held, ") {
					t.Errorf("health %v %q, want both batches held on messages", state, detail)
				}
				endJob(t, m)
			})
		})
	}
}

// TestDuplicatesFetchHeld: a duplicate run by an app owner the cache lacks lists member: with the
// member route open it waits, without a fetch or a timeout, keeping its claim.
func TestDuplicatesFetchHeld(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &fakeREST{
			member: func(context.Context, snowflake.ID) (*discord.Member, error) {
				return nil, restErr(http.StatusBadGateway)
			},
			timeout: func(context.Context) error { return nil },
		}
		m, _, c, _, _ := routeModule(r)
		startQueue(t, m.queue)
		hst := chainHost(t, m)
		for i := range 5 { // honeypot hits by uncached owners: 5 failed fetches open member
			hst.OnEvent(discordtest.GuildMessage(c, appOwned(i+1, raider(i), honeypotCh)))
			synctest.Wait()
		}
		if got := stateOf(m.queue, routeMember); got != "open" {
			t.Fatalf("member route %s after 5 failed fetches, want open", got)
		}
		owner := raider(20)
		for i, ch := range []snowflake.ID{chanA, chanB, chanC} {
			msg := appMessage(100+i, ch, dupText, owner, owners{discord.ApplicationIntegrationTypeUserInstall: owner})
			hst.OnEvent(discordtest.GuildMessage(c, msg))
		}
		synctest.Wait()
		calls := r.callLog()
		if slices.Contains(calls, discordtest.MethodGetMember+" "+owner.String()) ||
			slices.Contains(calls, discordtest.MethodUpdateMember+" "+owner.String()) {
			t.Errorf("calls %v: the duplicate run fetched or timed out while member was open", calls)
		}
		if !runHeld(m, owner) {
			t.Error("the held duplicate run released its claim")
		}
		if _, detail, _ := m.queue.Health(t.Context()); !strings.HasPrefix(detail, "paused: member failing, 1 held, ") {
			t.Errorf("health %q, want the run held on member", detail)
		}
		endJob(t, m)
	})
}

// endJob drains m's queue with its held items, which the cleanup's drain would report as an error.
func endJob(t *testing.T, m *Module) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
	defer cancel()
	if err := m.queue.Drain(ctx); err == nil || !strings.HasPrefix(err.Error(), "routes paused (") {
		t.Errorf("drain = %v, want the held actions dropped", err)
	}
}

// discordUser is a user with only an ID.
func discordUser(id snowflake.ID) discord.User { return discord.User{ID: id} }
