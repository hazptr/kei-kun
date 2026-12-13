package discordtest

import (
	"runtime/debug"
	"testing"
)

// Allowed is a REST method a Forbid window lets through, and why. Make one with Allow.
type Allowed struct {
	method string
	why    string
}

// Allow permits method during a Forbid window; why names the exception and its ADR.
func Allow(method, why string) Allowed { return Allowed{method: method, why: why} }

// window is an open Forbid window: the test it fails and the methods it lets through.
type window struct {
	tb    testing.TB
	allow map[string]bool
}

// Forbid fails tb on any REST call made until the returned func runs, except the allowed ones.
//
// It is the seam test of ADR 0014 §2: event handlers and chain steps never call Discord. The
// window, not the goroutine, decides, so run the handlers inside it with no jobs started (no
// log post is sent and no queued action runs until the test runs them after done). Every call
// is still recorded, allowed or not, and goes through as it would outside the window. It sees
// only calls made through r.
//
// It covers the handler calls that return before done: a goroutine a handler spawned may call
// after done and go unseen. The seam relies on the rule that a module starts no goroutines for
// events (code-standard, Concurrency); a test whose handlers wake a job calls synctest.Wait
// before done. A static check (ADR 0014 G7) could flag a go statement under a handler.
//
// done is safe to call more than once and also runs at tb's cleanup, so a test that stops early
// leaves no window open behind its own failure; only one window is open at a time.
func (r *Rest) Forbid(tb testing.TB, allow ...Allowed) (done func()) {
	tb.Helper()
	w := &window{tb: tb, allow: make(map[string]bool, len(allow))}
	for _, a := range allow {
		if a.method == "" || a.why == "" {
			tb.Errorf("discordtest: Allow(%q, %q) needs a method and a reason", a.method, a.why)
			continue
		}
		w.allow[a.method] = true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.forbid != nil {
		tb.Errorf("discordtest: Forbid while a window is open")
		return func() {}
	}
	r.forbid = w
	done = func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.forbid == w {
			r.forbid = nil
		}
	}
	tb.Cleanup(done)
	return done
}

// check fails the window's test if c isn't allowed. A nil window (none open) allows all. The
// stack names the handler that made the call, which may run on another goroutine.
func (w *window) check(c Call) {
	if w == nil || w.allow[c.Method] {
		return
	}
	w.tb.Errorf("discordtest: REST call %s inside a Forbid window (guild %d, channel %d, message %d, user %d): "+
		"handlers never call Discord, ADR 0014 §1\n%s", c.Method, c.GuildID, c.ChannelID, c.MessageID, c.UserID, debug.Stack())
}
