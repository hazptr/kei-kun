package antispam

import (
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// recentFor is how long anti-spam remembers acting on a user, from the action's outcome.
// Messages already sent when the action landed (the rest of a burst, copies still on their way)
// arrive well within it and get no second ban, timeout, case or alert.
const recentFor = 10 * time.Minute

// recent remembers whom anti-spam acted on lately: honeypot actions, and duplicate runs with
// the key that triggered them. A claim is pending while its action is queued or running, then
// settled (held for recentFor from the outcome) or released (the next trigger acts again). It
// is safe for concurrent use: a user's messages are ordered by the chain, but an app's message
// attributed to them runs on the app's key. Time is a parameter.
type recent struct {
	mu        sync.Mutex
	users     map[snowflake.ID]*recentUser
	seq       uint64 // claim tokens
	lastSweep time.Time
}

type recentUser struct {
	honeypot claim
	runs     []dupRun // runs whose claim still holds, oldest first
}

// claim is one burst claim: pending until its action settles or releases it. token tells a
// claim from a later one, so a late settle or release leaves that one alone.
type claim struct {
	token   uint64
	pending bool
	until   time.Time
}

// held reports whether c still holds at now.
func (c claim) held(now time.Time) bool { return c.pending || now.Before(c.until) }

// dupRun is a duplicate run anti-spam acted on: later copies carrying its key are deleted
// with its reason.
type dupRun struct {
	claim
	key    string
	reason string
}

func newRecent() *recent { return &recent{users: map[snowflake.ID]*recentUser{}} }

// entry returns id's entry, adding an empty one if create is set (nil otherwise), after
// dropping entries no claim holds now and then. r.mu must be held.
func (r *recent) entry(id snowflake.ID, now time.Time, create bool) *recentUser {
	if now.Sub(r.lastSweep) > recentFor {
		for uid, u := range r.users {
			if !u.honeypot.held(now) && !slices.ContainsFunc(u.runs, func(d dupRun) bool { return d.held(now) }) {
				delete(r.users, uid)
			}
		}
		r.lastSweep = now
	}
	u := r.users[id]
	if u == nil && create {
		u = &recentUser{}
		r.users[id] = u
	}
	return u
}

func (r *recent) newClaim() claim {
	r.seq++
	return claim{token: r.seq, pending: true}
}

// claimHoneypot reports whether a honeypot action on user may go ahead at now, and the claim's
// token: no unless the user's last claim is released, or settled more than recentFor ago.
func (r *recent) claimHoneypot(user snowflake.ID, now time.Time) (uint64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := r.entry(user, now, true)
	if u.honeypot.held(now) {
		return 0, false
	}
	u.honeypot = r.newClaim()
	return u.honeypot.token, true
}

// settleHoneypot holds user's honeypot claim token for recentFor from now: its action is done.
func (r *recent) settleHoneypot(user snowflake.ID, token uint64, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u := r.users[user]; u != nil && u.honeypot.token == token {
		u.honeypot.pending, u.honeypot.until = false, now.Add(recentFor)
	}
}

// releaseHoneypot gives user's honeypot claim token back, so the next honeypot message acts
// again: its action never ran or failed transiently.
func (r *recent) releaseHoneypot(user snowflake.ID, token uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u := r.users[user]; u != nil && u.honeypot.token == token {
		u.honeypot = claim{}
	}
}

// observe feeds p to d unless it is a late copy: a post carrying the key of a run its user
// triggered whose claim still holds, which it returns instead. A run p triggers is claimed,
// with reason, and returned as the second value; its action settles or releases it by token.
// A user may hold several runs (different keys); one never replaces another. Check and record
// are one step, so two copies can't both start a new run.
func (r *recent) observe(d *Detector, p Post, now time.Time, reason func(Verdict) string) (Verdict, dupRun, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u := r.entry(p.UserID, now, false); u != nil {
		u.runs = slices.DeleteFunc(u.runs, func(d dupRun) bool { return !d.held(now) })
		for _, run := range u.runs {
			if slices.Contains(p.Keys, run.key) {
				return Verdict{}, run, true
			}
		}
	}
	v := d.Observe(p)
	if !v.Triggered {
		return v, dupRun{}, false
	}
	run := dupRun{claim: r.newClaim(), key: v.Key, reason: reason(v)}
	u := r.entry(p.UserID, now, true)
	u.runs = append(u.runs, run)
	return v, run, false
}

// findRun returns user's run token, nil if gone. r.mu must be held.
func (r *recent) findRun(user snowflake.ID, token uint64) *dupRun {
	u := r.users[user]
	if u == nil {
		return nil
	}
	for i := range u.runs {
		if u.runs[i].token == token {
			return &u.runs[i]
		}
	}
	return nil
}

// settleRun holds user's run token for recentFor from now: its action is done.
func (r *recent) settleRun(user snowflake.ID, token uint64, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if run := r.findRun(user, token); run != nil {
		run.pending, run.until = false, now.Add(recentFor)
	}
}

// releaseRun forgets user's run token, so its copies are no longer late copies and a new run
// acts again: its action never ran or failed transiently.
func (r *recent) releaseRun(user snowflake.ID, token uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u := r.users[user]; u != nil {
		u.runs = slices.DeleteFunc(u.runs, func(d dupRun) bool { return d.token == token })
	}
}
