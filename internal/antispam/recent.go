package antispam

import (
	"hash/maphash"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// recentFor is how long anti-spam remembers acting on a user, from the action's outcome.
// Messages already sent when the action landed (the rest of a burst, copies still on their way)
// arrive well within it and get no second ban, timeout, case or alert. No longer: a member let back
// in or a timeout lifted by hand is acted on again.
const recentFor = time.Minute

// recentMaxSettled is the most settled claims recent holds. Reaching it takes 273 actions settling
// a second for recentFor; a real raid settles a few thousand.
const recentMaxSettled = 16_384

// recent remembers whom anti-spam acted on lately: honeypot actions, and duplicate runs with
// the key that triggered them. A claim is pending while its action is queued or running, then
// settled (held for recentFor from the outcome) or released (the next trigger acts again).
// Pending claims are never forgotten: the action queue bounds them. Settled claims enter a FIFO
// in settle order, which is expiry order; its head is their only removal path, on expiry or, at
// recentMaxSettled, early (counted). It is safe for concurrent use: a user's messages are
// ordered by the chain, but an app's message attributed to them runs on the app's key. Time is
// a parameter.
type recent struct {
	mu      sync.Mutex
	users   map[snowflake.ID]*recentUser
	seq     uint64 // claim tokens
	seed    maphash.Seed
	settled ring[settledClaim]
	due     []leftover // of the bans whose claims have ended, until takeDue
}

type recentUser struct {
	honeypot claim
	runs     []heldRun
}

// empty reports whether u holds no claim, so its entry can go.
func (u *recentUser) empty() bool { return u.honeypot.token == 0 && len(u.runs) == 0 }

// actedOn reports whether the claim of a ban, or of a run other than token that went ahead, holds.
func (u *recentUser) actedOn(token uint64, now time.Time) bool {
	return u.honeypot.acted && u.honeypot.held(now) || slices.ContainsFunc(u.runs, func(d heldRun) bool {
		return d.token != token && d.acted && d.held(now)
	})
}

// claim is one burst claim: pending until its action settles or releases it. token tells a
// claim from a later one, so a late settle or release leaves that one alone.
type claim struct {
	token   uint64
	pending bool
	until   time.Time
	acted   bool      // it banned the member (honeypotActed) or is a run that went ahead (startRun)
	left    *leftover // a honeypot claim's: what its ban may leave up; nil in Shadow
}

// held reports whether c still holds at now.
func (c claim) held(now time.Time) bool { return c.pending || now.Before(c.until) }

// heldRun is a duplicate run anti-spam acted on: later copies carrying its key (hashed with
// recent's seed) are deleted with its reason.
type heldRun struct {
	claim
	key    uint64
	reason string
}

// dupRun is a run as observe reports it: its claim's token and the reason its copies are deleted
// with.
type dupRun struct {
	token  uint64
	reason string
}

// settledClaim is a settled claim's place in the FIFO. An entry whose claim no longer has its
// token and until (released, re-claimed or settled again) is skipped.
type settledClaim struct {
	user  snowflake.ID
	token uint64
	until time.Time
}

func newRecent() *recent {
	return &recent{
		users: map[snowflake.ID]*recentUser{}, seed: maphash.MakeSeed(),
		settled: newRing[settledClaim](recentMaxSettled),
	}
}

func (r *recent) newClaim() claim {
	r.seq++
	return claim{token: r.seq, pending: true}
}

// entry returns id's entry, adding an empty one. r.mu must be held.
func (r *recent) entry(id snowflake.ID) *recentUser {
	u := r.users[id]
	if u == nil {
		u = &recentUser{}
		r.users[id] = u
	}
	return u
}

// dropIfEmpty deletes id's entry if it holds no claim. r.mu must be held.
func (r *recent) dropIfEmpty(id snowflake.ID, u *recentUser) {
	if u.empty() {
		delete(r.users, id)
	}
}

// find returns user's claim token (honeypot or run; tokens are unique) and its entry, nil if
// gone. r.mu must be held. The pointer is valid until claims are next removed.
func (r *recent) find(user snowflake.ID, token uint64) (*recentUser, *claim) {
	u := r.users[user]
	if u == nil || token == 0 { // 0 is no claim's: an empty honeypot claim would match it
		return nil, nil
	}
	if u.honeypot.token == token {
		return u, &u.honeypot
	}
	for i := range u.runs {
		if u.runs[i].token == token {
			return u, &u.runs[i].claim
		}
	}
	return nil, nil
}

// lookup returns the settled claim e stands for, nil if the entry is stale. r.mu must be held.
func (r *recent) lookup(e settledClaim) (*recentUser, *claim) {
	u, c := r.find(e.user, e.token)
	if c == nil || c.pending || !c.until.Equal(e.until) {
		return nil, nil
	}
	return u, c
}

// popSettled removes the FIFO's head and the claim it stands for, if any, deleting the user's
// entry when that empties it. It reports whether the claim was still held at now. r.mu must be
// held and the FIFO not empty.
func (r *recent) popSettled(now time.Time) (held bool) {
	e := r.settled.front()
	r.settled.pop()
	u, c := r.lookup(e)
	if c == nil {
		return false
	}
	held = c.held(now)
	if c == &u.honeypot {
		if l := c.left; l != nil && l.ban != nil && len(l.msgs) > 0 {
			r.due = append(r.due, *l)
		}
		u.honeypot = claim{}
	} else {
		u.runs = slices.DeleteFunc(u.runs, func(d heldRun) bool { return d.token == e.token })
	}
	r.dropIfEmpty(e.user, u)
	return held
}

// expire pops settled claims that no longer hold at now, and stale entries, from the FIFO's
// head. r.mu must be held.
func (r *recent) expire(now time.Time) {
	for r.settled.len() > 0 {
		if _, c := r.lookup(r.settled.front()); c != nil && c.held(now) {
			return
		}
		r.popSettled(now)
	}
}

// settle holds user's claim token for recentFor from now, and returns how many settled claims
// the bound forgot early to make room. r.mu must be held.
func (r *recent) settle(user snowflake.ID, token uint64, now time.Time) int {
	if _, c := r.find(user, token); c == nil {
		return 0
	}
	r.expire(now)
	forgotten := 0
	for r.settled.full() {
		if r.popSettled(now) {
			forgotten++
		}
	}
	_, c := r.find(user, token) // found again: the pops may have moved it
	if c == nil {
		return forgotten // it was settled already, and has just gone
	}
	c.pending, c.until = false, now.Add(recentFor)
	r.settled.push(settledClaim{user: user, token: token, until: c.until})
	return forgotten
}

// claimHoneypot reports whether a honeypot action on user may go ahead at now, and the claim's
// token: no unless the user's last claim is released, or settled more than recentFor ago.
func (r *recent) claimHoneypot(user snowflake.ID, now time.Time) (uint64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expire(now)
	u := r.entry(user)
	if u.honeypot.held(now) {
		return 0, false
	}
	u.honeypot = r.newClaim()
	return u.honeypot.token, true
}

// settleHoneypot holds user's honeypot claim token for recentFor from now: its action is done.
// It returns how many settled claims were forgotten early to make room.
func (r *recent) settleHoneypot(user snowflake.ID, token uint64, now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := r.users[user]
	if u == nil || u.honeypot.token != token {
		return 0
	}
	if l := u.honeypot.left; l != nil && l.ban == nil {
		u.honeypot.left = nil // no ban, so nothing it left up
	}
	return r.settle(user, token, now)
}

// releaseHoneypot gives user's honeypot claim token back, so the next honeypot message acts
// again: its action never ran or failed transiently.
func (r *recent) releaseHoneypot(user snowflake.ID, token uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u := r.users[user]; u != nil && u.honeypot.token == token {
		u.honeypot = claim{}
		r.dropIfEmpty(user, u)
	}
}

// observe feeds p to d unless it is a late copy: a post carrying the key of a run its user
// triggered whose claim still holds, which it returns instead; a run that only deleted its copies
// holds no longer than the action it left the member to. A run p triggers is claimed,
// with reason, and returned as the second value; its action settles or releases it by token.
// A user may hold several runs (different keys); one never replaces another. Check and record
// are one step, so two copies can't both start a new run. The keys are hashed with recent's
// own seed, so a detector rebuilt after a settings change still finds the late copies.
// A post that a ban of its user covers isn't looked at: the Verdict only names the ban (noteLeft).
func (r *recent) observe(d *Detector, p Post, now time.Time, reason func(Verdict) string) (Verdict, dupRun, bool) {
	hashes := make([]uint64, len(p.Keys))
	for i, k := range p.Keys {
		hashes[i] = maphash.String(r.seed, k) // the seed never changes: no lock needed
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expire(now)
	if ban := r.noteLeft(p, now); ban != nil {
		return Verdict{Ban: ban}, dupRun{}, false
	}
	if u := r.users[p.UserID]; u != nil {
		for _, run := range u.runs {
			if slices.Contains(hashes, run.key) && run.held(now) && (run.pending || run.acted || u.actedOn(run.token, now)) {
				return Verdict{}, dupRun{token: run.token, reason: run.reason}, true
			}
		}
	}
	v := d.Observe(p)
	if !v.Triggered {
		return v, dupRun{}, false
	}
	run := heldRun{claim: r.newClaim(), key: hashes[slices.Index(p.Keys, v.Key)], reason: reason(v)}
	u := r.entry(p.UserID)
	u.runs = append(u.runs, run)
	return v, dupRun{token: run.token, reason: run.reason}, false
}

// honeypotWaits reports whether user's honeypot action is queued: a run of theirs then goes behind it,
// as whether the run acts depends on what becomes of the ban.
func (r *recent) honeypotWaits(user snowflake.ID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := r.users[user]
	return u != nil && u.honeypot.pending
}

// honeypotActed marks user's honeypot claim token as one that banned them: their runs only delete
// their copies while it holds. A failed or refused ban isn't marked and holds back no run.
func (r *recent) honeypotActed(user snowflake.ID, token uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, c := r.find(user, token); c != nil {
		c.acted = true
	}
}

// startRun reports whether the action of user's run token, starting at now, goes ahead, and marks it
// if so: not while the claim of a ban, or of another run that went ahead, holds. The run then only
// deletes its copies. A run still waiting doesn't count: each would leave the action to the other. A
// user's actions run one at a time, so no two runs go ahead at once.
func (r *recent) startRun(user snowflake.ID, token uint64, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, c := r.find(user, token)
	if c == nil {
		return true
	}
	if u.actedOn(token, now) {
		return false
	}
	c.acted = true
	return true
}

// settleRun holds user's run token for recentFor from now: its action is done. It returns how
// many settled claims were forgotten early to make room.
func (r *recent) settleRun(user snowflake.ID, token uint64, now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.settle(user, token, now)
}

// releaseRun forgets user's run token, so its copies are no longer late copies and a new run
// acts again: its action never ran or failed transiently.
func (r *recent) releaseRun(user snowflake.ID, token uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u := r.users[user]; u != nil {
		u.runs = slices.DeleteFunc(u.runs, func(d heldRun) bool { return d.token == token })
		r.dropIfEmpty(user, u)
	}
}
