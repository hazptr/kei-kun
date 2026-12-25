package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/github/filing"
	"github.com/hazptr/kei-kun/internal/githubapi"
)

// The fixes job's look at the issues members filed: which were fixed, for whoever counts them
// (filing.CountFixed). It needs neither fixed replies nor a repository's match.

const (
	// filedEvery is how often it looks, with at most one request for githubapi.MaxClosings issues each time: the first
	// look at years of filings is spread, and takes no more of the token's limit than 30 requests an hour.
	filedEvery = 2 * time.Minute
	// filedRecent is how long after a closing an answer that doesn't know it yet isn't believed: the index and
	// the query are different APIs, and either may be behind.
	filedRecent = time.Hour
	// filedTries is how often a closing asked about alone may fail before it is set aside for filedAside, and
	// filedOutage how often when GitHub gives no answer to the query at all (a 5xx, a timeout), which is
	// rarely the issue's doing: more than an hour.
	filedTries  = 3
	filedOutage = 12
	filedAside  = 24 * time.Hour
	// filedPatience is a repository's failures in a row after which the wait for it doubles, up to
	// filedMaxWait: finding one bad closing among githubapi.MaxClosings takes fewer.
	filedPatience = 8
	filedMaxWait  = time.Hour
)

// filedRun is where the look at filed issues is, in memory alone: a restart begins with everything not asked
// about. The fixes job's alone but for repos, which health reads under the module's mu.
type filedRun struct {
	at    time.Time            // the last look
	last  int64                // the repository asked about then
	held  bool                 // a rate limit held the look: it is due, and first when that ends
	repos map[int64]*filedRepo // those whose last request failed, or that recover
	aside map[int64]time.Time  // filings whose closing failed alone, by number, until when they aren't asked about
}

// filedRepo is a repository a request failed for.
type filedRepo struct {
	name  string
	size  int       // how many closings to ask about at once
	fails int       // in a row
	next  time.Time // when to ask again
	// alone is the filing asked about alone last, tries how often that failed.
	alone int64
	tries int
}

// fixesJob is one run of the fixes job: the fixed replies, and the filed issues whatever came of those. A
// refused query of one holds the other's: a look that was held goes first, so that neither always waits.
func (m *Module) fixesJob(ctx context.Context) error {
	if m.filed.held {
		return errors.Join(m.lookAtFiled(ctx), m.runFixes(ctx))
	}
	return errors.Join(m.runFixes(ctx), m.lookAtFiled(ctx))
}

// lookAtFiled takes back what was reopened, and asks GitHub what closed the filed issues of one repository
// it wasn't asked about. Only a database error is returned.
func (m *Module) lookAtFiled(ctx context.Context) error {
	now := m.now()
	if now.Sub(m.filed.at) < filedEvery {
		return nil
	}
	m.filed.at, m.filed.held = now, false
	if err := filing.ForgetReopened(ctx, m.pool, m.guild); err != nil {
		return fmt.Errorf("filed issues: %w", err)
	}
	if m.client.TokenRejected() {
		return nil
	}
	repo, err := filing.UnaskedClosings(ctx, m.pool, m.guild, m.filedSkips(now), githubapi.MaxClosings)
	if err != nil {
		return fmt.Errorf("filed issues: %w", err)
	}
	if len(repo.Closings) == 0 {
		m.filedIdle(now)
		return nil
	}
	last := m.filed.last
	m.filed.last = repo.ID // the repositories in turn
	if r := m.filed.repos[repo.ID]; r != nil {
		repo.Closings = repo.Closings[:min(r.size, len(repo.Closings))]
	}
	return m.askFiled(ctx, &repo, last)
}

// filedSkips is whom not to ask about now: the repositories that wait after failures and the closings set aside.
func (m *Module) filedSkips(now time.Time) filing.Skips {
	maps.DeleteFunc(m.filed.aside, func(_ int64, until time.Time) bool { return !now.Before(until) })
	out := filing.Skips{After: m.filed.last, Numbers: slices.Collect(maps.Keys(m.filed.aside))}
	for id, r := range m.filed.repos {
		if now.Before(r.next) {
			out.Repos = append(out.Repos, id)
		}
	}
	return out
}

// filedIdle forgets the failures of the repositories that don't wait, as they have nothing to ask about.
func (m *Module) filedIdle(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.DeleteFunc(m.filed.repos, func(_ int64, r *filedRepo) bool { return !now.Before(r.next) })
}

// askFiled asks GitHub what closed repo's closings and stores what it knows of. While a rate limit holds the
// query, the look and repo's turn after repository last are kept for when it ends.
func (m *Module) askFiled(ctx context.Context, repo *filing.RepoClosings, last int64) error {
	numbers := make([]int, len(repo.Closings))
	for i := range numbers {
		numbers[i] = repo.Closings[i].Issue
	}
	budget, cancel := m.budget(ctx)
	defer cancel()
	got, err := m.client.Closings(budget, repo.Name, repo.ID, numbers)
	switch {
	case err != nil && budget.Err() != nil, errors.Is(err, githubapi.ErrTokenRejected):
		return nil
	case err != nil && stopped(budget, err):
		m.filed.at, m.filed.last, m.filed.held = time.Time{}, last, true
		return nil
	case err != nil:
		m.filedFailed(ctx, repo, err)
		return nil
	}
	m.filedAnswered(repo.ID)
	now := m.now()
	known := make([]filing.Closing, 0, len(numbers))
	fixed := make([]bool, 0, len(numbers))
	for _, c := range repo.Closings {
		g := got[c.Issue]
		if filedBehind(&g, c.Closed) && now.Sub(c.Closed) < filedRecent {
			continue // asked about again
		}
		known, fixed = append(known, c), append(fixed, g.Completed && g.Change)
	}
	if err := filing.SetClosings(ctx, m.pool, m.guild, known, fixed); err != nil {
		return fmt.Errorf("filed issues: %w", err)
	}
	return nil
}

// filedBehind reports whether g may be from before the closing at closed: the issue isn't closed as completed, or
// was closed earlier. One about a later closing is right, and the index brings that closing next.
func filedBehind(g *githubapi.Closing, closed time.Time) bool {
	return !g.Missing && (!g.Completed || !g.At.IsZero() && closed.Sub(g.At) > closingSlack)
}

// filedAnswered notes an answer about repository id: after failures it is asked about twice as many as before.
func (m *Module) filedAnswered(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.filed.repos[id]
	if r == nil {
		return
	}
	r.fails, r.size = 0, 2*r.size
	if r.size >= githubapi.MaxClosings {
		delete(m.filed.repos, id)
	}
}

// filedFailed notes a failed request about repo: what is stored stays. One bad issue fails the whole request, so
// the next asks about half as many, and a closing that fails alone again and again is set aside.
func (m *Module) filedFailed(ctx context.Context, repo *filing.RepoClosings, err error) {
	now, n := m.now(), len(repo.Closings)
	m.mu.Lock()
	r := m.filed.repos[repo.ID]
	if r == nil {
		r = &filedRepo{name: repo.Name, size: n}
		m.filed.repos[repo.ID] = r
	}
	r.fails++
	fails := r.fails
	r.next = now.Add(filedWait(fails))
	aside := n == 1 && r.failedAlone(repo.Closings[0].Number, err)
	if aside {
		r.size = githubapi.MaxClosings
		m.filed.aside[repo.Closings[0].Number] = now.Add(filedAside)
	} else {
		r.size = max(n/2, 1)
	}
	m.mu.Unlock()
	if aside {
		m.log.WarnContext(ctx, "filed issue set aside: closing query failing", slog.String("repo", repo.Name),
			slog.Int("issue", repo.Closings[0].Issue), slog.Any("err", err))
	} else if fails == queryFailsShown {
		m.log.WarnContext(ctx, "filed issues' closing query failing", slog.String("repo", repo.Name),
			slog.Int("failures", fails), slog.Any("err", err))
	}
}

// failedAlone notes that asking about the filing number alone failed with err, and reports whether it did too often.
func (r *filedRepo) failedAlone(number int64, err error) bool {
	if r.alone != number {
		r.alone, r.tries = number, 0
	}
	r.tries++
	if errors.Is(err, githubapi.ErrDecode) {
		return r.tries >= filedTries
	}
	return r.tries >= filedOutage
}

// filedWait is how long a repository waits after fails failures in a row.
func filedWait(fails int) time.Duration {
	wait := filedEvery
	for range fails - filedPatience {
		wait = min(2*wait, filedMaxWait)
	}
	return wait
}

// filedHealth adds a problem to h for each repository whose filed issues can't be looked up.
func (m *Module) filedHealth(h *core.Health) {
	m.mu.Lock()
	var names []string
	for _, r := range m.filed.repos {
		if r.fails >= queryFailsShown {
			names = append(names, r.name)
		}
	}
	m.mu.Unlock()
	slices.Sort(names)
	for _, name := range names {
		h.Add(core.Problem{State: core.StateDegraded, Subject: core.Literal(name), Text: msgHealthFixedQuery()})
	}
}
