package github

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex"
	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// Catalog is the extension index (ADR 0011 §8, ADR 0017 §7): extindex.Service, which main
// builds and passes to New. Extensions lists the listed extensions of every stored repository,
// bounded while read (extmatch's MaxCatalog, MaxCatalogWords, MaxCatalogBytes); cut reports that
// it stopped at a bound. Configured is the number of configured repositories; valid is false
// while the extensions settings are invalid.
type Catalog interface {
	Extensions(ctx context.Context) (exts []extmatch.Extension, cut bool, err error)
	// Removed is extindex.Service's: the extensions removed after since that no repository lists.
	Removed(ctx context.Context, since time.Time) (exts []extmatch.Extension, at map[string]time.Time, err error)
	Configured() (n int, valid bool)
	// Changes, HeadAt, Listed and Interval are extindex.Service's: the change log fixed replies
	// follow (ADR 0027 §1).
	Changes(ctx context.Context, q db.DBTX, after int64, limit int) ([]extindex.ChangeSet, int64, error)
	HeadAt(ctx context.Context, q db.DBTX, t time.Time) (int64, error)
	Listed(ctx context.Context, q db.DBTX, pkgs []string) (map[string][]extindex.Listing, error)
	Interval() time.Duration
}

// The catalog job's schedule and page (ADR 0011 §8; docs/architecture.md, Memory
// budget).
const (
	catalogTick   = 10 * time.Second // how often the job looks for a reason to rebuild
	catalogEvery  = 10 * time.Minute // the catalog read again, with no other reason
	catalogFloor  = 30 * time.Second // the least time between rebuilds an issue change asks for
	catalogBudget = time.Minute      // one run's deadline: a hung read becomes the host's backoff
	// openPage is the open issues read per query while the map is built.
	openPage = 1000
	// maxFixedIssues is the most fixed issues read of one repository, the newest closings.
	maxFixedIssues = 1000
)

// catalogBuild is one build of the catalog job: the snapshot it published (extissues), of the
// open and recently fixed issues of match repositories, and what the next run compares with.
type catalogBuild struct {
	exts     *extissues.Catalog
	snapshot *extissues.Snapshot
	cut      bool // the catalog stopped at a bound
	// sum identifies the catalog read (catalogSum) and ignore the hint_ignore the matcher was
	// built with: a rebuild with both unchanged reuses the matcher. read is when the catalog was
	// last read.
	sum    [sha256.Size]byte
	ignore string
	read   time.Time
	// key is what the issues were read by (catalogKey); built is when, took how long the build took.
	key   string
	built time.Time
	took  time.Duration
}

// matchRepo is a repository whose issues the map indexes: match on and its rows in use.
type matchRepo struct {
	key, name string // the configured key; the display name (GitHub's full_name once checked)
	indexed   bool   // its backfill listed a page
	// skip are its skip_labels, folded: an issue with one is left out of the map.
	skip []string
	// site are its site_labels, folded: an issue with one is about the site.
	site []string
}

// catalogRun is one run of the catalog job (every catalogTick), under catalogBudget. The map is
// rebuilt, the catalog read again, when none was built yet, catalogEvery has passed since the
// last read, or hint_ignore changed; it is rebuilt from the published matcher when the match
// repositories changed (their rows' use, names, backfill started, skip_labels, site_labels) or hint_fixed_days
// did, or when an item write changed an open issue and the floor (catalogFloor, or 3× the last
// build's time) has passed since the last build. Only the database's and the catalog's errors are returned; the
// published map stays meanwhile.
func (m *Module) catalogRun(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, m.catalogBudget)
	defer cancel()
	s := m.settings.Current()
	rows, err := listRepos(ctx, m.pool, m.guild)
	if err != nil {
		return err
	}
	repos := matchRepos(s.Repositories, rows)
	key := catalogKey(repos, s.fixedDays())
	cur := m.catalog.Load()
	now := m.now()
	read := cur == nil || now.Sub(cur.read) >= catalogEvery || cur.ignore != s.HintIgnore
	issues := cur != nil && m.openChanged.Load() && now.Sub(cur.built) >= max(catalogFloor, 3*cur.took)
	if !read && !issues && cur.key == key {
		return nil
	}
	changed := m.openChanged.Swap(false)
	next, err := m.buildCatalog(ctx, cur, read, repos, &s)
	if err != nil {
		if changed {
			m.openChanged.Store(true)
		}
		return err
	}
	next.key = key
	if next.cut && (cur == nil || !cur.cut) {
		m.log.WarnContext(ctx, "catalog cut", slog.Int("extensions", next.exts.Len()))
	}
	m.catalog.Store(next)
	m.issues.Publish(next.snapshot)
	return nil
}

// matchRepos are the configured repositories with match on whose rows are in use, in settings
// order.
func matchRepos(confs []Repository, rows []repoRow) []matchRepo {
	var out []matchRepo
	for _, c := range confs {
		if c.Match != MatchOn {
			continue
		}
		r := findRow(rows, c.Repo)
		if r == nil || !r.inUse() {
			continue
		}
		out = append(out, matchRepo{key: r.Repo, name: displayName(r.Repo, r.FullName), indexed: r.Since != nil, skip: c.SkippedLabels(), site: c.SiteProblemLabels()})
	}
	return out
}

// catalogKey is the match repositories a map's issues are read from, with their names,
// progress and labels, and how many days back fixed ones are.
func catalogKey(repos []matchRepo, fixedDays int) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(fixedDays) + "\x01")
	for _, r := range repos {
		b.WriteString(r.key + "\x00" + r.name + "\x00" + strconv.FormatBool(r.indexed) + "\x00" + strings.Join(r.skip, labelSep) +
			"\x00" + strings.Join(r.site, labelSep) + "\x01")
	}
	return b.String()
}

// catalogSum identifies a catalog read: its extensions, their names in order, and the cut.
func catalogSum(exts []extmatch.Extension, cut bool) [sha256.Size]byte {
	h := sha256.New()
	for _, e := range exts {
		h.Write([]byte(e.Pkg))
		for _, n := range e.Names {
			h.Write([]byte{0})
			h.Write([]byte(n))
		}
		h.Write([]byte{1})
	}
	h.Write([]byte(strconv.FormatBool(cut)))
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum
}

// buildCatalog builds a map: with read, the catalog read and, unless it and hint_ignore are
// those of cur, new extissues.Catalog; otherwise cur's. Then every open issue of repos, read in
// pages, is listed under each extension its title or form value names, but those with a skipped label;
// then the fixed ones (mapFixed) and the site problems (mapSite).
func (m *Module) buildCatalog(ctx context.Context, cur *catalogBuild, read bool, repos []matchRepo, s *Settings) (
	*catalogBuild, error,
) {
	start := m.now()
	c := &catalogBuild{built: start}
	if cur != nil {
		c.exts, c.cut, c.sum, c.ignore, c.read = cur.exts, cur.cut, cur.sum, cur.ignore, cur.read
	}
	if read {
		exts, cut, err := m.catalogSrc.Extensions(ctx)
		if err != nil {
			return nil, fmt.Errorf("catalog: %w", err)
		}
		c.read = start
		if sum := catalogSum(exts, cut); cur == nil || sum != cur.sum || s.HintIgnore != cur.ignore {
			c.exts, c.cut, c.sum, c.ignore = extissues.NewCatalog(exts, s.IgnoreNames()), cut, sum, s.HintIgnore
		}
	}
	c.snapshot = extissues.NewSnapshot(c.exts, slices.ContainsFunc(repos, func(r matchRepo) bool { return r.indexed }))
	issues := 0
	if c.exts.Len() > 0 {
		for _, r := range repos {
			n, err := m.mapRepo(ctx, c.snapshot, r)
			if err != nil {
				return nil, err
			}
			issues += n
		}
	}
	fixed, err := m.mapFixed(ctx, c.snapshot, repos, s.fixedDays())
	if err != nil {
		return nil, err
	}
	if err := m.mapSite(ctx, c.snapshot, repos, s.IgnoreNames()); err != nil {
		return nil, err
	}
	c.took = m.now().Sub(start)
	m.log.DebugContext(ctx, "catalog built", slog.Int("extensions", c.exts.Len()), slog.Int("issues", issues), slog.Int("fixed", fixed),
		slog.Bool("read", read), slog.Duration("took", c.took))
	return c, nil
}

// mapRepo lists r's open issues in s, a page at a time, but those with a skipped label; n counts
// those naming an extension.
func (m *Module) mapRepo(ctx context.Context, s *extissues.Snapshot, r matchRepo) (n int, err error) {
	after := 0
	for {
		page, err := openIssuesAfter(ctx, m.pool, m.guild, r.key, after, openPage)
		if err != nil {
			return n, err
		}
		for i := range page {
			it := &page[i]
			if r.skipped(it.Labels) {
				continue
			}
			if s.Add(&extissues.Issue{
				Key: r.key, Repo: r.name, Number: int(it.Number), Title: it.Title, Updated: it.UpdatedAt, Site: len(among(it.Labels, r.site)) > 0,
			}, it.FormValue) {
				n++
			}
		}
		if len(page) < openPage {
			return n, nil
		}
		after = int(page[len(page)-1].Number)
	}
}

// namedIssue is a closed issue and the packages it is about (named).
type namedIssue struct {
	issue extissues.Issue
	pkgs  []string
}

// mapFixed lists in s the issues of repos closed as completed in the last days whose extension came out
// since, but those with a skipped label; n counts them. What is listed now is read once.
func (m *Module) mapFixed(ctx context.Context, s *extissues.Snapshot, repos []matchRepo, days int) (n int, err error) {
	if days == 0 || s.Len() == 0 {
		return 0, nil
	}
	cutoff := m.now().AddDate(0, 0, -days)
	var issues []namedIssue
	var pkgs []string
	for _, r := range repos {
		about, ferr := m.fixedOf(ctx, s, r, cutoff)
		if ferr != nil {
			return 0, ferr
		}
		for i := range about {
			pkgs = append(pkgs, about[i].pkgs...)
		}
		issues = append(issues, about...)
	}
	slices.Sort(pkgs)
	listed, err := m.catalogSrc.Listed(ctx, m.pool, slices.Compact(pkgs))
	if err != nil {
		return 0, fmt.Errorf("catalog: %w", err)
	}
	span := longestSpan(m.catalogSrc.Interval())
	for i := range issues {
		f := &issues[i]
		versions := make(map[string]string, len(f.pkgs))
		for _, p := range f.pkgs {
			if v, ok := newerVersion(listed[p], f.issue.Closed, span); ok {
				versions[p] = v
			}
		}
		if s.AddFixed(&f.issue, versions) {
			n++
		}
	}
	return n, nil
}

// fixedOf are r's issues closed as completed after cutoff that are about an extension of s, but those with
// a skipped label.
func (m *Module) fixedOf(ctx context.Context, s *extissues.Snapshot, r matchRepo, cutoff time.Time) ([]namedIssue, error) {
	rows, err := fixedIssues(ctx, m.pool, m.guild, r.key, cutoff, maxFixedIssues)
	if err != nil {
		return nil, err
	}
	var out []namedIssue
	for i := range rows {
		it := &rows[i]
		if r.skipped(it.Labels) {
			continue
		}
		if pkgs := named(s, it.Title, it.FormValue); len(pkgs) > 0 {
			out = append(out, namedIssue{extissues.Issue{Key: r.key, Repo: r.name, Number: int(it.Number), Title: it.Title, Closed: it.ClosedAt}, pkgs})
		}
	}
	return out, nil
}

// catalogHealth is the catalog's part of health: while hints run (on or trial), a problem for
// extension settings that are invalid or hold no repository, or, once a map is built, for an
// empty catalog; and a figure while the catalog is cut at a bound. n and valid are the catalog's
// Configured.
func catalogHealth(c *catalogBuild, n int, valid bool, hints HintMode, h *core.Health) {
	if c != nil && c.cut {
		h.Figure(msgHealthCatalogCut(), core.Count(c.exts.Len()))
	}
	if hints != HintsOff {
		extensionsProblem(c, n, valid, msgHealthHints(), "github.hints", h)
	}
}

// matches reports whether a repository has extension issues (its Match).
func matches(s *Settings) bool {
	return slices.ContainsFunc(s.Repositories, func(r Repository) bool { return r.Match == MatchOn })
}

// extensionsProblem adds the problem subject, the part with the setting part, has with the extension index: settings that are invalid
// or hold no repository, or an empty build of the catalog (c, nil when none matters).
func extensionsProblem(c *catalogBuild, n int, valid bool, subject core.Msg, part string, h *core.Health) {
	p := core.Problem{State: core.StateDegraded, Subject: subject, Part: part, Fix: core.FixSetting(extindex.Name, "repositories")}
	switch {
	case !valid:
		p.Text, p.Fix = msgHealthExtensionsInvalid(), core.FixSetting(extindex.Name, "")
	case n == 0:
		p.Text = msgHealthExtensionsNone()
	case c != nil && c.exts.Len() == 0:
		p.Text = msgHealthExtensionsEmpty()
	default:
		return
	}
	h.Add(p)
}
