// Package extissues shares which extension a text names and that extension's open and recently
// fixed issues, and its site's problems (ADR 0011 §8, ADR 0017, ADR 0028): one immutable Snapshot in
// memory, swapped whole.
// The GitHub module builds and publishes it; its hints, /ext and other features read it. No table,
// no settings, no feature imported.
package extissues

import (
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/hazptr/kei-kun/internal/extmatch"
)

const (
	// MaxTop is the newest open issues, and the newest fixed ones, kept per extension.
	MaxTop = 3
	// MaxTitle is the most runes of an issue's title a reader shows. A snapshot keeps one more,
	// so the reader's cut still shows.
	MaxTitle = 100
	// MaxName is MaxTitle for an extension's name.
	MaxName = 60
)

// Issue is one issue that names an extension.
type Issue struct {
	Key     string // the repository as the publisher's settings name it
	Repo    string // owner/name, as shown
	Number  int
	Title   string
	URL     string
	Updated time.Time // of an open issue
	Closed  time.Time // of a closed one; zero while open
	Site    bool      // it has one of its repository's site problem labels
}

// Issues is a count of open issues and the newest few.
type Issues struct {
	Count int
	Top   []Issue // at most MaxTop, newest updated first
}

// Extension is what a snapshot holds of one extension.
type Extension struct {
	Name   string // its display name, the first the catalog kept
	Issues Issues
	// Fixed are the newest issues closed as completed before Version, the one listed now, came out: at
	// most MaxTop, newest closing first. Version is "" without any.
	Fixed   []Issue
	Version string
	// Site are the newest site problems closed though the extension is still listed: at most MaxTop, newest
	// closing first. The open ones are among Issues.
	Site []Issue
}

// Removed is an extension no longer listed, and the site problems it was removed with, open or closed:
// at most MaxTop, newest first.
type Removed struct {
	Name   string
	At     time.Time // when it was removed
	Issues []Issue
}

// Catalog is the extensions a snapshot is about: the matcher over their names and each one's
// display name. Immutable, so consecutive snapshots share one.
type Catalog struct {
	matcher *extmatch.Matcher
	exts    []named
	names   []string // all of them, as given
	// twins are the packages of each display name that several have, by the name normalised.
	twins map[string][]string
}

type named struct{ pkg, name string }

// NewCatalog returns the catalog of exts, names equal to one of ignore left out of the matcher
// (extmatch.New).
func NewCatalog(exts []extmatch.Extension, ignore []string) *Catalog {
	c := &Catalog{matcher: extmatch.New(exts, ignore), exts: make([]named, len(exts))}
	for i, e := range exts {
		c.exts[i].pkg = e.Pkg
		c.names = append(c.names, e.Names...)
		if len(e.Names) > 0 {
			c.exts[i].name = keep(e.Names[0], MaxName)
		}
	}
	c.twins = twins(c.exts)
	return c
}

// twins are the packages of exts by display name, normalised, where several share one.
func twins(exts []named) map[string][]string {
	first, out := make(map[string]string, len(exts)), map[string][]string{}
	for _, e := range exts {
		n := extmatch.Normalize(e.name)
		p, ok := first[n]
		switch {
		case !ok:
			first[n] = e.pkg
		case out[n] == nil:
			out[n] = []string{p, e.pkg}
		default:
			out[n] = append(out[n], e.pkg)
		}
	}
	return out
}

// Len is how many extensions c holds.
func (c *Catalog) Len() int { return len(c.exts) }

// Find returns the packages text names (extmatch.Matcher.Find); none without a catalog.
func (c *Catalog) Find(text string) []string {
	if c == nil {
		return nil
	}
	return c.matcher.Find(text)
}

// Screen returns the packages a screen's lines name (extmatch.Matcher.Screen); none without a catalog.
func (c *Catalog) Screen(lines []string) []string {
	if c == nil {
		return nil
	}
	return c.matcher.Screen(lines)
}

// reads is the matcher over the names; nil without a catalog.
func (c *Catalog) reads() *extmatch.Matcher {
	if c == nil {
		return nil
	}
	return c.matcher
}

// has reports whether name is, or holds, the name of an extension of c, one that several share included.
func (c *Catalog) has(name string) bool {
	return len(c.Find(name)) > 0 || c.twins[extmatch.Normalize(name)] != nil
}

// Snapshot is a catalog and the open and recently fixed issues that name each of its extensions, and the
// extensions removed lately with theirs. It is built with NewSnapshot, SetRemoved and the Add methods,
// then immutable: published, it is read without a lock. The zero value holds nothing.
type Snapshot struct {
	catalog *Catalog
	gone    *Catalog // the removed ones; nil without any
	removed map[string]*removal
	byPkg   map[string]*entry
	repos   []string // the keys of the open issues' repositories, which openIssue counts
	indexed bool
}

// entry is one extension's name, open and fixed issues. An issue naming several extensions is shared
// between their entries.
type entry struct {
	name string
	open []openIssue
	top  []*kept

	fixed   []*kept
	version string // with fixed: the one listed now

	site []*kept // closed site problems
}

// removal is a removed extension and the site problems it was removed with.
type removal struct {
	name string
	at   time.Time
	top  []*kept
}

// openIssue is one of an extension's open issues: its repository in Snapshot.repos, and its number.
type openIssue struct{ repo, number int32 }

// kept is an issue as a snapshot stores it: its link is built when read.
type kept struct {
	key, repo string // shared by the repository's issues
	number    int
	title     string    // at most MaxTitle+1 runes
	at        time.Time // updated; closed for a closed one
	closed    bool
	site      bool
}

// NewSnapshot returns a snapshot of c with no issues yet. indexed says whether there is an issue
// index at all: without one a count of 0 means nothing.
func NewSnapshot(c *Catalog, indexed bool) *Snapshot {
	s := &Snapshot{catalog: c, byPkg: make(map[string]*entry, len(c.exts)), indexed: indexed}
	for _, e := range c.exts {
		s.byPkg[e.pkg] = &entry{name: e.name}
	}
	return s
}

// Add lists it, an open issue (its URL isn't read), under every extension its title or formValue
// names; false when they name none. Only before s is published.
func (s *Snapshot) Add(it *Issue, formValue string) bool {
	pkgs := s.Find(it.Title)
	if formValue != "" {
		for _, p := range s.Find(formValue) {
			if !slices.Contains(pkgs, p) {
				pkgs = append(pkgs, p)
			}
		}
	}
	if len(pkgs) == 0 {
		return false
	}
	repo := slices.Index(s.repos, it.Key)
	if repo < 0 {
		repo = len(s.repos)
		s.repos = append(s.repos, it.Key)
	}
	var k *kept // made once it enters a top
	for _, p := range pkgs {
		e := s.byPkg[p]                                                   // the matcher names only held extensions
		e.open = append(e.open, openIssue{int32(repo), int32(it.Number)}) //nolint:gosec // GitHub's numbers are stored as INT
		at := topIndex(e.top, it.Updated)
		if at >= MaxTop {
			continue
		}
		if k == nil {
			k = newKept(it)
		}
		e.top = insertTop(e.top, at, k)
	}
	return true
}

// AddFixed lists it, a fixed issue, under the packages of versions: those it is about that came out
// after it was closed, with the version of each listed now. One is left out when another held package
// has its name and isn't in versions at the same version: a reader couldn't tell which is meant. False
// when none is left. Only before s is published.
func (s *Snapshot) AddFixed(it *Issue, versions map[string]string) bool {
	var k *kept
	for p, v := range versions {
		e := s.byPkg[p]
		if slices.ContainsFunc(s.catalog.twins[extmatch.Normalize(e.name)], func(o string) bool { return versions[o] != v }) {
			continue
		}
		if k == nil {
			k = newKept(it)
		}
		e.version = v
		e.fixed = addTop(e.fixed, k)
	}
	return k != nil
}

// AddSite lists it, a closed site problem, under pkgs, those it is about that are still listed. One is
// left out when another held package has its name and isn't in pkgs, as AddFixed does. False when none is
// left. Only before s is published.
func (s *Snapshot) AddSite(it *Issue, pkgs []string) bool {
	k, added := newKept(it), false
	for _, p := range pkgs {
		e := s.byPkg[p]
		if !slices.ContainsFunc(s.catalog.twins[extmatch.Normalize(e.name)], func(o string) bool { return !slices.Contains(pkgs, o) }) {
			e.site, added = addTop(e.site, k), true
		}
	}
	return added
}

// SetRemoved sets the extensions no longer listed, each removed at at, names equal to one of ignore left
// out. A name that is also a listed extension's is left out: who writes it means the listed one. So is an
// extension whose display name is one. A listed name that holds a removed one ("Example Scans Plus" when
// "Example Scans" was removed) isn't it. Only before s is published, once.
func (s *Snapshot) SetRemoved(exts []extmatch.Extension, at map[string]time.Time, ignore []string) {
	gone := make([]extmatch.Extension, 0, len(exts))
	s.removed = make(map[string]*removal, len(exts))
	for _, e := range exts {
		if len(e.Names) == 0 || s.byPkg[e.Pkg] != nil || s.catalog.has(e.Names[0]) {
			continue
		}
		names := slices.DeleteFunc(slices.Clone(e.Names), s.catalog.has)
		gone = append(gone, extmatch.Extension{Pkg: e.Pkg, Names: names})
		s.removed[e.Pkg] = &removal{name: keep(names[0], MaxName), at: at[e.Pkg]}
	}
	s.gone = NewCatalog(gone, ignore)
	var longer []string
	for _, n := range s.catalog.names {
		if len(s.gone.Find(n)) > 0 {
			longer = append(longer, n)
		}
	}
	if len(longer) > 0 {
		s.gone = NewCatalog(gone, append(longer, ignore...))
	}
}

// AddRemoved lists it, a site problem, under pkgs, the removed extensions (SetRemoved) removed with it.
// Only before s is published.
func (s *Snapshot) AddRemoved(it *Issue, pkgs []string) {
	k := newKept(it)
	for _, p := range pkgs {
		s.removed[p].top = addTop(s.removed[p].top, k)
	}
}

// newKept is it as stored.
func newKept(it *Issue) *kept {
	k := &kept{key: it.Key, repo: it.Repo, number: it.Number, title: keep(it.Title, MaxTitle), at: it.Updated, site: it.Site}
	if !it.Closed.IsZero() {
		k.at, k.closed = it.Closed, true
	}
	return k
}

// issue is k as read.
func (k *kept) issue() Issue {
	it := Issue{
		Key: k.key, Repo: k.repo, Number: k.number, Title: k.title, Site: k.site,
		URL: "https://github.com/" + k.repo + "/issues/" + strconv.Itoa(k.number),
	}
	if k.closed {
		it.Closed = k.at
	} else {
		it.Updated = k.at
	}
	return it
}

// readTop is top as read.
func readTop(top []*kept) []Issue {
	out := make([]Issue, len(top))
	for i, k := range top {
		out[i] = k.issue()
	}
	return out
}

// Len is how many extensions s holds.
func (s *Snapshot) Len() int { return len(s.byPkg) }

// HasCatalog reports whether the extensions are known, none listed included: false until a first snapshot is
// published.
func (s *Snapshot) HasCatalog() bool { return s.catalog != nil }

// Indexed reports whether there is an issue index to count from.
func (s *Snapshot) Indexed() bool { return s.indexed }

// Find returns the packages text names (extmatch.Matcher.Find).
func (s *Snapshot) Find(text string) []string { return s.catalog.Find(text) }

// Screen returns the packages a screen's lines name (extmatch.Matcher.Screen).
func (s *Snapshot) Screen(lines []string) []string { return s.catalog.Screen(lines) }

// Name is the display name of pkg, a listed extension; false when s doesn't hold it.
func (s *Snapshot) Name(pkg string) (string, bool) {
	e, ok := s.byPkg[pkg]
	if !ok {
		return "", false
	}
	return e.name, true
}

// FindOutside is what text names in names but not in s (extmatch.Matcher.FindOutside): a name within a listed
// extension's longer one, or an ignored one, isn't meant.
func (s *Snapshot) FindOutside(names *extmatch.Matcher, text string) []string {
	return names.FindOutside(text, s.catalog.reads())
}

// ScreenOutside is FindOutside for a screen's lines.
func (s *Snapshot) ScreenOutside(names *extmatch.Matcher, lines []string) []string {
	return names.ScreenOutside(lines, s.catalog.reads())
}

// Gone is the catalog of the removed extensions; nil without any.
func (s *Snapshot) Gone() *Catalog { return s.gone }

// Removed is what s holds of pkg, a removed extension; false when it holds none.
func (s *Snapshot) Removed(pkg string) (Removed, bool) {
	r, ok := s.removed[pkg]
	if !ok {
		return Removed{}, false
	}
	return Removed{Name: r.name, At: r.at, Issues: readTop(r.top)}, true
}

// Extension is what s holds of pkg; false when it doesn't hold it.
func (s *Snapshot) Extension(pkg string) (Extension, bool) {
	e, ok := s.byPkg[pkg]
	if !ok {
		return Extension{}, false
	}
	return Extension{
		Name: e.name, Issues: Issues{Count: len(e.open), Top: readTop(e.top)},
		Fixed: readTop(e.fixed), Version: e.version, Site: readTop(e.site),
	}, true
}

// Open are the numbers of pkg's open issues in the repository key, all of them.
func (s *Snapshot) Open(pkg, key string) []int32 {
	e, ok := s.byPkg[pkg]
	repo := slices.Index(s.repos, key)
	if !ok || repo < 0 {
		return nil
	}
	var out []int32
	for _, o := range e.open {
		if int(o.repo) == repo {
			out = append(out, o.number)
		}
	}
	return out
}

// Service holds the published snapshot. Safe for concurrent use.
type Service struct {
	current atomic.Pointer[Snapshot]
}

// New returns a service holding an empty snapshot, which it keeps while nothing is published.
func New() *Service {
	s := &Service{}
	s.current.Store(&Snapshot{})
	return s
}

// Publish makes snap the current snapshot; it must not change from here on.
func (s *Service) Publish(snap *Snapshot) { s.current.Store(snap) }

// Current is the snapshot last published. A reader making several calls makes them on one
// snapshot.
func (s *Service) Current() *Snapshot { return s.current.Load() }

// OpenIssues are the open issues that name pkg; false when there is nothing to count: no issue
// index, or a package the snapshot doesn't hold.
func (s *Service) OpenIssues(pkg string) (Issues, bool) {
	snap := s.Current()
	if !snap.Indexed() {
		return Issues{}, false
	}
	e, ok := snap.Extension(pkg)
	return e.Issues, ok
}

// RemovedWith are the site problems the extension pkg was removed with; none for one not removed lately.
func (s *Service) RemovedWith(pkg string) []Issue {
	r, _ := s.Current().Removed(pkg)
	return r.Issues
}

// topIndex is where an issue dated at goes in top, newest first: after those of the same date
// or later, so a tie keeps the issue met first.
func topIndex(top []*kept, at time.Time) int {
	for i, t := range top {
		if at.After(t.at) {
			return i
		}
	}
	return len(top)
}

// addTop is top with k where it belongs, at most MaxTop.
func addTop(top []*kept, k *kept) []*kept {
	if i := topIndex(top, k.at); i < MaxTop {
		return insertTop(top, i, k)
	}
	return top
}

// insertTop puts k at i in top, keeping at most MaxTop.
func insertTop(top []*kept, i int, k *kept) []*kept {
	if top == nil {
		top = make([]*kept, 0, MaxTop)
	}
	if len(top) < MaxTop {
		top = append(top, nil)
	}
	copy(top[i+1:], top[i:len(top)-1])
	top[i] = k
	return top
}

// keep is s for a reader that cuts it to n runes: at most one rune more, copied when cut so the
// rest isn't held.
func keep(s string, n int) string {
	if utf8.RuneCountInString(s) <= n+1 {
		return s
	}
	i := 0
	for at := range s {
		if i == n+1 {
			return strings.Clone(s[:at])
		}
		i++
	}
	return s
}
