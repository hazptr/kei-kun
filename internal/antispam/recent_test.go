package antispam

import (
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// TestRecentForgets: entries are dropped once no claim holds them, so memory stays bounded by
// the users acted on within recentFor; a pending claim is never dropped.
func TestRecentForgets(t *testing.T) {
	t.Parallel()
	r := newRecent()
	d := NewDetector(DupConfig{Channels: 2, Copies: 5, Window: time.Minute})
	reason := func(Verdict) string { return "r" }
	at := t0()
	for i := range 100 {
		u := snowflake.ID(1000 + i)
		token, ok := r.claimHoneypot(u, at)
		if !ok {
			t.Fatalf("first claim of %d refused", u)
		}
		r.settleHoneypot(u, token, at)
		r.observe(d, Post{UserID: u + 500, ChannelID: 1, MessageID: 1, Keys: []string{"k"}, At: at}, at, reason)
		v, run, _ := r.observe(d, Post{UserID: u + 500, ChannelID: 2, MessageID: 2, Keys: []string{"k"}, At: at}, at, reason)
		if !v.Triggered {
			t.Fatalf("run of %d didn't trigger", u+500)
		}
		r.startRun(u+500, run.token, at)
		r.settleRun(u+500, run.token, at)
	}
	if _, ok := r.claimHoneypot(2000, at); !ok { // pending, never settled
		t.Fatal("claim of 2000 refused")
	}
	if n := len(r.users); n != 201 {
		t.Fatalf("entries = %d, want 201", n)
	}
	if _, ok := r.claimHoneypot(1000, at.Add(recentFor-time.Second)); ok {
		t.Error("claim within recentFor allowed")
	}

	later := at.Add(recentFor + time.Second)
	if _, ok := r.claimHoneypot(1, later); !ok {
		t.Error("claim of a new user refused")
	}
	if n := len(r.users); n != 2 {
		t.Errorf("entries after expiry = %d, want the new user and the pending claim", n)
	}
	if _, ok := r.claimHoneypot(2000, later); ok {
		t.Error("pending claim expired")
	}
}

// TestRecentClaims: a claim holds while pending however long its action waits, then for
// recentFor from its settling; a released claim lets the next trigger act; a settle or release
// with a stale token leaves the newer claim alone.
func TestRecentClaims(t *testing.T) {
	t.Parallel()
	r := newRecent()
	at := t0()
	first, ok := r.claimHoneypot(1, at)
	if !ok {
		t.Fatal("first claim refused")
	}
	if _, again := r.claimHoneypot(1, at.Add(time.Hour)); again {
		t.Fatal("pending claim expired while its action waited")
	}
	r.releaseHoneypot(1, first)
	second, ok := r.claimHoneypot(1, at.Add(time.Hour))
	if !ok {
		t.Fatal("claim after release refused")
	}
	r.releaseHoneypot(1, first) // stale token
	r.settleHoneypot(1, first, at)
	if _, again := r.claimHoneypot(1, at.Add(2*time.Hour)); again {
		t.Error("stale settle or release ended the newer claim")
	}
	settled := at.Add(2 * time.Hour)
	r.settleHoneypot(1, second, settled)
	if _, again := r.claimHoneypot(1, settled.Add(recentFor-time.Second)); again {
		t.Error("claim within recentFor of settling allowed")
	}
	if _, ok := r.claimHoneypot(1, settled.Add(recentFor)); !ok {
		t.Error("claim recentFor after settling refused")
	}

	d := NewDetector(DupConfig{Channels: 2, Copies: 5, Window: time.Minute})
	reason := func(Verdict) string { return "r" }
	post := func(ch, msg snowflake.ID, dt time.Duration) Post {
		return Post{UserID: 2, ChannelID: ch, MessageID: msg, Keys: []string{"k"}, At: at.Add(dt)}
	}
	r.observe(d, post(1, 1, 0), at, reason)
	v, run, _ := r.observe(d, post(2, 2, time.Second), at, reason)
	if !v.Triggered || v.Key != "k" {
		t.Fatalf("run = %+v, %+v; want a trigger on k", v, run)
	}
	if _, _, late := r.observe(d, post(3, 3, 2*time.Second), at.Add(time.Hour), reason); !late {
		t.Fatal("copy while the run's action is pending isn't late")
	}
	r.releaseRun(2, run.token)
	if _, _, late := r.observe(d, post(4, 4, 3*time.Second), at, reason); late {
		t.Error("copy after the release still late")
	}
	v, next, _ := r.observe(d, post(5, 5, 4*time.Second), at, reason)
	if !v.Triggered {
		t.Fatal("new run after the release didn't trigger")
	}
	r.releaseRun(2, run.token) // stale: the new run stays
	if _, _, late := r.observe(d, post(6, 6, 5*time.Second), at, reason); !late {
		t.Error("stale release forgot the newer run")
	}
	r.startRun(2, next.token, at)
	r.settleRun(2, next.token, at)
	if _, _, late := r.observe(d, post(7, 7, 6*time.Second), at.Add(recentFor-time.Second), reason); !late {
		t.Error("copy within recentFor of settling isn't late")
	}
	if _, _, late := r.observe(d, post(8, 8, 7*time.Second), at.Add(recentFor), reason); late {
		t.Error("copy recentFor after settling still late")
	}
}

// TestRecentRunsKept: a run on another key while one is pending doesn't replace it; both
// claims hold and settle by their own tokens.
func TestRecentRunsKept(t *testing.T) {
	t.Parallel()
	r := newRecent()
	d := NewDetector(DupConfig{Channels: 2, Copies: 5, Window: time.Minute})
	reason := func(Verdict) string { return "r" }
	at := t0()
	post := func(ch, msg snowflake.ID, key string) Post {
		return Post{UserID: 3, ChannelID: ch, MessageID: msg, Keys: []string{key}, At: at.Add(time.Duration(msg) * time.Second)}
	}
	r.observe(d, post(1, 1, "a"), at, reason)
	_, first, _ := r.observe(d, post(2, 2, "a"), at, reason)
	r.observe(d, post(1, 3, "b"), at, reason)
	v, second, _ := r.observe(d, post(2, 4, "b"), at, reason)
	if !v.Triggered || first.token == second.token {
		t.Fatalf("runs = %+v, %+v; want two", first, second)
	}
	for key, want := range map[string]uint64{"a": first.token, "b": second.token} {
		if _, run, late := r.observe(d, post(3, 5, key), at, reason); !late || run.token != want {
			t.Errorf("copy on %s: late %v, run %+v; want late on its own run", key, late, run)
		}
	}
	r.startRun(3, first.token, at)
	r.settleRun(3, first.token, at)
	r.releaseRun(3, second.token)
	if _, _, late := r.observe(d, post(4, 6, "a"), at.Add(recentFor/2), reason); !late {
		t.Error("settled run forgotten")
	}
	if _, _, late := r.observe(d, post(4, 7, "b"), at.Add(recentFor/2), reason); late {
		t.Error("released run still held")
	}
}
