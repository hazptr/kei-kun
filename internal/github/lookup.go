package github

import (
	"container/list"
	"context"
	"errors"
	"math"
	"sync"
	"time"
)

// The live lookup's limits (ADR 0011 §5).
const (
	liveLimit   = 30 // live lookups sent per liveWindow, for the module
	liveWindow  = time.Minute
	negSize     = 1000 // entries of the negative cache, least recently used dropped first
	negDuration = 10 * time.Minute
)

// Lookup is item number of repo (a configured key) for a reference: from the index, else, when
// the index can't tell, from GitHub (the live lookup, §5). A repository whose rows aren't in use
// (§5.1) resolves nothing, its stored rows included. It goes to GitHub only when the number is
// above the highest the index holds or the index is partial (its backfill capped or not
// finished), with a token that isn't rejected, under 30 lookups a minute for the module and
// outside the negative cache. One request, no retry and no
// wait on GitHub's rate limit; a 200 is upserted, a 301, 404 or 410 cached as absent for 10
// minutes. A second lookup of a number in flight waits for the first and reads its answer from
// the index. The whole call, database reads and the request's wait for the one in flight
// included, takes at most 5 s.
//
// false with a nil error is a number nothing resolves, or a lookup given up (rate limited,
// failing, over the limit, out of its 5 s; counted in health, unless the caller's own context
// ended): a reference to it gets no reply. The error is the database's, within the 5 s.
// Lookup makes an outbound request: it is for jobs, interactions and queued work, never an event
// handler or chain step (ADR 0014 §1).
func (m *Module) Lookup(ctx context.Context, repo string, number int) (Ref, bool, error) {
	if number < 1 || number > math.MaxInt32 || m.token == "" {
		return Ref{}, false, nil
	}
	conf, ok := m.configuredRepo(repo)
	if !ok {
		return Ref{}, false, nil
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, m.client.liveTimeout)
	defer cancel()
	lr, ok, err := lookupRepo(ctx, m.pool, m.guild, repo)
	if err != nil || !ok || !lr.row.usesRows() {
		return m.result(parent, ctx, Ref{}, false, err)
	}
	ref, ok, err := m.storedRef(ctx, repo, number)
	if err != nil || ok {
		return m.result(parent, ctx, ref, ok, err)
	}
	if !liveEligible(&lr, number) || m.tokenRejected() {
		return m.result(parent, ctx, Ref{}, false, nil)
	}
	key := negKey{repo: repo, number: number}
	done, leader := m.live.join(key)
	if !leader {
		return m.await(parent, ctx, done, &conf, &lr, key, true)
	}
	defer m.live.leave(key, done)
	return m.lead(parent, ctx, &conf, &lr, key)
}

// lead is the lookup of key in flight: the one that requests it.
func (m *Module) lead(parent, ctx context.Context, conf *Repository, lr *lookupRow, key negKey) (Ref, bool, error) {
	if m.tokenRejected() || !m.mayFetch(key) {
		return Ref{}, false, nil
	}
	fetched, err := m.fetchLive(ctx, parent, conf, lr.row.RepoID, key)
	if !fetched || err != nil {
		return m.result(parent, ctx, Ref{}, false, err)
	}
	ref, ok, err := m.storedRef(ctx, key.repo, key.number)
	return m.result(parent, ctx, ref, ok, err)
}

// await is a lookup of key while another of it is in flight: its answer, once done, is the
// index's. A leader that left neither a row nor a negative-cache entry (its caller gone, its
// time up) is no answer: with retry, the waiter looks it up once more, as leader if none is in
// flight; otherwise it gives up.
func (m *Module) await(parent, ctx context.Context, done chan struct{}, conf *Repository, lr *lookupRow, key negKey,
	retry bool,
) (Ref, bool, error) {
	select {
	case <-done:
	case <-ctx.Done():
		return m.result(parent, ctx, Ref{}, false, ctx.Err())
	}
	ref, ok, err := m.storedRef(ctx, key.repo, key.number)
	if ok || err != nil || m.live.isAbsent(key, m.now()) {
		return m.result(parent, ctx, ref, ok, err)
	}
	if !retry {
		if parent.Err() == nil {
			m.live.gaveUp()
		}
		return Ref{}, false, nil
	}
	done, leader := m.live.join(key)
	if !leader {
		return m.await(parent, ctx, done, conf, lr, key, false)
	}
	defer m.live.leave(key, done)
	return m.lead(parent, ctx, conf, lr, key)
}

// result is a lookup's outcome: when its own 5 s (ctx) ran out, not found with no error and the
// lookup counted as given up, or not counted when the caller's own context (parent) ended
// first; otherwise as given.
func (m *Module) result(parent, ctx context.Context, ref Ref, ok bool, err error) (Ref, bool, error) {
	if err == nil || ctx.Err() == nil {
		return ref, ok, err
	}
	if parent.Err() == nil {
		m.live.gaveUp()
	}
	return Ref{}, false, nil
}

// mayFetch reports whether key may go to GitHub now: not cached as absent, the client not
// refusing live lookups (a wait GitHub asked for, the 100 reserve), and a slot under the
// 30-a-minute limit, which it takes. A refusal by the client or the limit counts as given up.
func (m *Module) mayFetch(key negKey) bool {
	now := m.now()
	if m.live.isAbsent(key, now) {
		return false
	}
	if m.client.allowed(Live, coreResource) != nil {
		m.live.gaveUp()
		return false
	}
	return m.live.take(now)
}

// fetchLive requests key's item, the repository's GitHub ID repoID, once: a 200 is upserted
// (true), a 301, 404 or 410 cached as absent, a 401 rejects the token, anything else is given
// up, unless the caller's own context (parent) ended. The error is the database's.
func (m *Module) fetchLive(ctx, parent context.Context, conf *Repository, repoID int64, key negKey) (bool, error) {
	it, err := m.client.Issue(ctx, Live, key.repo, key.number, repoID)
	var se *StatusError
	var me *MovedError
	switch {
	case err == nil:
	case errors.As(err, &me), errors.As(err, &se) && (se.Code == 404 || se.Code == 410):
		m.live.absent(key, m.now())
		return false, nil
	case errors.Is(err, ErrTokenRejected):
		m.reject(ctx)
		return false, nil
	default:
		if parent.Err() == nil {
			m.live.gaveUp()
		}
		return false, nil
	}
	changed, err := upsertItems(ctx, m.pool, m.guild, key.repo, repoID, m.stored([]Item{it}, conf.Labels()))
	if err != nil {
		return false, err
	}
	if changed {
		m.openChanged.Store(true)
	}
	return true, nil
}

// configuredRepo is repo's settings record; false when repo isn't configured.
func (m *Module) configuredRepo(repo string) (Repository, bool) {
	s := m.settings.Current()
	for _, r := range s.Repositories {
		if r.Repo == repo {
			return r, true
		}
	}
	return Repository{}, false
}

// liveEligible reports whether a number lr's index doesn't hold goes to GitHub (§5): the
// repository's rows are in use and its ID is known, and the number is above the highest held or
// the index is partial (the backfill capped, or not finished: it lists newest updated first, so
// older numbers come last). In a complete index a number up to the highest is absent.
func liveEligible(lr *lookupRow, number int) bool {
	r := &lr.row
	if !r.usesRows() || r.RepoID <= 0 {
		return false
	}
	return number > lr.highest || r.Capped || r.backfilling()
}

// negKey is a negative cache entry's key.
type negKey struct {
	repo   string
	number int
}

// negEntry is a number found absent, until when.
type negEntry struct {
	key   negKey
	until time.Time
}

// lookups holds the live lookups' state: the times of the last ones sent, the negative cache,
// the count of lookups given up and the lookups in flight.
type lookups struct {
	mu      sync.Mutex
	sent    []time.Time // the last liveLimit sends, oldest first
	neg     map[negKey]*list.Element
	order   *list.List // of negEntry, most recently used first
	givenUp int
	// inflight are the lookups being sent, by key: a second lookup of one waits for it.
	inflight map[negKey]chan struct{}
	// joined, when set, is called after a lookup joins one in flight; tests use it to order
	// lookups without sleeping.
	joined func()
}

func newLookups() *lookups {
	return &lookups{neg: map[negKey]*list.Element{}, order: list.New(), inflight: map[negKey]chan struct{}{}}
}

// isAbsent reports whether key is cached as absent at now, marking it recently used; an expired
// entry is dropped.
func (l *lookups) isAbsent(key negKey, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	el, ok := l.neg[key]
	if !ok {
		return false
	}
	e, _ := el.Value.(negEntry) // only negEntry values are stored
	if now.Before(e.until) {
		l.order.MoveToFront(el)
		return true
	}
	l.order.Remove(el)
	delete(l.neg, key)
	return false
}

// take takes a slot for a lookup sent at now when fewer than liveLimit went in the last
// liveWindow; over the limit it counts as given up.
func (l *lookups) take(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.sent) >= liveLimit && now.Sub(l.sent[0]) < liveWindow {
		l.givenUp++
		return false
	}
	if len(l.sent) >= liveLimit {
		l.sent = l.sent[1:]
	}
	l.sent = append(l.sent, now)
	return true
}

// join enters a lookup of key: leader is true for the first, which must leave; the others wait
// for done.
func (l *lookups) join(key negKey) (done chan struct{}, leader bool) {
	l.mu.Lock()
	ch, ok := l.inflight[key]
	if !ok {
		ch = make(chan struct{})
		l.inflight[key] = ch
	}
	joined := l.joined
	l.mu.Unlock()
	if ok && joined != nil {
		joined()
	}
	return ch, !ok
}

// leave ends the leader's lookup of key, waking those waiting on done.
func (l *lookups) leave(key negKey, done chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.inflight, key)
	close(done)
}

// absent caches key as absent from now for negDuration, dropping the least recently used entry
// past negSize.
func (l *lookups) absent(key negKey, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := negEntry{key: key, until: now.Add(negDuration)}
	if el, ok := l.neg[key]; ok {
		el.Value = e
		l.order.MoveToFront(el)
		return
	}
	l.neg[key] = l.order.PushFront(e)
	if l.order.Len() > negSize {
		last := l.order.Back()
		old, _ := last.Value.(negEntry) // only negEntry values are stored
		l.order.Remove(last)
		delete(l.neg, old.key)
	}
}

// gaveUp counts a lookup given up: rate limited or failing.
func (l *lookups) gaveUp() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.givenUp++
}

// givenUpCount is the lookups given up since the start.
func (l *lookups) givenUpCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.givenUp
}
