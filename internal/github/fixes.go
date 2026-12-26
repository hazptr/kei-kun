package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/cases"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/githubapi"
)

// The fixes job (ADR 0027 §1): which closed issues are out, and telling the channels that wait.
const (
	fixesTick = 30 * time.Second
	// fixWindow is how long after its closing an issue waits for its publish, and how old a
	// closing may be to be watched at all.
	fixWindow = 72 * time.Hour
	// tellWindow is how long after its decision a fix is still told.
	tellWindow = 24 * time.Hour
	// fixKeep is how long fixes, mentions nobody renews and who asked are kept; maxMentions the most
	// mentions.
	fixKeep     = 30 * 24 * time.Hour
	maxMentions = 10000
	// setPage is the change sets read, and held, at once.
	setPage = 5
	// closingSlack is how far GitHub's closed event may be from the stored closing.
	closingSlack = time.Minute
	// queryFailsShown is a repository's failures in a row from which health shows the query failing.
	queryFailsShown = 3
)

// runFixes is one run of the fixes job. The rows are checked against the index first, and the change
// log read before a row that waited its time is given up, so a publish during downtime still counts.
func (m *Module) runFixes(ctx context.Context) error {
	s := m.settings.Current()
	if !m.fixing(&s) {
		n, err := dropFixes(ctx, m.pool, m.guild, "")
		if n > 0 {
			m.log.InfoContext(ctx, "fixed replies off: mentions deleted", slog.Int64("mentions", n))
		}
		return err
	}
	rows, err := listRepos(ctx, m.pool, m.guild)
	if err != nil {
		return err
	}
	names := make(map[string]string, len(rows))
	for i := range rows {
		names[asciiLower(rows[i].FullName)] = rows[i].Repo
	}
	delete(names, "")
	m.fixNames.Store(&names)

	repos := matchRepos(s.Repositories, rows)
	if err := dropStaleFixes(ctx, m.pool, m.guild); err != nil {
		return err
	}
	if err := m.dropSkipped(ctx, repos); err != nil {
		return err
	}
	if err := m.newFixes(ctx, repos, rows); err != nil {
		return err
	}
	if err := m.matchFixes(ctx, &s, repos); err != nil {
		return err
	}
	if err := tidyFixes(ctx, m.pool, m.guild, m.now()); err != nil {
		return err
	}
	return m.tell(ctx, repos)
}

// skipped reports whether labels hold one of the repository's skip_labels.
func (r *matchRepo) skipped(labels []string) bool { return len(among(labels, r.skip)) > 0 }

// among are those of labels that are one of folded, labels as foldLabel gives them.
func among(labels, folded []string) []string {
	if len(folded) == 0 {
		return nil
	}
	caser := cases.Fold()
	var out []string
	for _, l := range labels {
		if slices.Contains(folded, foldLabel(caser, l)) {
			out = append(out, l)
		}
	}
	return out
}

// watched reports whether the issue ref with labels is one fixed replies are about: of one of repos,
// without a skipped label.
func watched(repos []matchRepo, ref refKey, labels []string) bool {
	i := slices.IndexFunc(repos, func(r matchRepo) bool { return r.key == ref.repo })
	return i >= 0 && !repos[i].skipped(labels)
}

// repoKeys are the keys of repos.
func repoKeys(repos []matchRepo) []string {
	out := make([]string, len(repos))
	for i := range repos {
		out[i] = repos[i].key
	}
	return out
}

// dropSkipped deletes the rows not told yet whose issue got a skipped label.
func (m *Module) dropSkipped(ctx context.Context, repos []matchRepo) error {
	if !slices.ContainsFunc(repos, func(r matchRepo) bool { return len(r.skip) > 0 }) {
		return nil
	}
	live, err := liveFixes(ctx, m.pool, m.guild, m.now().Add(-tellWindow))
	if err != nil {
		return err
	}
	for i := range live {
		f := &live[i]
		r := slices.IndexFunc(repos, func(r matchRepo) bool { return r.key == f.repo })
		if r < 0 || !repos[r].skipped(f.labels) {
			continue
		}
		if err := deleteFix(ctx, m.pool, m.guild, f.refKey); err != nil {
			return err
		}
	}
	return nil
}

// newFixes gives each closed issue a channel waits for its row. For those closed as completed GitHub
// is asked what closed them, one query per repository; what it doesn't answer waits for the next run.
func (m *Module) newFixes(ctx context.Context, repos []matchRepo, rows []repoRow) error {
	now := m.now()
	closed, err := newClosings(ctx, m.pool, m.guild, repoKeys(repos), now.Add(-fixWindow))
	if err != nil {
		return err
	}
	ask := map[string][]closing{}
	for _, c := range closed {
		if !watched(repos, c.refKey, c.labels) {
			continue
		}
		f := fix{refKey: c.refKey, closed: c.closed, state: fixClosed, reason: FixStatusNotPlanned, decided: now}
		switch c.reason {
		case "completed":
			if len(ask[c.repo]) < githubapi.MaxClosings {
				ask[c.repo] = append(ask[c.repo], c)
			}
			continue
		case "duplicate":
			f.reason = FixStatusDuplicate
		}
		if err := addFix(ctx, m.pool, m.guild, &f); err != nil {
			return err
		}
	}
	m.mu.Lock()
	maps.DeleteFunc(m.queryFails, func(repo string, _ int) bool { return len(ask[repo]) == 0 })
	m.mu.Unlock()
	if len(ask) == 0 {
		return nil
	}
	budget, cancel := m.budget(ctx)
	defer cancel()
	for _, r := range m.failingLast(repos) {
		row := findRow(rows, r.key)
		if len(ask[r.key]) == 0 || row == nil || m.client.TokenRejected() {
			continue
		}
		if err := m.askClosings(ctx, budget, row, ask[r.key]); err != nil {
			return err
		}
	}
	return nil
}

// failingLast is repos, those whose query fails last: a refusal for a rate limit holds the queries after it,
// so a repository GitHub always refuses would else keep the others from theirs.
func (m *Module) failingLast(repos []matchRepo) []matchRepo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.SortedStableFunc(slices.Values(repos), func(a, b matchRepo) int {
		return cmp.Compare(m.queryFails[a.key], m.queryFails[b.key])
	})
}

// askClosings asks what closed each of closed, issues of row's repository, and stores their rows.
// Only a database error is returned.
func (m *Module) askClosings(ctx, budget context.Context, row *repoRow, closed []closing) error {
	numbers := make([]int, len(closed))
	for i := range closed {
		numbers[i] = closed[i].number
	}
	name := row.FullName
	if name == "" {
		name = row.Repo
	}
	got, err := m.client.Closings(budget, name, row.RepoID, numbers)
	if err != nil {
		m.closingsFailed(ctx, budget, row.Repo, err)
		return nil
	}
	m.mu.Lock()
	delete(m.queryFails, row.Repo)
	m.mu.Unlock()
	for i := range closed {
		c := &closed[i]
		f, ok := c.fix(got[c.number], m.now())
		if !ok {
			continue
		}
		if f.state == fixWaiting {
			if f.after, err = m.catalogSrc.HeadAt(ctx, m.pool, f.closed); err != nil {
				return fmt.Errorf("fixes: %w", err)
			}
		}
		if err := addFix(ctx, m.pool, m.guild, &f); err != nil {
			return err
		}
	}
	return nil
}

// closingsFailed notes a failed query: a rejected token stops every request, and a wait for the
// rate limit or for the request in flight is no failure.
func (m *Module) closingsFailed(ctx, budget context.Context, repo string, err error) {
	if errors.Is(err, githubapi.ErrTokenRejected) || stopped(budget, err) {
		return
	}
	m.mu.Lock()
	m.queryFails[repo]++
	n := m.queryFails[repo]
	m.mu.Unlock()
	if n == 1 || n == queryFailsShown {
		m.log.WarnContext(ctx, "closing query failing", slog.String("repo", repo), slog.Int("failures", n),
			slog.Any("err", err))
	}
}

// fix is the row of c, closed as completed, given what GitHub says closed it; false when GitHub and
// the index don't mean the same closing (the index catches up first).
func (c *closing) fix(g githubapi.Closing, now time.Time) (fix, bool) {
	f := fix{refKey: c.refKey, closed: c.closed, state: fixClosed, reason: FixStatusByHand, decided: now}
	if g.Missing {
		return f, true
	}
	if !g.Completed || !g.At.IsZero() && g.At.Sub(c.closed).Abs() > closingSlack {
		return fix{}, false
	}
	if g.Change {
		f.state, f.reason, f.decided = fixWaiting, "", time.Time{}
	}
	return f, true
}

// matchFixes checks the waiting rows of repos against the change sets new to them, a page at a time.
func (m *Module) matchFixes(ctx context.Context, s *Settings, repos []matchRepo) error {
	now := m.now()
	live, err := liveFixes(ctx, m.pool, m.guild, now)
	if err != nil {
		return err
	}
	waiting := slices.DeleteFunc(live, func(f fix) bool {
		// One this old waited while the module was off: it is old news.
		return f.state != fixWaiting || !watched(repos, f.refKey, f.labels) || now.Sub(f.waitsFrom()) >= fixWindow+tellWindow
	})
	if len(waiting) == 0 {
		return nil
	}
	after := waiting[0].after
	for i := range waiting {
		after = min(after, waiting[i].after)
	}
	var catalog []extmatch.Extension
	for {
		sets, _, err := m.catalogSrc.Changes(ctx, m.pool, after, setPage)
		if err != nil {
			return fmt.Errorf("fixes: %w", err)
		}
		if len(sets) > 0 && catalog == nil {
			if catalog, _, err = m.catalogSrc.Extensions(ctx); err != nil {
				return fmt.Errorf("fixes: %w", err)
			}
		}
		if err := m.matchSets(ctx, sets, catalog, s.IgnoreNames(), waiting); err != nil {
			return err
		}
		if len(sets) < setPage {
			return nil
		}
		after = sets[len(sets)-1].ID
	}
}

// matchSets checks waiting against sets in order and stores what changed.
func (m *Module) matchSets(ctx context.Context, sets []extindex.ChangeSet, catalog []extmatch.Extension, ignore []string, waiting []fix) error {
	changed, err := m.checkSets(ctx, sets, catalog, ignore, waiting)
	if err != nil {
		return err
	}
	return db.InTx(ctx, m.pool, func(tx pgx.Tx) error {
		for j := range waiting {
			if !changed[j] {
				continue
			}
			if err := updateFix(ctx, tx, m.guild, &waiting[j]); err != nil {
				return err
			}
		}
		return nil
	})
}

// viewSet is set as closings are checked against it, with where its packages are listed now.
func (m *Module) viewSet(ctx context.Context, set *extindex.ChangeSet, catalog []extmatch.Extension, ignore []string) (*setView, error) {
	pkgs := make([]string, len(set.Changes))
	for i := range pkgs {
		pkgs[i] = set.Changes[i].Pkg()
	}
	listed, err := m.catalogSrc.Listed(ctx, m.pool, pkgs)
	if err != nil {
		return nil, fmt.Errorf("fixes: %w", err)
	}
	return newSetView(set, catalog, listed, ignore, m.catalogSrc.Interval()), nil
}

// checkSets moves waiting past sets in order and reports which of them that changed.
func (m *Module) checkSets(ctx context.Context, sets []extindex.ChangeSet, catalog []extmatch.Extension, ignore []string, waiting []fix) ([]bool, error) {
	changed := make([]bool, len(waiting))
	for i := range sets {
		var v *setView // one at a time, only for a row it is new to
		for j := range waiting {
			f := &waiting[j]
			if f.state != fixWaiting || f.after >= sets[i].ID {
				continue
			}
			if v == nil {
				var err error
				if v, err = m.viewSet(ctx, &sets[i], catalog, ignore); err != nil {
					return nil, err
				}
			}
			v.check(f)
			changed[j] = true
			if f.state == fixPublished {
				f.decided = m.now()
				m.log.InfoContext(ctx, "fix published", slog.String("issue", refNames([]refKey{f.refKey})),
					slog.String("reason", string(f.reason)), slog.String("package", f.packages[0].Pkg))
			}
		}
	}
	return changed, nil
}

// fixesHealth adds the fixed replies' part to h, unless they are off: the closings that wait, the
// replies sent since the start (in trial and Shadow, those that would have been), and what keeps them from
// working.
func (m *Module) fixesHealth(ctx context.Context, s *Settings, h *core.Health) {
	if !m.fixing(s) {
		return
	}
	waiting, err := countWaitingFixes(ctx, m.pool, m.guild)
	if err != nil {
		m.log.WarnContext(ctx, "read fixes for health", slog.Any("err", err))
		h.Add(core.NoStatus())
		return
	}
	figs := []core.Figure{{Label: msgHealthFixesWaiting(), Value: core.Count(waiting)}}
	if m.trialFixed(s) {
		figs = append(figs, core.Figure{Label: msgHealthWouldFixed(), Value: core.Count(m.wouldFix.Load())})
	} else {
		figs = append(figs, core.Figure{Label: msgHealthSent(), Value: core.Count(m.fixedSent.Load())})
	}
	h.Groups = append(h.Groups, core.Group{Title: msgHealthFixed(), Figures: figs})
	n, valid := m.catalogConfigured()
	extensionsProblem(nil, n, valid, msgHealthFixed(), "github.fixed", h)
	if !matches(s) {
		h.Add(core.Problem{
			State: core.StateDegraded, Subject: msgHealthFixed(), Text: msgHealthFixedNoMatch(),
			Fix: core.FixSetting("github", "repositories"), Part: "github.fixed",
		})
	}
	m.mu.Lock()
	failing := slices.ContainsFunc(slices.Collect(maps.Values(m.queryFails)), func(n int) bool { return n >= queryFailsShown })
	m.mu.Unlock()
	if failing {
		h.Add(core.Problem{State: core.StateDegraded, Subject: msgHealthFixed(), Text: msgHealthFixedQuery(), Part: "github.fixed"})
	}
}

// trialFixed reports whether fixed replies that run are logged instead of sent: in trial, or while
// the module is in Shadow.
func (m *Module) trialFixed(s *Settings) bool { return s.Fixed == FixedTrial || m.inShadow }

// packageNames are pkgs' names for the log.
func packageNames(pkgs []fixPackage) string {
	out := make([]string, len(pkgs))
	for i := range pkgs {
		out[i] = pkgs[i].Pkg
	}
	return strings.Join(out, " ")
}
