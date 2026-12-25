package dashboard

import (
	"maps"
	"time"
)

// Sign-in limits (ADR 0006 §6): a minute's fixed window each, on the dashboard's clock.
const (
	limitWindow = time.Minute
	exchangeCap = 30 // token exchanges, across all users
	// loginCap is sign-ins started, across all clients: one costs no request and no database, so it only
	// bounds loginsByAddr, and a few addresses can't use it up for everyone.
	loginCap      = 600
	loginCapPerIP = 10 // sign-ins started from one client address
	// publicCapPerIP is each public route's limit per client address (the app polls /api/setup
	// every 5 s).
	publicCapPerIP = 60
	// publicAddrs bounds the addresses counted in one window; past it new ones aren't counted (the
	// public routes only read the cache, so they need no overall cap).
	publicAddrs = 4096
	// pruneUsedAt is how many used states are kept before expired ones are pruned.
	pruneUsedAt = 2048
)

// window is a fixed window of limitWindow that starts at the first event after the last one
// ended (or after the clock stepped back).
type window struct {
	start time.Time
}

// roll starts a new window at now if the current one is over, reporting whether it did.
func (w *window) roll(now time.Time) bool {
	if now.Sub(w.start) >= limitWindow || now.Before(w.start) {
		w.start = now
		return true
	}
	return false
}

// wait is the time from now until the window ends, at least a second (a Retry-After).
func (w *window) wait(now time.Time) time.Duration {
	return max(w.start.Add(limitWindow).Sub(now), time.Second)
}

// fixedWindow counts events in a window.
type fixedWindow struct {
	window
	n int
}

// roll starts a new window at now, its count at zero, if the current one is over, reporting
// whether it did.
func (f *fixedWindow) roll(now time.Time) bool {
	if f.window.roll(now) {
		f.n = 0
		return true
	}
	return false
}

// takeExchange counts one token exchange against the global cap, reporting false when the
// window's exchanges are spent.
func (d *Dashboard) takeExchange() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.exchanges.roll(d.now())
	if d.exchanges.n >= exchangeCap {
		return false
	}
	d.exchanges.n++
	return true
}

// takeLogin counts one sign-in start from addr against the global and the per-address limit,
// reporting false when either is spent. The per-address counts go with the window, so they
// hold at most loginCap addresses.
func (d *Dashboard) takeLogin(addr string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.logins.roll(d.now()) {
		clear(d.loginsByAddr)
	}
	if d.logins.n >= loginCap || d.loginsByAddr[addr] >= loginCapPerIP {
		return false
	}
	d.logins.n++
	d.loginsByAddr[addr]++
	return true
}

// takeSetup counts one GET /api/setup from addr (takePublic).
func (d *Dashboard) takeSetup(addr string) (bool, time.Duration) {
	return d.takePublic(&d.setups, addr)
}

// takeBrand counts one GET /api/brand from addr (takePublic), apart from /api/setup's count.
func (d *Dashboard) takeBrand(addr string) (bool, time.Duration) {
	return d.takePublic(&d.brands, addr)
}

// addrWindow is one public route's fixed window and its counts per client address.
type addrWindow struct {
	window
	byAddr map[string]int
}

// takePublic counts one request to a public route from addr against the per-address limit
// in l, reporting false and the wait until the window ends when it is spent. The counts go with
// the window; a window holds at most publicAddrs addresses, and one more is let through
// uncounted.
func (d *Dashboard) takePublic(l *addrWindow, addr string) (bool, time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if l.roll(now) {
		clear(l.byAddr)
	}
	n, counted := l.byAddr[addr]
	if n >= publicCapPerIP {
		return false, l.wait(now)
	}
	if counted || len(l.byAddr) < publicAddrs {
		l.byAddr[addr]++
	}
	return true, 0
}

// useState records ls's state as used until it expires, reporting false if it was used
// already: a login cookie reaches Discord once. Expired entries go as new ones come; the
// sign-in start limit bounds how many can be live.
func (d *Dashboard) useState(ls loginState) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if _, used := d.usedStates[ls.State]; used {
		return false
	}
	if len(d.usedStates) >= pruneUsedAt {
		maps.DeleteFunc(d.usedStates, func(_ string, exp time.Time) bool { return !now.Before(exp) })
	}
	d.usedStates[ls.State] = time.Unix(ls.Expires, 0)
	return true
}
