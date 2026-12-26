package github

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
)

// Site problems (ADR 0011's amendment): the issues with one of a repository's site_labels, which hints
// show apart, and the removed extensions they explain.

const (
	// removedFor is how long hints and /ext tell of a removal, and closedBefore how long before it its issue
	// may have been closed.
	removedFor   = 90 * 24 * time.Hour
	closedBefore = 7 * 24 * time.Hour
	// siteClosedFor is how long hints show a site problem closed though its extension is still listed.
	siteClosedFor = 7 * 24 * time.Hour
	// maxSiteIssues is the most site problems read of one repository: the open ones, then the newest closings.
	maxSiteIssues = 1000
	// maxStoredLabels is the most labels read of one repository, the most used.
	maxStoredLabels = 10_000
)

// mapSite lists in s the extensions removed in the last removedFor with the site problems of repos that
// explain it, and the site problems closed though their extension is still listed; none with a skipped
// label. Nothing is read without site_labels.
func (m *Module) mapSite(ctx context.Context, s *extissues.Snapshot, repos []matchRepo, ignore []string) error {
	repos = slices.DeleteFunc(slices.Clone(repos), func(r matchRepo) bool { return len(r.site) == 0 })
	if len(repos) == 0 || s.Len() == 0 {
		return nil
	}
	now := m.now()
	gone, at, err := m.catalogSrc.Removed(ctx, now.Add(-removedFor))
	if err != nil {
		return fmt.Errorf("catalog: %w", err)
	}
	s.SetRemoved(gone, at, ignore)
	var closed []namedIssue
	for _, r := range repos {
		rows, err := m.siteOf(ctx, r, now.Add(-removedFor-closedBefore))
		if err != nil {
			return err
		}
		for i := range rows {
			it := &rows[i]
			if r.skipped(it.labels) {
				continue
			}
			issue := extissues.Issue{Key: r.key, Repo: r.name, Number: it.number, Title: it.title, Updated: it.updated, Closed: it.closed, Site: true}
			if len(s.Find(it.form)) != 1 { // else it is about that one, listed (named)
				s.AddRemoved(&issue, slices.DeleteFunc(named(s.Gone(), it.title, it.form), func(p string) bool { return !it.explains(at[p]) }))
			}
			if it.reason == stateNotPlanned && it.closed.After(now.Add(-siteClosedFor)) {
				closed = append(closed, namedIssue{issue, named(s, it.title, it.form)})
			}
		}
	}
	return m.mapSiteClosed(ctx, s, closed)
}

// siteOf are the issues of r with one of its site_labels that are open or were closed after cutoff.
func (m *Module) siteOf(ctx context.Context, r matchRepo, cutoff time.Time) ([]siteIssue, error) {
	labels, err := issueLabels(ctx, m.pool, m.guild, r.key)
	if err != nil {
		return nil, err
	}
	labels = among(labels, r.site)
	if len(labels) == 0 {
		return nil, nil
	}
	return siteIssues(ctx, m.pool, m.guild, r.key, labels, cutoff, maxSiteIssues)
}

// explains reports whether a removal at at can be it's doing: opened before it, and not closed long before.
func (it *siteIssue) explains(at time.Time) bool {
	return it.created.Before(at) && (it.closed.IsZero() || !it.closed.Before(at.Add(-closedBefore)))
}

// mapSiteClosed lists in s the closed site problems under those of their packages that are listed at a
// version from before the closing.
func (m *Module) mapSiteClosed(ctx context.Context, s *extissues.Snapshot, closed []namedIssue) error {
	var pkgs []string
	for i := range closed {
		pkgs = append(pkgs, closed[i].pkgs...)
	}
	slices.Sort(pkgs)
	listed, err := m.catalogSrc.Listed(ctx, m.pool, slices.Compact(pkgs))
	if err != nil {
		return fmt.Errorf("catalog: %w", err)
	}
	for i := range closed {
		c := &closed[i]
		s.AddSite(&c.issue, slices.DeleteFunc(c.pkgs, func(p string) bool { return !unchanged(listed[p], c.issue.Closed) }))
	}
	return nil
}

// unchanged reports whether in, a package's listings, are some and none at a version first listed after closed.
func unchanged(in []extindex.Listing, closed time.Time) bool {
	return len(in) > 0 && !slices.ContainsFunc(in, func(l extindex.Listing) bool { return l.At.After(closed) })
}
