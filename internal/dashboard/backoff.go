package dashboard

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"
)

// The failure backoff (ADR 0006, signin-backoff amendment): failLimit failed callbacks from one
// client address within failWindow block its sign-in for firstBlock; a block starting within
// blockMemory of the last one's end lasts twice as long, up to maxBlock.
const (
	failLimit   = 5
	failWindow  = 10 * time.Minute
	firstBlock  = 15 * time.Minute
	maxBlock    = time.Hour
	blockMemory = 24 * time.Hour
	// backoffCap is the most client addresses kept; past it expired ones are pruned, then
	// evictBatch evicted (evictionOrder).
	backoffCap = 4096
	evictBatch = backoffCap / 16
)

// failRecord is one client address's failures and blocks.
type failRecord struct {
	fails  []time.Time   // failures within failWindow, oldest first, fewer than failLimit
	until  time.Time     // when the current or last block ends; zero: none yet
	length time.Duration // the last block's length
}

// expires is when r holds nothing more: its last failure out of the window, its last block
// out of memory.
func (r *failRecord) expires() time.Time {
	var end time.Time
	if n := len(r.fails); n > 0 {
		end = r.fails[n-1].Add(failWindow)
	}
	if !r.until.IsZero() {
		if e := r.until.Add(blockMemory); e.After(end) {
			end = e
		}
	}
	return end
}

// backoff counts failed sign-ins per client address (clientOf's key) and blocks addresses
// with too many. It lives in memory, at most backoffCap addresses; times come from the
// caller (the dashboard's clock). The check and the count are apart: callbacks already past
// the check when a block starts still finish, so a block can trail the requests in flight.
type backoff struct {
	mu    sync.Mutex
	addrs map[string]*failRecord
}

func newBackoff() *backoff { return &backoff{addrs: map[string]*failRecord{}} }

// blocked reports whether addr's sign-in is blocked at now.
func (b *backoff) blocked(addr string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.addrs[addr]
	return r != nil && now.Before(r.until)
}

// fail counts a failed sign-in from addr at now. When it is the failLimit-th within failWindow
// it starts a block and returns its length: firstBlock, or twice the last block (at most
// maxBlock) when that one ended less than blockMemory ago. Otherwise it returns 0.
func (b *backoff) fail(addr string, now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.addrs[addr]
	if r == nil {
		b.makeRoom(now)
		r = &failRecord{}
		b.addrs[addr] = r
	}
	if now.Before(r.until) {
		return 0 // blocked requests stop before they can fail
	}
	r.fails = slices.DeleteFunc(r.fails, func(t time.Time) bool { return now.Sub(t) >= failWindow || now.Before(t) })
	r.fails = append(r.fails, now)
	if len(r.fails) < failLimit {
		return 0
	}
	length := firstBlock
	if !r.until.IsZero() && now.Sub(r.until) < blockMemory {
		length = min(2*r.length, maxBlock)
	}
	r.fails, r.until, r.length = nil, now.Add(length), length
	return length
}

// succeed drops addr's failures: a sign-in from it succeeded. Its block history stays, so the
// next block within blockMemory still doubles; an address without one is forgotten.
func (b *backoff) succeed(addr string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.addrs[addr]
	switch {
	case r == nil:
	case r.until.IsZero():
		delete(b.addrs, addr)
	default:
		r.fails = nil
	}
}

// makeRoom keeps a new address within backoffCap: at the cap, expired addresses are pruned,
// and if that frees nothing, the evictBatch addresses first in eviction order go at once, so
// a full map costs one sort per evictBatch new addresses rather than a scan per address.
func (b *backoff) makeRoom(now time.Time) {
	if len(b.addrs) < backoffCap {
		return
	}
	maps.DeleteFunc(b.addrs, func(_ string, r *failRecord) bool { return !now.Before(r.expires()) })
	if len(b.addrs) < backoffCap {
		return
	}
	for _, addr := range b.evictionOrder(now)[:evictBatch] {
		delete(b.addrs, addr)
	}
}

// evictionOrder lists the addresses in the order they are dropped when the map is full of
// live ones: failures only first, then ended blocks still remembered for the doubling, then
// live blocks; within each, the soonest to expire (for live blocks, to end) first. So filling
// the map with fresh addresses lifts no block and forgets no block history while entries with
// only failures remain.
func (b *backoff) evictionOrder(now time.Time) []string {
	const (
		failuresOnly = iota
		endedBlock
		liveBlock
	)
	type entry struct {
		addr  string
		class int
		at    time.Time
	}
	entries := make([]entry, 0, len(b.addrs))
	for addr, r := range b.addrs {
		e := entry{addr: addr, class: failuresOnly, at: r.expires()}
		switch {
		case now.Before(r.until):
			e.class, e.at = liveBlock, r.until
		case !r.until.IsZero():
			e.class = endedBlock
		}
		entries = append(entries, e)
	}
	slices.SortFunc(entries, func(x, y entry) int {
		if x.class != y.class {
			return x.class - y.class
		}
		return x.at.Compare(y.at)
	})
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.addr
	}
	return out
}

// size is how many addresses are kept.
func (b *backoff) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.addrs)
}

// isFailure reports whether a callback landing on loc may count against its address: denied
// (not staff) and expired (once the cookie opened and held the state: a reused state, a missing
// code, a code Discord refused). Cancelled, busy, unavailable and blocked don't.
func isFailure(loc string) bool {
	return loc == signinDenied || loc == signinExpired
}

// noteFailure counts a failed callback from addr and, when that starts a block, logs it once at
// info with the address's hash.
func (d *Dashboard) noteFailure(r *http.Request, addr string) {
	if length := d.backoff.fail(addr, d.now()); length > 0 {
		d.log.InfoContext(r.Context(), "sign-in blocked", slog.String("request_id", stateOf(r).id),
			slog.String("client_hash", d.addrHash(addr)), slog.Duration("block", length))
	}
}

// addrHashLen is how many hex digits of an address's hash are logged.
const addrHashLen = 12

// addrHash names a client address in logs without showing it: an HMAC-SHA256 under a key the
// process draws at start, truncated, so one process's lines about one address correlate and
// the address can't be recovered from the log by hashing candidates.
func (d *Dashboard) addrHash(addr string) string {
	m := hmac.New(sha256.New, d.addrHashKey)
	m.Write([]byte(addr)) // a hash.Hash never fails to write
	return hex.EncodeToString(m.Sum(nil))[:addrHashLen]
}
