package actionq

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discorderr"
)

// Per-route pauses on transient Discord failures (ADR 0014 G3b). A module observes each Discord
// call an item makes under a route (Observe); a route whose calls fail transiently After times in
// a row opens: the waiting items that list it are held, keeping their place, claim and bytes,
// until its pause ends; then one item probes it, and the probe's first answer closes the route or
// reopens it for twice as long, at most Max.

const (
	// maxRoutes is how many routes a queue tracks; a route past it is logged once and ignored.
	maxRoutes = 16
	// routeHoldMax is how long after a route first opened it may hold the full period's report,
	// as restlimit clamps a reset.
	routeHoldMax = 10 * time.Minute
)

// Route names a group of a module's Discord calls that fail together (one endpoint family).
type Route string

// PauseConfig is when a route pauses and for how long.
type PauseConfig struct {
	After  int           // transient failures in a row on one route that pause it; 0 never pauses
	Window time.Duration // a failure more than this after the route's previous one counts afresh
	First  time.Duration // the first pause of a route; doubled after each failed probe
	Max    time.Duration // the longest pause
}

// invalid returns what is wrong with c, "" if nothing.
func (c *PauseConfig) invalid() string {
	switch {
	case c.After < 0:
		return fmt.Sprintf("pause after %d failures, want 0 or above", c.After)
	case c.After == 0:
		return ""
	case c.Window <= 0:
		return fmt.Sprintf("pause window %v, want above 0", c.Window)
	case c.First <= 0:
		return fmt.Sprintf("first pause %v, want above 0", c.First)
	case c.Max < c.First:
		return fmt.Sprintf("longest pause %v, want at least the first, %v", c.Max, c.First)
	}
	return ""
}

// routePhase is a route's state.
type routePhase int

const (
	routeClosed  routePhase = iota // calls are made; failures add to the run
	routeOpen                      // paused until its pause ends: its items are held
	routeProbing                   // its pause ended: the next item that lists it probes it
)

func (p routePhase) String() string {
	switch p {
	case routeOpen:
		return "open"
	case routeProbing:
		return "probing"
	case routeClosed:
	}
	return "closed"
}

// outcome is what one observed call tells about its route.
type outcome int

const (
	outcomeIgnored outcome = iota // says nothing about the route
	outcomeSuccess                // the call succeeded
	outcomeAnswer                 // Discord answered: refused, or rate limited after disgo's retries
	outcomeFailure                // a transient failure: a 5xx, a transport failure, a timeout
)

// outcomeOf classifies one call's error.
func outcomeOf(err error) outcome {
	if err == nil {
		return outcomeSuccess
	}
	switch discorderr.Classify(err).Kind {
	case discorderr.ServerError, discorderr.Network, discorderr.Timeout:
		return outcomeFailure
	case discorderr.Refused, discorderr.RateLimited:
		return outcomeAnswer
	case discorderr.Cancelled, discorderr.Other:
	}
	return outcomeIgnored
}

// routeState is one route's state machine.
type routeState struct {
	name     Route
	phase    routePhase
	run      int           // transient failures in a row while closed
	lastFail time.Time     // the run's last failure
	lastErr  error         // and its error, for the opening line (cleared once logged)
	pause    time.Duration // the current pause's length
	until    time.Time     // while open: the pause's end
	openedAt time.Time     // when it last opened from closed
	tries    int           // probes that decided since it opened
	probe    *run          // the running probe, nil if none
	probeAt  time.Time     // when the probe was taken

	successes, answers, failures, ignored int64 // observations, for Stats
}

// RouteStats is one route as Stats reports it; for tests.
type RouteStats struct {
	State string    // "closed", "open" or "probing"
	Run   int       // transient failures in a row while closed
	Until time.Time // while open: the pause's end
	// The route's observations by outcome; ignored ones include those after the item's own
	// context ended and while a global reset was pending.
	Successes, Answers, Failures, Ignored int64
}

// run is one item a worker took: what Observe finds through the item's context.
type run struct {
	q    *Queue
	own  context.Context //nolint:containedctx // Run's own context, whose end makes observations late
	done bool            // finish ran; q.mu
}

// runKey is the context key of the running item.
type runKey struct{}

// Observe records one Discord call's result under route, for the queue running the item ctx
// belongs to (ctx or one derived from it); a no-op outside an item. Never blocks. Call it after
// every Discord call an item makes, with the call's own error (never a join of several).
func Observe(ctx context.Context, route Route, err error) {
	r, _ := ctx.Value(runKey{}).(*run)
	if r == nil {
		return
	}
	r.q.observe(ctx, r, route, outcomeOf(err), err)
}

// Attempt reports whether the running item ctx belongs to may make an optional call on route, a
// route its Item.Routes leave out so that a pause there holds no item (a follow-up whose failure
// doesn't undo the item): false while route is open, or probing with another item's probe
// running; when its pause has ended, the item becomes its probe, whose observation decides. True
// outside an item, without pauses (Config.Pause), and for a route never observed or closed.
func Attempt(ctx context.Context, route Route) bool {
	r, _ := ctx.Value(runKey{}).(*run)
	if r == nil {
		return true
	}
	q := r.q
	q.mu.Lock()
	defer q.mu.Unlock()
	rs := q.routes[route]
	if q.cfg.Pause.After == 0 || rs == nil || r.done {
		return true
	}
	now := q.now()
	q.phaseLocked(rs, now)
	switch {
	case rs.phase == routeOpen, rs.phase == routeProbing && rs.probe != nil && rs.probe != r:
		return false
	case rs.phase == routeProbing && rs.probe == nil:
		q.startProbeLocked(r, []*routeState{rs}, now)
	}
	return true
}

// observe records what r's call on route told. An observation after r finished, after r's own
// context ended or while a global reset is pending says nothing about the route.
func (q *Queue) observe(ctx context.Context, r *run, route Route, o outcome, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if r.done {
		return
	}
	rs := q.routeLocked(ctx, route)
	if rs == nil {
		return
	}
	if o != outcomeIgnored && (r.own.Err() != nil || !q.pausedLocked().IsZero()) {
		o = outcomeIgnored
	}
	switch o {
	case outcomeIgnored:
		rs.ignored++
		return
	case outcomeSuccess:
		rs.successes++
	case outcomeAnswer:
		rs.answers++
	case outcomeFailure:
		rs.failures++
	}
	if q.cfg.Pause.After > 0 {
		q.decideLocked(ctx, rs, r, o, err)
	}
}

// decideLocked moves rs on r's observation o, not ignored, of err. q.mu must be held.
func (q *Queue) decideLocked(ctx context.Context, rs *routeState, r *run, o outcome, err error) {
	now := q.now()
	q.phaseLocked(rs, now)
	switch {
	case rs.phase == routeClosed:
		if o != outcomeFailure {
			rs.run = 0
			return
		}
		if rs.run > 0 && now.Sub(rs.lastFail) > q.cfg.Pause.Window {
			rs.run = 0
		}
		rs.run++
		rs.lastFail, rs.lastErr = now, err
		if rs.run >= q.cfg.Pause.After {
			q.openLocked(ctx, rs, now)
		}
	case rs.probe == r: // the probe's first answer decides
		rs.tries++
		if o == outcomeFailure {
			q.reopenLocked(ctx, rs, now)
		} else {
			q.closeRouteLocked(ctx, rs, now)
		}
	case o != outcomeFailure: // another item's call on it got through
		q.closeRouteLocked(ctx, rs, now)
	}
}

// routeLocked is route's state, created on its first observation; nil past maxRoutes, logged
// once. q.mu must be held.
func (q *Queue) routeLocked(ctx context.Context, route Route) *routeState {
	if rs := q.routes[route]; rs != nil {
		return rs
	}
	if len(q.routes) >= maxRoutes {
		if !q.routesFull {
			q.routesFull = true
			q.log.LogAttrs(ctx, slog.LevelError, "action route ignored: too many routes",
				slog.String("route", string(route)), slog.Int("max", maxRoutes))
		}
		return nil
	}
	rs := &routeState{name: route, pause: q.cfg.Pause.First}
	q.routes[route] = rs
	return rs
}

// phaseLocked moves rs from open to probing once its pause has ended. q.mu must be held.
func (q *Queue) phaseLocked(rs *routeState, now time.Time) {
	if rs.phase == routeOpen && !now.Before(rs.until) {
		rs.phase = routeProbing
	}
}

// openLocked opens the closed rs for the first pause. q.mu must be held.
func (q *Queue) openLocked(ctx context.Context, rs *routeState, now time.Time) {
	rs.phase, rs.pause, rs.tries, rs.probe = routeOpen, q.cfg.Pause.First, 0, nil
	rs.openedAt, rs.until = now, now.Add(rs.pause)
	q.log.LogAttrs(ctx, slog.LevelWarn, "actions paused: transient failures", slog.String("route", string(rs.name)),
		slog.Int("failures", rs.run), slog.Any("err", rs.lastErr), slog.Time("until", rs.until))
	rs.lastErr = nil // keeps no response alive while paused
	q.routeChangedLocked()
}

// reopenLocked reopens rs after its probe failed, for twice the last pause, at most Max. q.mu
// must be held.
func (q *Queue) reopenLocked(ctx context.Context, rs *routeState, now time.Time) {
	rs.phase, rs.probe = routeOpen, nil
	rs.pause = min(2*rs.pause, q.cfg.Pause.Max)
	rs.until = now.Add(rs.pause)
	q.log.LogAttrs(ctx, slog.LevelInfo, "actions pause extended", slog.String("route", string(rs.name)),
		slog.Int("tries", rs.tries), slog.Time("until", rs.until))
	q.routeChangedLocked()
}

// closeRouteLocked closes the open or probing rs; its held items run again. q.mu must be held.
func (q *Queue) closeRouteLocked(ctx context.Context, rs *routeState, now time.Time) {
	q.log.LogAttrs(ctx, slog.LevelInfo, "actions resumed", slog.String("route", string(rs.name)),
		slog.Duration("paused_for", now.Sub(rs.openedAt)), slog.Int("tries", rs.tries),
		slog.Int("held", q.waitingOn[rs.name]))
	rs.phase, rs.run, rs.probe = routeClosed, 0, nil // the next opening starts at First
	q.routeChangedLocked()
}

// routeChangedLocked stores the routes' hold and wakes the workers, after a route's state
// changed. q.mu must be held.
func (q *Queue) routeChangedLocked() {
	q.storeHoldLocked()
	q.broadcastLocked()
}

// heldLocked reports whether it is held by a paused route: one open, or probing with its probe
// running. Otherwise probes are the probing routes it lists, which it would probe. q.mu must be
// held.
func (q *Queue) heldLocked(it *Item, now time.Time) (held bool, probes []*routeState) {
	for _, name := range it.Routes {
		rs := q.routes[name]
		if rs == nil {
			continue
		}
		q.phaseLocked(rs, now)
		switch {
		case rs.phase == routeOpen, rs.phase == routeProbing && rs.probe != nil:
			return true, nil
		case rs.phase == routeProbing:
			probes = append(probes, rs)
		}
	}
	return false, probes
}

// startProbeLocked makes r the probe of each of probes. q.mu must be held.
func (q *Queue) startProbeLocked(r *run, probes []*routeState, now time.Time) {
	for _, rs := range probes {
		rs.probe, rs.probeAt = r, now
	}
	q.storeHoldLocked()
}

// freeProbesLocked frees the probes r still holds (it finished, or panicked, without a deciding
// observation on them), so the next item probes. q.mu must be held.
func (q *Queue) freeProbesLocked(r *run) {
	freed := false
	for _, rs := range q.routes {
		if rs.probe == r {
			rs.probe = nil
			freed = true
		}
	}
	if freed {
		q.storeHoldLocked() // finish wakes the workers
	}
}

// storeHoldLocked stores the latest hold of the routes for hold, each no later than
// routeHoldMax after the route first opened: a paused route (open or probing) with items held
// on it holds until that cap, so the hold runs on unbroken from the pause's end until a worker
// takes the probe (G3c, a G3b race: a hold ending at the pause's end let the period report in
// that instant); otherwise an open route holds until its pause end and a running probe until its
// start plus Config.Timeout; an idle probing route holds nothing. A hold that moved earlier
// re-arms the full period's timer, which was set for the later one. q.mu must be held.
func (q *Queue) storeHoldLocked() {
	var hold time.Time
	for _, rs := range q.routes {
		capAt := rs.openedAt.Add(routeHoldMax)
		var h time.Time
		switch {
		case rs.phase == routeClosed:
			continue
		case q.waitingOn[rs.name] > 0:
			h = capAt
		case rs.phase == routeOpen:
			h = rs.until
		case rs.probe != nil:
			h = rs.probeAt.Add(q.cfg.Timeout)
		default:
			continue
		}
		if capAt.Before(h) {
			h = capAt
		}
		if h.After(hold) {
			hold = h
		}
	}
	var n int64
	if !hold.IsZero() {
		n = hold.UnixNano()
	}
	if q.holdStored != nil {
		q.holdStored(n)
	}
	if old := q.routeHold.Swap(n); n < old && q.full != nil {
		q.full.Recheck() // q.mu before the period's lock, as Note
	}
}

// hold is the full period's Hold: the later of the pending global reset and the routes' hold.
// The period calls it under its lock, from Enqueue's note under q.mu too, so it never takes q.mu.
func (q *Queue) hold() time.Time {
	var at time.Time
	if q.cfg.Global != nil {
		at = q.cfg.Global.Until()
	}
	if n := q.routeHold.Load(); n != 0 {
		if h := time.Unix(0, n); h.After(at) {
			at = h
		}
	}
	return at
}

// openRouteLocked is the first route it lists that is open at now, nil if none. q.mu must be
// held.
func (q *Queue) openRouteLocked(it *Item, now time.Time) *routeState {
	for _, name := range it.Routes {
		if rs := q.routes[name]; rs != nil {
			q.phaseLocked(rs, now)
			if rs.phase == routeOpen {
				return rs
			}
		}
	}
	return nil
}

// takeHeldLocked takes every waiting item that lists a route open at now out of the queue,
// wherever it stands in its key, releasing their bytes, and returns them for dropShutdown,
// oldest first; it records the routes for Drain's error. Drain is the caller, or a worker after
// Drain began. q.mu must be held.
func (q *Queue) takeHeldLocked(now time.Time) []Item {
	anyOpen := false
	for _, rs := range q.routes {
		q.phaseLocked(rs, now)
		anyOpen = anyOpen || rs.phase == routeOpen
	}
	if !anyOpen || q.queued == 0 {
		return nil
	}
	var left []Item
	for k, kq := range q.keys {
		kept := kq.items[:0]
		for i := range kq.items {
			if rs := q.openRouteLocked(&kq.items[i], now); rs != nil {
				q.routesLeft[rs.name] = true
				left = append(left, kq.items[i])
			} else {
				kept = append(kept, kq.items[i])
			}
		}
		clear(kq.items[len(kept):])
		kq.items = kept
		if len(kq.items) == 0 && !kq.running {
			delete(q.keys, k)
		}
	}
	if len(left) == 0 {
		return nil
	}
	q.ready = slices.DeleteFunc(q.ready, func(k snowflake.ID) bool {
		kq := q.keys[k]
		if kq == nil {
			return true
		}
		if len(kq.items) == 0 { // a ready key isn't running; deleted above
			kq.ready = false
			return true
		}
		return false
	})
	slices.SortStableFunc(left, func(a, b Item) int { return a.queuedAt.Compare(b.queuedAt) })
	var size int64
	for i := range left {
		size += left[i].Size
	}
	q.leftWaitingLocked(left)
	q.releaseLocked(size)
	q.addPendingLocked(-len(left))
	q.shutdownLeft += len(left)
	q.broadcastLocked()
	return left
}

// leftWaitingLocked counts items, taken out of their keys, as no longer waiting. q.mu must be
// held.
func (q *Queue) leftWaitingLocked(items []Item) {
	q.queued -= len(items)
	for i := range items {
		q.countWaitingLocked(&items[i], -1)
	}
}

// countWaitingLocked adds delta to the waiting count of each route it lists; when a paused
// route's count moves between none and some, its hold changes, so it is stored again. q.mu must
// be held.
func (q *Queue) countWaitingLocked(it *Item, delta int) {
	changed := false
	for _, name := range it.Routes {
		before := q.waitingOn[name]
		after := before + delta
		if after <= 0 {
			delete(q.waitingOn, name)
		} else {
			q.waitingOn[name] = after
		}
		if rs := q.routes[name]; rs != nil && rs.phase != routeClosed && (before == 0) != (after <= 0) {
			changed = true
		}
	}
	if changed {
		q.storeHoldLocked()
	}
}

// pauseCauseLocked is Drain's cause for the items it dropped at a pause: the global reset, the
// open routes, or both. q.mu must be held.
func (q *Queue) pauseCauseLocked() error {
	var routes error
	if len(q.routesLeft) > 0 {
		names := make([]string, 0, len(q.routesLeft))
		for _, r := range slices.Sorted(maps.Keys(q.routesLeft)) {
			names = append(names, string(r))
		}
		routes = fmt.Errorf("routes paused (%s)", strings.Join(names, ", "))
	}
	switch {
	case q.pauseLeft && routes != nil:
		return fmt.Errorf("%w; %w", errGlobalLimit, routes)
	case routes != nil:
		return routes
	}
	return errGlobalLimit
}

// waitingOnLocked counts the waiting items that list a route on reports true for. q.mu must be
// held.
func (q *Queue) waitingOnLocked(on func(Route) bool) int {
	n := 0
	for _, kq := range q.keys {
		for i := range kq.items {
			if slices.ContainsFunc(kq.items[i].Routes, on) {
				n++
			}
		}
	}
	return n
}

// sortedRoutesLocked is the routes in name order. q.mu must be held.
func (q *Queue) sortedRoutesLocked() []*routeState {
	out := slices.Collect(maps.Values(q.routes))
	slices.SortFunc(out, func(a, b *routeState) int { return strings.Compare(string(a.name), string(b.name)) })
	return out
}

// pausedRoutesLocked is the Paused routes field: "none", or each route not closed as "<route>
// until <time>" or "<route> probing", in name order. q.mu must be held.
func (q *Queue) pausedRoutesLocked(now time.Time) string {
	var parts []string
	for _, rs := range q.sortedRoutesLocked() {
		q.phaseLocked(rs, now)
		switch rs.phase {
		case routeOpen:
			parts = append(parts, string(rs.name)+" until "+rs.until.UTC().Format(time.RFC3339))
		case routeProbing:
			parts = append(parts, string(rs.name)+" probing")
		case routeClosed:
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// routesDetailLocked is the Degraded text of the paused routes, "" if none makes the queue
// Degraded: those open, and those probing with an item waiting for them or a probe running.
// q.mu must be held.
func (q *Queue) routesDetailLocked(now time.Time) string {
	failing := map[Route]bool{}
	routes := q.sortedRoutesLocked()
	names := make([]string, 0, len(routes))
	var next time.Time
	for _, rs := range routes {
		q.phaseLocked(rs, now)
		switch {
		case rs.phase == routeOpen:
			if next.IsZero() || rs.until.Before(next) {
				next = rs.until
			}
		case rs.phase == routeProbing && (rs.probe != nil || q.waitingOn[rs.name] > 0):
		default:
			continue
		}
		failing[rs.name] = true
		names = append(names, string(rs.name))
	}
	if len(names) == 0 {
		return ""
	}
	try := "probing"
	if !next.IsZero() {
		try = "next try " + next.UTC().Format(time.RFC3339)
	}
	// Counted by a scan, not summed from waitingOn: an item listing two failing routes is one held.
	return fmt.Sprintf("paused: %s failing, %d held, %s", strings.Join(names, ", "),
		q.waitingOnLocked(func(r Route) bool { return failing[r] }), try)
}

// routeStatsLocked is Stats' Routes. q.mu must be held.
func (q *Queue) routeStatsLocked() map[Route]RouteStats {
	if len(q.routes) == 0 {
		return nil
	}
	now := q.now()
	out := make(map[Route]RouteStats, len(q.routes))
	for name, rs := range q.routes {
		q.phaseLocked(rs, now)
		s := RouteStats{
			State: rs.phase.String(), Run: rs.run,
			Successes: rs.successes, Answers: rs.answers, Failures: rs.failures, Ignored: rs.ignored,
		}
		if rs.phase == routeOpen {
			s.Until = rs.until
		}
		out[name] = s
	}
	return out
}
