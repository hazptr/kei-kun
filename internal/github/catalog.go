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
	Configured() (n int, valid bool)
	// Changes, HeadAt, ListedCodes and Interval are extindex.Service's: the change log fixed replies
	// follow (ADR 0027 §1).
	Changes(ctx context.Context, q db.DBTX, after int64, limit int) ([]extindex.ChangeSet, int64, error)
	HeadAt(ctx context.Context, q db.DBTX, t time.Time) (int64, error)
	ListedCodes(ctx context.Context, q db.DBTX, keys []extindex.PackageKey) (map[extindex.PackageKey]int64, error)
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
)

// catalogBuild is one build of the catalog job: the snapshot it published (extissues), of the
// open issues of match repositories, and what the next run compares with.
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
	// key is the match repositories the issues were read from (catalogKey); built is when, took
	// how long the build took.
	key   string
	built time.Time
	took  time.Duration
}

// matchRepo is a repository whose open issues the map indexes: match on and its rows in use.
type matchRepo struct {
	key, name string // the configured key; the display name (GitHub's full_name once checked)
	indexed   bool   // its backfill listed a page
	// skip are its skip_labels, folded: an open issue with one is left out of the map.
	skip []string
}

// catalogRun is one run of the catalog job (every catalogTick), under catalogBudget. The map is
// rebuilt, the catalog read again, when none was built yet, catalogEvery has passed since the
// last read, or hint_ignore changed; it is rebuilt from the published matcher when the match
// repositories changed (their rows' use, names, backfill started, skip_labels), or when an item write
// changed an open issue and the floor (catalogFloor, or 3× the last build's time) has passed
// since the last build. Only the database's and the catalog's errors are returned; the
// published map stays meanwhile.
func (m *Module) catalogRun(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, m.catalogBudget)
	defer cancel()
	s := m.settings.Current()
	rows, err := listRepos(ctx, m.pool, m.guild)
	if err != nil {
		return err
	}
	repos := matchRepos(configured(&s), rows)
	key := catalogKey(repos)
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
		if r == nil || !inUse(r) {
			continue
		}
		out = append(out, matchRepo{key: r.Repo, name: displayName(r.Repo, r.FullName), indexed: r.Since != nil, skip: c.SkippedLabels()})
	}
	return out
}

// catalogKey is the match repositories a map's issues are read from, with their names,
// progress and skipped labels.
func catalogKey(repos []matchRepo) string {
	var b strings.Builder
	for _, r := range repos {
		b.WriteString(r.key + "\x00" + r.name + "\x00" + strconv.FormatBool(r.indexed) + "\x00" + strings.Join(r.skip, labelSep) + "\x01")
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
// pages, is listed under each extension its title or form value names, but those with a skipped label.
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
	c.took = m.now().Sub(start)
	m.log.DebugContext(ctx, "catalog built", slog.Int("extensions", c.exts.Len()), slog.Int("issues", issues),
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
			if s.Add(&extissues.Issue{Key: r.key, Repo: r.name, Number: it.Number, Title: it.Title, Updated: it.Updated}, it.FormValue) {
				n++
			}
		}
		if len(page) < openPage {
			return n, nil
		}
		after = page[len(page)-1].Number
	}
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
		extensionsProblem(c, n, valid, msgHealthHints(), h)
	}
}

// extensionsProblem adds the problem subject has with the extension index: settings that are invalid
// or hold no repository, or an empty build of the catalog (c, nil when none matters).
func extensionsProblem(c *catalogBuild, n int, valid bool, subject core.Msg, h *core.Health) {
	p := core.Problem{State: core.StateDegraded, Subject: subject, Fix: core.FixSetting(extindex.Name, "repositories")}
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
