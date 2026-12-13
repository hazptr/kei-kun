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
	"unicode/utf8"

	"github.com/hazptr/kei-kun/internal/core"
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
}

// Hint health lines (ADR 0017 §7): each names the settings page that fixes it.
const (
	hintsInvalid = "Hints: the extension settings are invalid. Fix them in Settings → Extensions."
	hintsNoRepos = "Hints: no extension repositories. Add one in Settings → Extensions."
	hintsNoExts  = "Hints: no extensions yet (repositories not loaded). See Settings → Extensions."
)

// The catalog job's schedule and the map's bounds (ADR 0011 §8; docs/architecture.md, Memory
// budget).
const (
	catalogTick   = 10 * time.Second // how often the job looks for a reason to rebuild
	catalogEvery  = 10 * time.Minute // the catalog read again, with no other reason
	catalogFloor  = 30 * time.Second // the least time between rebuilds an issue change asks for
	catalogBudget = time.Minute      // one run's deadline: a hung read becomes the host's backoff
	// maxTop is the newest open issues kept per extension: hints show at most 3 in all, /ext 3.
	maxTop = 3
	// maxMapTitle is the runes of a title the map keeps: one past the 100 hints and /ext show,
	// so their cut still shows.
	maxMapTitle = maxHintTitle + 1
	// openPage is the open issues read per query while the map is built.
	openPage = 1000
)

// catalogMap is one build of the catalog job: the matcher and, for every extension it holds,
// the open issues of match repositories whose title or form value names it. Immutable once
// published, so handlers read it without a lock.
type catalogMap struct {
	matcher *extmatch.Matcher
	// pkgs are the extensions the matcher holds; byPkg has an entry for each.
	pkgs  []string
	byPkg map[string]*pkgIssues
	cut   bool // the catalog stopped at a bound
	// sum identifies the catalog read (catalogSum) and ignore the hint_ignore the matcher was
	// built with: a rebuild with both unchanged reuses the matcher. read is when the catalog was
	// last read.
	sum    [sha256.Size]byte
	ignore string
	read   time.Time
	// indexed: a repository with match on had its rows in use and its index started (§8's
	// "nothing to search" otherwise).
	indexed bool
	// key is the match repositories the issues were read from (catalogKey); built is when, took
	// how long the build took.
	key   string
	built time.Time
	took  time.Duration
}

// pkgIssues is one extension's open issues: how many, and the newest maxTop, newest updated
// first. An issue naming several extensions is shared between their entries.
type pkgIssues struct {
	count int
	top   []*mapIssue
}

// mapIssue is an open issue as the map keeps it: its link is built when read.
type mapIssue struct {
	key     string // the configured key, shared by the repository's issues: what hint rows store
	repo    string // the display name, shared by the repository's issues
	number  int
	title   string // cut to maxMapTitle runes
	updated time.Time
}

// issue is it as extmatch shares it, with its link (ADR 0011 §6).
func (it *mapIssue) issue() extmatch.Issue {
	return extmatch.Issue{Repo: it.repo, Number: it.number, Title: it.title, URL: itemURL(it.repo, it.number, false), Updated: it.updated}
}

// matchRepo is a repository whose open issues the map indexes: match on and its rows in use.
type matchRepo struct {
	key, name string // the configured key; the display name (GitHub's full_name once checked)
	indexed   bool   // its backfill listed a page
}

// catalogRun is one run of the catalog job (every catalogTick), under catalogBudget. The map is
// rebuilt, the catalog read again, when none was built yet, catalogEvery has passed since the
// last read, or hint_ignore changed; it is rebuilt from the published matcher when the match
// repositories changed (their rows' use, names, backfill started), or when an item write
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
		m.log.WarnContext(ctx, "catalog cut", slog.Int("extensions", len(next.pkgs)))
	}
	m.catalog.Store(next)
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
		out = append(out, matchRepo{key: r.Repo, name: displayName(r.Repo, r.FullName), indexed: r.Since != nil})
	}
	return out
}

// catalogKey is the match repositories a map's issues are read from, with their names and
// progress.
func catalogKey(repos []matchRepo) string {
	var b strings.Builder
	for _, r := range repos {
		b.WriteString(r.key + "\x00" + r.name + "\x00" + strconv.FormatBool(r.indexed) + "\x01")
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
// those of cur, a new matcher; otherwise cur's matcher. Then every open issue of repos, read in
// pages, is listed under each extension its title or form value names.
func (m *Module) buildCatalog(ctx context.Context, cur *catalogMap, read bool, repos []matchRepo, s *Settings) (
	*catalogMap, error,
) {
	start := m.now()
	c := &catalogMap{built: start}
	if cur != nil {
		c.matcher, c.pkgs, c.cut, c.sum, c.ignore, c.read = cur.matcher, cur.pkgs, cur.cut, cur.sum, cur.ignore, cur.read
	}
	if read {
		exts, cut, err := m.catalogSrc.Extensions(ctx)
		if err != nil {
			return nil, fmt.Errorf("catalog: %w", err)
		}
		c.read = start
		if sum := catalogSum(exts, cut); cur == nil || sum != cur.sum || s.HintIgnore != cur.ignore {
			c.pkgs = make([]string, len(exts))
			for i := range exts {
				c.pkgs[i] = exts[i].Pkg
			}
			c.matcher, c.cut, c.sum, c.ignore = extmatch.New(exts, s.IgnoreNames()), cut, sum, s.HintIgnore
		}
	}
	c.byPkg = make(map[string]*pkgIssues, len(c.pkgs))
	for _, p := range c.pkgs {
		c.byPkg[p] = &pkgIssues{}
	}
	for _, r := range repos {
		c.indexed = c.indexed || r.indexed
	}
	issues := 0
	if len(c.pkgs) > 0 {
		for _, r := range repos {
			n, err := m.mapRepo(ctx, c, r)
			if err != nil {
				return nil, err
			}
			issues += n
		}
	}
	c.took = m.now().Sub(start)
	m.log.DebugContext(ctx, "catalog built", slog.Int("extensions", len(c.pkgs)), slog.Int("issues", issues),
		slog.Bool("read", read), slog.Duration("took", c.took))
	return c, nil
}

// mapRepo lists r's open issues in c, a page at a time; n counts those naming an extension.
func (m *Module) mapRepo(ctx context.Context, c *catalogMap, r matchRepo) (n int, err error) {
	after := 0
	for {
		page, err := openIssuesAfter(ctx, m.pool, m.guild, r.key, after, openPage)
		if err != nil {
			return n, err
		}
		for i := range page {
			if c.add(&r, &page[i]) {
				n++
			}
		}
		if len(page) < openPage {
			return n, nil
		}
		after = page[len(page)-1].Number
	}
}

// add lists it, an open issue of r, under every extension its title or form value names; false
// when it names none.
func (c *catalogMap) add(r *matchRepo, it *openIssue) bool {
	pkgs := c.matcher.Find(it.Title)
	if it.FormValue != "" {
		for _, p := range c.matcher.Find(it.FormValue) {
			if !slices.Contains(pkgs, p) {
				pkgs = append(pkgs, p)
			}
		}
	}
	var is *mapIssue // made once it enters a top
	for _, p := range pkgs {
		e := c.byPkg[p] // the matcher names only held extensions
		e.count++
		at := topIndex(e.top, it.Updated)
		if at >= maxTop {
			continue
		}
		if is == nil {
			is = &mapIssue{key: r.key, repo: r.name, number: it.Number, title: cutRunes(it.Title, maxMapTitle), updated: it.Updated}
		}
		e.top = insertTop(e.top, at, is)
	}
	return len(pkgs) > 0
}

// topIndex is where an issue updated at updated goes in top, newest first: after those updated
// at the same time or later, so a tie keeps the issue met first.
func topIndex(top []*mapIssue, updated time.Time) int {
	for i, t := range top {
		if updated.After(t.updated) {
			return i
		}
	}
	return len(top)
}

// insertTop puts is at i in top, keeping at most maxTop.
func insertTop(top []*mapIssue, i int, is *mapIssue) []*mapIssue {
	if top == nil {
		top = make([]*mapIssue, 0, maxTop)
	}
	if len(top) < maxTop {
		top = append(top, nil)
	}
	copy(top[i+1:], top[i:len(top)-1])
	top[i] = is
	return top
}

// OpenIssues implements extlookup.IssueFinder (ADR 0011 §10): e's open issues, by its package,
// from the last map. ok is false when there is nothing to search: no token, no repository with
// match on and rows in use, no index yet (none of those has listed a page, or no map was built
// since the start), or a package the map doesn't hold (past the catalog's cut, without a name
// the matcher can use, or listed since the last read). It reads only the published map: no
// database, no request.
func (m *Module) OpenIssues(_ context.Context, e extmatch.Extension) (is extmatch.Issues, ok bool, err error) {
	if m.token == "" {
		return extmatch.Issues{}, false, nil
	}
	c := m.catalog.Load()
	if c == nil || !c.indexed {
		return extmatch.Issues{}, false, nil
	}
	p, held := c.byPkg[e.Pkg]
	if !held {
		return extmatch.Issues{}, false, nil
	}
	is = extmatch.Issues{Count: p.count, Top: make([]extmatch.Issue, len(p.top))}
	for i, t := range p.top {
		is.Top[i] = t.issue()
	}
	return is, true, nil
}

// catalogHealth is the catalog's part of health: while hints run (on or trial), a Degraded line
// for extension settings that are invalid or hold no repository, or, once a map is built, for an
// empty catalog; and a Catalog field while the catalog is cut at a bound. n and valid are the
// catalog's Configured.
func catalogHealth(c *catalogMap, n int, valid bool, hints HintMode, h *core.Health) (problem string) {
	if c != nil && c.cut {
		h.Fields = append(h.Fields, core.Field{Name: "Catalog", Value: "cut at " + strconv.Itoa(len(c.pkgs)) + " extensions"})
	}
	switch {
	case hints == HintsOff:
		return ""
	case !valid:
		return hintsInvalid
	case n == 0:
		return hintsNoRepos
	case c != nil && len(c.pkgs) == 0:
		return hintsNoExts
	default:
		return ""
	}
}

// cutRunes is s cut to at most n runes.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}
