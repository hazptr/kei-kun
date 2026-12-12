package dashboard

import (
	"maps"
	"time"
)

// Sign-in limits (ADR 0006 §6): a minute's fixed window each, on the dashboard's clock.
const (
	limitWindow   = time.Minute
	exchangeCap   = 30 // token exchanges, across all users
	loginCap      = 60 // sign-ins started, across all clients
	loginCapPerIP = 10 // sign-ins started from one client address
	setupCapPerIP = 60 // GET /api/setup from one client address (the app polls every 5 s)
	// setupAddrs bounds the addresses counted in one window; past it new ones aren't counted (the
	// route only reads the cache, so it needs no overall cap).
	setupAddrs = 4096
	// pruneUsedAt is how many used states are kept before expired ones are pruned.
	pruneUsedAt = 2048
)

// fixedWindow counts events in a window that starts at the first event after the last one
// ended (or after the clock stepped back).
type fixedWindow struct {
	start time.Time
	n     int
}

// roll starts a new window at now if the current one is over, reporting whether it did.
func (f *fixedWindow) roll(now time.Time) bool {
	if now.Sub(f.start) >= limitWindow || now.Before(f.start) {
		f.start, f.n = now, 0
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

// takeSetup counts one GET /api/setup from addr against the per-address limit, reporting false
// and the wait until the window ends when it is spent. The counts go with the window; a window
// holds at most setupAddrs addresses, and one more is let through uncounted.
func (d *Dashboard) takeSetup(addr string) (bool, time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if d.setups.roll(now) {
		clear(d.setupsByAddr)
	}
	n, counted := d.setupsByAddr[addr]
	if n >= setupCapPerIP {
		return false, max(d.setups.start.Add(limitWindow).Sub(now), time.Second)
	}
	if counted || len(d.setupsByAddr) < setupAddrs {
		d.setupsByAddr[addr]++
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
