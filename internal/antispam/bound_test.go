package antispam

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/logtest"
)

// checkDetector fails unless d's counters, ring and map agree: every held post has a slot,
// every user entry holds a post.
func checkDetector(tb testing.TB, d *Detector) {
	tb.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	held := 0
	for user, posts := range d.recent {
		if len(posts) == 0 {
			tb.Errorf("user %d has an empty entry", user)
		}
		held += len(posts)
	}
	if held != d.posts || d.order.len() < held || d.order.len() > dupMaxPosts {
		tb.Errorf("held %d, counted %d, slots %d", held, d.posts, d.order.len())
	}
}

// TestDetectorKeyCollision: with a hash mapping two keys to one value, the keys merge, but only
// a run reaching DupConfig.Channels channels triggers, and the verdict names the post's own key.
func TestDetectorKeyCollision(t *testing.T) {
	t.Parallel()
	d := NewDetector(DupConfig{Channels: 3, Copies: 5, Window: time.Minute})
	d.hash = func(string) uint64 { return 7 }
	if v := observe(d, 1, 10, 1, 0, "text:a"); v.Triggered {
		t.Fatal("triggered on one channel")
	}
	if v := observe(d, 1, 11, 2, time.Second, "text:b"); v.Triggered {
		t.Fatal("two colliding keys in two channels triggered")
	}
	v := observe(d, 1, 12, 3, 2*time.Second, "text:c")
	if !v.Triggered || v.Key != "text:c" || len(v.Channels) != 3 {
		t.Fatalf("verdict = %+v, want a trigger on text:c over 3 channels", v)
	}
}

// TestDetectorBound: posts from distinct users never hold more than dupMaxPosts; the oldest
// go first, each evicted inside the window counted.
func TestDetectorBound(t *testing.T) {
	t.Parallel()
	d := NewDetector(DupConfig{Channels: 3, Copies: 5, Window: 24 * time.Hour})
	const total = 1_000_000
	for i := range total {
		observe(d, snowflake.ID(i+1), 10, snowflake.ID(i+1), time.Duration(i)*time.Millisecond, "text:hello there")
		if d.posts > dupMaxPosts {
			t.Fatalf("after %d posts the detector holds %d", i+1, d.posts)
		}
	}
	checkDetector(t, d)
	if n := len(d.recent); n != dupMaxPosts {
		t.Errorf("users = %d, want %d", n, dupMaxPosts)
	}
	if _, ok := d.recent[total-dupMaxPosts]; ok {
		t.Error("the newest evicted post is still held")
	}
	if _, ok := d.recent[total-dupMaxPosts+1]; !ok {
		t.Error("the oldest kept post is gone")
	}
	n, kept := d.takeEvicted()
	if n != total-dupMaxPosts || kept != (dupMaxPosts-1)*time.Millisecond {
		t.Errorf("evicted %d, kept %s; want %d, %s", n, kept, total-dupMaxPosts, (dupMaxPosts-1)*time.Millisecond)
	}
	if n, _ := d.takeEvicted(); n != 0 {
		t.Errorf("evictions counted twice: %d", n)
	}
}

// TestDetectorRaidWhileFull: with the detector full of bystanders and 10 000 bystander posts a
// second, 3000 raiders posting the same text in 3 channels within 2 s all trigger.
func TestDetectorRaidWhileFull(t *testing.T) {
	t.Parallel()
	d := NewDetector(DupConfig{Channels: 3, Copies: 5, Window: 30 * time.Second})
	const rate = 10_000 // bystander posts a second
	tick := time.Second / rate
	at := time.Duration(0)
	bystander := snowflake.ID(1_000_000)
	post := func() {
		bystander++
		at += tick
		observe(d, bystander, 1, bystander, at, "text:just chatting "+bystander.String())
	}
	for range dupMaxPosts {
		post()
	}
	const raiders = 3000
	triggered := 0
	for c := range 3 {
		for r := range raiders {
			// The raid takes 2 s: 9000 raider posts among 20 000 bystander posts.
			for range 20_000 / (3 * raiders) {
				post()
			}
			if r%3 == 0 {
				post()
			}
			v := observe(d, snowflake.ID(r+1), snowflake.ID(100+c), snowflake.ID(r*3+c), at, "text:join my server now")
			if v.Triggered {
				triggered++
			}
		}
	}
	if triggered != raiders {
		t.Errorf("triggered %d, want all %d raiders", triggered, raiders)
	}
	checkDetector(t, d)
}

// TestDetectorEvictionMissesLongRun: a run whose copies span more than the effective window is
// missed, and its eviction counted.
func TestDetectorEvictionMissesLongRun(t *testing.T) {
	t.Parallel()
	d := NewDetector(DupConfig{Channels: 2, Copies: 5, Window: time.Hour})
	d.order = newRing[postSlot](100)
	observe(d, 1, 10, 1, 0, "text:spam spam")
	for i := range 100 {
		observe(d, snowflake.ID(100+i), 10, snowflake.ID(100+i), time.Duration(i+1)*time.Second, "text:bystander")
	}
	if v := observe(d, 1, 11, 2, 200*time.Second, "text:spam spam"); v.Triggered {
		t.Fatal("a copy past the effective window triggered")
	}
	if n, kept := d.takeEvicted(); n != 2 || kept != 198*time.Second {
		t.Errorf("evicted %d, kept %s; want the raider's first copy and one bystander, 198s", n, kept)
	}
	checkDetector(t, d)
}

// TestDetectorHeadExpiry: expiry frees posts from the head with no sweep, a pop that empties a
// user's list deletes their entry, and slots cleared by a trigger are skipped.
func TestDetectorHeadExpiry(t *testing.T) {
	t.Parallel()
	d := NewDetector(DupConfig{Channels: 2, Copies: 5, Window: 30 * time.Second})
	observe(d, 1, 10, 1, 0, "text:a")
	observe(d, 2, 10, 2, time.Second, "text:b")
	observe(d, 2, 11, 3, 2*time.Second, "text:c")
	if v := observe(d, 3, 10, 4, 3*time.Second, "text:k"); v.Triggered {
		t.Fatal("one copy triggered")
	}
	if v := observe(d, 3, 11, 5, 4*time.Second, "text:k"); !v.Triggered {
		t.Fatal("two channels didn't trigger")
	}
	if d.posts != 3 || d.order.len() != 5 {
		t.Fatalf("posts %d, slots %d; want 3 held and the trigger's 2 slots stale", d.posts, d.order.len())
	}
	// At 32 s user 1's post (0 s) and user 2's first (1 s) have expired; user 2 keeps one.
	observe(d, 4, 10, 6, 32*time.Second, "text:d")
	if _, ok := d.recent[1]; ok {
		t.Error("user 1's emptied entry kept")
	}
	if posts := d.recent[2]; len(posts) != 1 || posts[0].message != 3 {
		t.Errorf("user 2 holds %+v, want only message 3", posts)
	}
	if d.order.len() != 4 { // user 2's second, user 3's two stale slots, user 4's
		t.Errorf("slots = %d, want 4", d.order.len())
	}
	// At 40 s user 2's post is gone, and so are the stale slots behind it.
	observe(d, 4, 11, 7, 40*time.Second, "text:e")
	if _, ok := d.recent[2]; ok || d.order.len() != 2 || d.posts != 2 {
		t.Errorf("user 2 kept %v, slots %d, posts %d; want 2 and 2", ok, d.order.len(), d.posts)
	}
	checkDetector(t, d)
}

// TestDetectorOutOfOrderExpired: a post older than the window that arrived behind a younger
// head stays until the head reaches it, but neither counts towards a run nor is deleted with one.
func TestDetectorOutOfOrderExpired(t *testing.T) {
	t.Parallel()
	for _, channels := range []int{2, 3} {
		d := NewDetector(DupConfig{Channels: channels, Copies: 5, Window: 30 * time.Second})
		observe(d, 2, 10, 1, 100*time.Second, "text:bystander")
		observe(d, 1, 10, 2, 60*time.Second, "text:k") // late, expired relative to what follows
		observe(d, 1, 11, 3, 101*time.Second, "text:k")
		v := observe(d, 1, 12, 4, 102*time.Second, "text:k")
		switch channels {
		case 2:
			want := []MessageRef{{11, 3}, {12, 4}}
			if !v.Triggered || !slices.Equal(v.Messages, want) {
				t.Errorf("verdict = %+v, want a trigger deleting %v only", v, want)
			}
		case 3:
			if v.Triggered {
				t.Errorf("the expired copy counted: %+v", v)
			}
		}
	}
}

// TestRecentBound: 100 000 settles hold at most recentMaxSettled settled claims, the earliest
// settled forgotten first and counted; pending claims taken before the flood all still hold.
func TestRecentBound(t *testing.T) {
	t.Parallel()
	r := newRecent()
	at := t0()
	for i := range 1000 {
		if _, ok := r.claimHoneypot(snowflake.ID(1_000_000+i), at); !ok {
			t.Fatal("pending claim refused")
		}
	}
	const settles = 100_000
	forgotten := 0
	for i := range settles {
		u := snowflake.ID(i + 1)
		now := at.Add(time.Duration(i) * time.Millisecond)
		token, ok := r.claimHoneypot(u, now)
		if !ok {
			t.Fatalf("claim of %d refused", u)
		}
		forgotten += r.settleHoneypot(u, token, now)
		if r.settled.len() > recentMaxSettled {
			t.Fatalf("after %d settles %d settled", i+1, r.settled.len())
		}
	}
	if want := settles - recentMaxSettled; forgotten != want {
		t.Errorf("forgotten %d, want %d", forgotten, want)
	}
	if n := len(r.users); n != recentMaxSettled+1000 {
		t.Errorf("entries = %d, want %d settled and 1000 pending", n, recentMaxSettled)
	}
	now := at.Add(settles * time.Millisecond)
	if _, ok := r.claimHoneypot(1, now); !ok {
		t.Error("the earliest settled claim wasn't forgotten")
	}
	if _, ok := r.claimHoneypot(settles, now); ok {
		t.Error("the latest settled claim was forgotten")
	}
	for i := range 1000 {
		if _, ok := r.claimHoneypot(snowflake.ID(1_000_000+i), now.Add(time.Hour)); ok {
			t.Fatalf("pending claim of %d forgotten", 1_000_000+i)
		}
	}
}

// TestRecentForgottenRunStartsNew: a late copy of a run the bound forgot starts a new run.
func TestRecentForgottenRunStartsNew(t *testing.T) {
	t.Parallel()
	r := newRecent()
	r.settled = newRing[settledClaim](1)
	d := NewDetector(DupConfig{Channels: 2, Copies: 5, Window: time.Minute})
	reason := func(Verdict) string { return "r" }
	at := t0()
	post := func(user, ch, msg snowflake.ID) Post {
		return Post{UserID: user, ChannelID: ch, MessageID: msg, Keys: []string{"k"}, At: at}
	}
	r.observe(d, post(1, 1, 1), at, reason)
	_, run, _ := r.observe(d, post(1, 2, 2), at, reason)
	if n := r.settleRun(1, run.token, at); n != 0 {
		t.Fatalf("forgotten %d on the first settle", n)
	}
	token, _ := r.claimHoneypot(2, at)
	if n := r.settleHoneypot(2, token, at); n != 1 {
		t.Fatalf("forgotten %d, want the run", n)
	}
	if _, _, late := r.observe(d, post(1, 3, 3), at, reason); late {
		t.Fatal("copy of a forgotten run is late")
	}
	if v, next, _ := r.observe(d, post(1, 4, 4), at, reason); !v.Triggered || next.token == run.token {
		t.Errorf("copies after the forgotten run: %+v, %+v; want a new run", v, next)
	}
}

// TestRecentStaleEntrySkipped: at the bound, the FIFO entry of a honeypot claim released and
// claimed again is skipped, and doesn't forget the new claim.
func TestRecentStaleEntrySkipped(t *testing.T) {
	t.Parallel()
	r := newRecent()
	r.settled = newRing[settledClaim](3)
	at := t0()
	settle := func(user snowflake.ID) int {
		t.Helper()
		token, ok := r.claimHoneypot(user, at)
		if !ok {
			t.Fatalf("claim of %d refused", user)
		}
		return r.settleHoneypot(user, token, at)
	}
	settle(3) // a held head, so the stale entry isn't expired away
	first, _ := r.claimHoneypot(1, at)
	r.settleHoneypot(1, first, at)
	r.releaseHoneypot(1, first)
	if n := settle(1); n != 0 {
		t.Fatalf("forgotten %d settling the new claim", n)
	}
	if n := settle(4); n != 1 {
		t.Fatalf("forgotten %d, want user 3's", n)
	}
	if n := settle(5); n != 0 {
		t.Errorf("forgotten %d: the stale entry wasn't skipped", n)
	}
	if _, ok := r.claimHoneypot(1, at.Add(recentFor/2)); ok {
		t.Error("the new claim was forgotten")
	}
}

// TestRecentLateCopyAfterRebuild: a late copy is recognised by a detector built after the run.
func TestRecentLateCopyAfterRebuild(t *testing.T) {
	t.Parallel()
	r := newRecent()
	reason := func(Verdict) string { return "r" }
	at := t0()
	post := func(ch, msg snowflake.ID) Post {
		return Post{UserID: 1, ChannelID: ch, MessageID: msg, Keys: []string{"text:spam"}, At: at}
	}
	d := NewDetector(DupConfig{Channels: 2, Copies: 5, Window: time.Minute})
	r.observe(d, post(1, 1), at, reason)
	v, first, _ := r.observe(d, post(2, 2), at, reason)
	if !v.Triggered {
		t.Fatal("no run")
	}
	rebuilt := NewDetector(DupConfig{Channels: 2, Copies: 5, Window: 2 * time.Minute})
	if _, run, late := r.observe(rebuilt, post(3, 3), at, reason); !late || run.token != first.token {
		t.Errorf("late %v, run %+v; want a late copy of %+v", late, run, first)
	}
}

// TestLateCopyAfterSettingsChange: a late copy is still only deleted after a settings change
// rebuilds the detector.
func TestLateCopyAfterSettingsChange(t *testing.T) {
	t.Parallel()
	h := newHarness(t, baseConfig())
	h.send(message(1, chanA, dupText))
	h.send(message(2, chanB, dupText))
	h.send(message(3, chanC, dupText))
	h.live.Change(func(s *Settings) { s.Dup.Window = 2 * time.Minute })
	before := len(h.rest.Calls())
	h.send(message(4, chanA, dupText))
	if got := h.rest.Methods()[before:]; !slices.Equal(got, []string{discordtest.MethodDeleteMessage}) {
		t.Errorf("calls for the late copy = %v, want one delete", got)
	}
	if n := len(h.rest.Created()); n != 1 {
		t.Errorf("alerts = %d, want only the run's", n)
	}
}

// TestBoundHealth: an eviction inside the window, or a settled claim forgotten early, is
// counted, warned about once a minute and makes health Degraded for a minute.
func TestBoundHealth(t *testing.T) {
	t.Parallel()
	logs := &logtest.Log{}
	tc := clocktest.New(clock())
	d := NewDetector(DupConfig{Channels: 3, Copies: 5, Window: time.Hour})
	d.order = newRing[postSlot](2)
	m := &Module{
		settings: core.Fixed(Settings{}), queue: newActionQueue(tc.Now, actionQueueBytes, nil, nil, slog.New(logs)), now: tc.Now,
		log: slog.New(logs), recent: newRecent(), dup: d, notice: newNoticeState(),
	}
	for i := range 5 {
		observe(d, snowflake.ID(i+1), 10, snowflake.ID(i+1), time.Duration(i)*time.Second, "text:x")
		m.noteEvictions(t.Context(), d)
	}
	h := m.Health(t.Context())
	if h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "Too many messages: duplicates checked over 1s only" {
		t.Errorf("health %s %q, want Degraded, window cut to 1s", h.Worst(), healthtest.Problems(&h))
	}
	if healthtest.Figure(&h, "Messages forgotten early") != "3" || healthtest.Figure(&h, "Messages remembered") != "2" {
		t.Errorf("figures = %+v", h.Groups)
	}
	if n := len(logs.At(slog.LevelWarn, "")); n != 1 {
		t.Errorf("warnings = %d, want 1", n)
	}

	tc.Advance(time.Minute)
	m.noteForgotten(t.Context(), 4)
	h = m.Health(t.Context())
	if h.Worst() != core.StateDegraded || healthtest.Problems(&h) != "Too many spammers at once: some may be counted twice" ||
		healthtest.Figure(&h, "Spammers forgotten early") != "4" {
		t.Errorf("health %s %q %+v, want Degraded, claims forgotten", h.Worst(), healthtest.Problems(&h), h.Groups)
	}
	if n := len(logs.At(slog.LevelWarn, "")); n != 3 { // the evictions held back, then the claims
		t.Errorf("warnings = %d, want 3", n)
	}
	tc.Advance(time.Minute)
	if h = m.Health(t.Context()); h.Worst() != core.StateOK {
		t.Errorf("health %s %q a minute later, want OK", h.Worst(), healthtest.Problems(&h))
	}
}
