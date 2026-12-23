package binding

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

const (
	tickEvery    = time.Minute
	leaveTimeout = 5 * time.Second
	// memberWait bounds how long the job's end waits for a running member request.
	memberWait = 5 * time.Second
	// maxCheckGap ends a run of answered checks: a longer gap could hide a public window.
	maxCheckGap = tickEvery + 30*time.Second
	// bindTimeout bounds the store's commit.
	bindTimeout = 5 * time.Second
	// sinceMargin is added to the first private answer's Date (whole seconds) for privateSince.
	sinceMargin = 3 * time.Second
)

// Jobs implements core.Worker: job guard works the pending map on each wake and every minute.
// Started unbound, it decides and leaves until it binds, then returns; started bound, it leaves
// other servers and requests the bound server's members until ctx ends.
func (g *Guard) Jobs() []core.Job {
	return []core.Job{{Name: "guard", Run: g.run}}
}

func (g *Guard) run(ctx context.Context) error {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	g.retryLeaves() // a leave cut by the previous run's end needn't wait for the tick
	g.mu.Lock()
	bound := g.bound
	g.mu.Unlock()
	if bound != 0 {
		g.runBound(ctx, t.C)
		return nil
	}
	return g.runUnbound(ctx, t.C)
}

func (g *Guard) runUnbound(ctx context.Context, tick <-chan time.Time) error {
	_, _ = g.refresh(ctx) // the outcome is in the guard's state
	for {
		bound, err := g.decideAll(ctx)
		if err != nil || bound {
			return err
		}
		g.leaveAll(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-g.wake:
		case <-tick:
			_, _ = g.refresh(ctx) // the outcome is in the guard's state
			g.retryLeaves()
		}
	}
}

func (g *Guard) runBound(ctx context.Context, tick <-chan time.Time) {
	defer g.awaitMembers()
	for {
		g.leaveAll(ctx)
		g.requestMembers(ctx)
		select {
		case <-ctx.Done():
			return
		case <-g.wake:
		case <-tick:
			g.retryLeaves()
		}
	}
}

// refresh runs the application check and records it: a private answer starts privateSince at
// its Date plus sinceMargin (Date has whole seconds; rounding up never admits an earlier join)
// unless a run of answered checks, none more than maxCheckGap apart, is going on; a public answer
// or a failure clears it. A check cut by ctx's end changes nothing. It reports the answer and
// whether the check answered.
func (g *Guard) refresh(ctx context.Context) (Answer, bool) {
	a, err := g.check.Check(ctx)
	if err != nil && ctx.Err() != nil {
		return Answer{}, false
	}
	now := g.now()
	g.mu.Lock()
	g.lastCheck = now
	becamePublic, firstFailure := false, false
	switch {
	case err != nil:
		firstFailure = g.failing == ""
		g.privateSince, g.lastOK, g.failing = time.Time{}, false, err.Error()
	case a.Public:
		g.privateSince, g.failing = time.Time{}, ""
		becamePublic = !g.answered || !g.public
		g.answered, g.public, g.lastOK, g.lastAnswered = true, true, true, now
	default:
		if gap(g.lastAnswered, now) > maxCheckGap {
			g.privateSince = time.Time{}
		}
		g.failing = ""
		if g.privateSince.IsZero() {
			g.privateSince = a.Date.Add(sinceMargin)
		}
		g.answered, g.public, g.lastOK, g.lastAnswered = true, false, true, now
	}
	g.mu.Unlock()
	switch {
	case err != nil && firstFailure:
		g.log.WarnContext(ctx, "binding: application check failed", slog.Any("err", err))
		return Answer{}, false
	case err != nil:
		g.log.DebugContext(ctx, "binding: application check failed", slog.Any("err", err))
		return Answer{}, false
	case becamePublic:
		g.log.WarnContext(ctx, "binding: public bot on")
	}
	return a, true
}

// decideAll decides the pending servers in JoinedAt order until one binds. A store failure is
// returned; that server stays pending.
func (g *Guard) decideAll(ctx context.Context) (bool, error) {
	for {
		id, e, ok := g.nextDecision()
		if !ok || stopped(ctx) {
			return false, nil
		}
		bound, err := g.decide(ctx, id, e)
		if err != nil || bound {
			return bound, err
		}
	}
}

// nextDecision is the pending decision with the earliest JoinedAt.
func (g *Guard) nextDecision() (snowflake.ID, entry, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var (
		best   snowflake.ID
		bestE  entry
		picked bool
	)
	for id, e := range g.pending {
		if e.leave {
			continue
		}
		if !picked || e.joinedAt.Before(bestE.joinedAt) || (e.joinedAt.Equal(bestE.joinedAt) && id < best) {
			best, bestE, picked = id, e, true
		}
	}
	return best, bestE, picked
}

// decide decides one server while unbound: left without a check when it joined outside the
// current private run; left when a fresh check fails or says public; bound otherwise.
func (g *Guard) decide(ctx context.Context, id snowflake.ID, e entry) (bool, error) {
	g.mu.Lock()
	since, public := g.privateSince, g.lastOK && g.public
	g.mu.Unlock()
	if since.IsZero() || since.After(e.joinedAt) {
		reason := reasonBeforeCheck
		if public {
			reason = reasonPublicBot
		}
		g.markLeave(id, e.seq, reason)
		return false, nil
	}
	a, ok := g.refresh(ctx)
	switch {
	case !ok && stopped(ctx):
		return false, nil
	case !ok:
		g.markLeave(id, e.seq, reasonCheckFailed)
		return false, nil
	case a.Public:
		g.markLeave(id, e.seq, reasonPublicBot)
		return false, nil
	}
	// A GuildLeave or a newer event during the check wins.
	if !g.current(id, e.seq) {
		return false, nil
	}
	// The check may have started a new run (a gap): JoinedAt must still be inside it.
	g.mu.Lock()
	since = g.privateSince
	g.mu.Unlock()
	if since.IsZero() || since.After(e.joinedAt) {
		g.markLeave(id, e.seq, reasonBeforeCheck)
		return false, nil
	}
	bctx, cancel := context.WithTimeout(ctx, bindTimeout)
	b, _, err := g.store.Bind(bctx, id)
	cancel()
	switch {
	case err != nil && stopped(ctx): // the job is ending, not failing
		return false, nil
	case err != nil:
		return false, fmt.Errorf("bind %d: %w", id, err)
	}
	g.bind(ctx, b, id, e)
	return true, nil
}

// current reports whether id's pending entry is still the one written by seq.
func (g *Guard) current(id snowflake.ID, seq uint64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.pending[id]
	return ok && e.seq == seq
}

// markLeave turns the decision written by seq into a leave; a newer event, or the server's
// GuildLeave, wins.
func (g *Guard) markLeave(id snowflake.ID, seq uint64, reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.pending[id]
	if !ok || e.seq != seq {
		return
	}
	g.put(id, entry{name: e.name, leave: true, reason: reason})
}

// bind records the stored binding b, made for the decision e of id: every other server the
// pending map or the caches know (cached, unready, unavailable) is marked to leave, and the
// member request is due. The caches are read apart from the gateway loop, so a server among them
// may be gone already: its Unknown Guild isn't counted as left.
func (g *Guard) bind(ctx context.Context, b Binding, id snowflake.ID, e entry) {
	others := map[snowflake.ID]string{}
	for cg := range g.caches.Guilds() {
		others[cg.ID] = cg.Name
	}
	for _, gid := range slices.Concat(g.caches.UnreadyGuildIDs(), g.caches.UnavailableGuildIDs()) {
		if _, ok := others[gid]; !ok {
			others[gid] = ""
		}
	}
	name := e.name
	if b.Guild != id {
		cg, _ := g.caches.Guild(b.Guild)
		name = cg.Name
	}
	g.mu.Lock()
	g.bound = b.Guild
	g.chunkID.Store(uint64(b.Guild))
	g.membersDue = true
	delete(g.pending, b.Guild)
	delete(others, b.Guild)
	for gid, pe := range g.pending {
		if !pe.leave {
			g.put(gid, entry{name: pe.name, leave: true, reason: reasonOtherServer})
		}
		delete(others, gid)
	}
	for gid, n := range others {
		g.put(gid, entry{name: n, leave: true, reason: reasonOtherServer, fromCache: true})
	}
	g.mu.Unlock()
	close(g.boundCh)
	g.log.InfoContext(ctx, "binding: bound", slog.Uint64("guild_id", uint64(b.Guild)),
		slog.String("guild_name", name), slog.String("via", string(b.Via)))
}

// retryLeaves makes failed leaves due again.
func (g *Guard) retryLeaves() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for id, e := range g.pending {
		if e.leave && e.failed {
			e.failed = false
			g.pending[id] = e
		}
	}
}

// leaveAll leaves every pending server whose leave hasn't failed since the last tick. While
// unbound, a check falls due between leaves too, so a long backlog doesn't break the run of
// answered checks.
func (g *Guard) leaveAll(ctx context.Context) {
	type due struct {
		id snowflake.ID
		e  entry
	}
	g.mu.Lock()
	var list []due
	for id, e := range g.pending {
		if e.leave && !e.failed {
			list = append(list, due{id, e})
		}
	}
	g.mu.Unlock()
	slices.SortFunc(list, func(a, b due) int { return cmp.Compare(a.id, b.id) })
	for _, d := range list {
		if ctx.Err() != nil {
			return
		}
		if g.checkDue() {
			_, _ = g.refresh(ctx) // the outcome is in the guard's state
		}
		g.leave(ctx, d.id, d.e)
	}
}

// leave leaves one server, unless its entry changed since the list was taken (a re-add, a
// GuildLeave). Success or Unknown Guild counts as left, except Unknown Guild for a server marked
// from the caches at the bind; another failure stays pending until the tick.
func (g *Guard) leave(ctx context.Context, id snowflake.ID, e entry) {
	if !g.current(id, e.seq) {
		return
	}
	lctx, cancel := context.WithTimeout(ctx, leaveTimeout)
	err := g.rest.LeaveGuild(id, rest.WithCtx(lctx))
	cancel()
	gone := rest.IsJSONErrorCode(err, rest.JSONErrorCodeUnknownGuild)
	if err != nil && !gone {
		g.mu.Lock()
		if cur, ok := g.pending[id]; ok && cur.seq == e.seq {
			cur.failed = true
			g.pending[id] = cur
		}
		g.mu.Unlock()
		g.log.DebugContext(ctx, "binding: leave server failed", slog.Uint64("guild_id", uint64(id)), slog.Any("err", err))
		return
	}
	count := !gone || !e.fromCache
	g.mu.Lock()
	if cur, ok := g.pending[id]; ok && cur.seq == e.seq {
		delete(g.pending, id)
	}
	if count {
		g.left++
	}
	g.mu.Unlock()
	if !count {
		g.log.DebugContext(ctx, "binding: server already gone", slog.Uint64("guild_id", uint64(id)))
		return
	}
	g.log.WarnContext(ctx, "binding: left server", slog.Uint64("guild_id", uint64(id)),
		slog.String("guild_name", e.name), slog.String("reason", e.reason))
}

// checkDue reports whether a check is due while unbound: a tick's time since the last one.
func (g *Guard) checkDue() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bound == 0 && g.now().Sub(g.lastCheck) >= tickEvery
}

// requestMembers starts the bound server's member request when one is due and none of this
// gateway session runs. It runs on its own goroutine with ctx's values and no cancel or
// deadline: cancelling disgo's member request mid-stream can panic or block the gateway loop.
// It ends with the last chunk; one from a lost session never ends, and a new session may start
// another. A done channel rather than a WaitGroup, so the job's end waits only for the request
// of the current session.
func (g *Guard) requestMembers(ctx context.Context) {
	g.mu.Lock()
	if !g.membersDue || g.requestRunning() {
		g.mu.Unlock()
		return
	}
	g.membersDue = false
	r := &memberRequest{session: g.sessions, done: make(chan struct{})}
	g.request = r
	guild := g.bound
	g.mu.Unlock()
	rctx := context.WithoutCancel(ctx)
	go func() {
		defer func() {
			close(r.done)
			g.poke() // a request due meanwhile starts now
		}()
		if _, err := g.chunker.RequestMembersWithQuery(rctx, guild, false, "", 0); err != nil {
			g.log.WarnContext(rctx, "binding: request members failed", slog.Uint64("guild_id", uint64(guild)),
				slog.Any("err", err))
		}
	}()
}

// requestRunning reports whether a member request of the current session runs. The caller
// holds mu.
func (g *Guard) requestRunning() bool {
	if g.request == nil || g.request.session != g.sessions {
		return false
	}
	select {
	case <-g.request.done:
		return false
	default:
		return true
	}
}

// awaitMembers waits up to memberWait for the current session's member request. Shutdown
// closes the gateway first, so a request still running then ends with the process.
func (g *Guard) awaitMembers() {
	g.mu.Lock()
	r := g.request
	running := g.requestRunning()
	g.mu.Unlock()
	if !running {
		return
	}
	t := time.NewTimer(memberWait)
	defer t.Stop()
	select {
	case <-r.done:
	case <-t.C:
	}
}

// stopped reports whether ctx has ended: the job is stopping.
func stopped(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

// gap is the time from last to now on the monotonic and the wall clock, whichever is longer: the
// monotonic clock stops while the host is suspended.
func gap(last, now time.Time) time.Duration {
	return max(now.Sub(last), now.Round(0).Sub(last.Round(0)))
}
