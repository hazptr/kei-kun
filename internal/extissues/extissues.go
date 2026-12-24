// Package extissues shares which extension a text names and that extension's open and recently
// fixed issues (ADR 0011 §8, ADR 0017, ADR 0028): one immutable Snapshot in memory, swapped whole.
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
	Closed  time.Time // of a fixed one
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
}

// Catalog is the extensions a snapshot is about: the matcher over their names and each one's
// display name. Immutable, so consecutive snapshots share one.
type Catalog struct {
	matcher *extmatch.Matcher
	exts    []named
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

// Snapshot is a catalog and the open and recently fixed issues that name each of its extensions. It
// is built with NewSnapshot, Add and AddFixed, then immutable: published, it is read without a lock.
// The zero value holds nothing.
type Snapshot struct {
	catalog *Catalog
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
}

// openIssue is one of an extension's open issues: its repository in Snapshot.repos, and its number.
type openIssue struct{ repo, number int32 }

// kept is an issue as a snapshot stores it: its link is built when read.
type kept struct {
	key, repo string // shared by the repository's issues
	number    int
	title     string    // at most MaxTitle+1 runes
	at        time.Time // updated; closed for a fixed one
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
			k = newKept(it, it.Updated)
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
			k = newKept(it, it.Closed)
		}
		e.version = v
		if at := topIndex(e.fixed, it.Closed); at < MaxTop {
			e.fixed = insertTop(e.fixed, at, k)
		}
	}
	return k != nil
}

// newKept is it as stored, dated at.
func newKept(it *Issue, at time.Time) *kept {
	return &kept{key: it.Key, repo: it.Repo, number: it.Number, title: keep(it.Title, MaxTitle), at: at}
}

// issue is k as read, but for its date.
func (k *kept) issue() Issue {
	return Issue{
		Key: k.key, Repo: k.repo, Number: k.number, Title: k.title,
		URL: "https://github.com/" + k.repo + "/issues/" + strconv.Itoa(k.number),
	}
}

// Len is how many extensions s holds.
func (s *Snapshot) Len() int { return len(s.byPkg) }

// Indexed reports whether there is an issue index to count from.
func (s *Snapshot) Indexed() bool { return s.indexed }

// Find returns the packages text names (extmatch.Matcher.Find).
func (s *Snapshot) Find(text string) []string {
	if s.catalog == nil {
		return nil
	}
	return s.catalog.matcher.Find(text)
}

// Screen returns the packages a screen's lines name (extmatch.Matcher.Screen).
func (s *Snapshot) Screen(lines []string) []string {
	if s.catalog == nil {
		return nil
	}
	return s.catalog.matcher.Screen(lines)
}

// Extension is what s holds of pkg; false when it doesn't hold it.
func (s *Snapshot) Extension(pkg string) (Extension, bool) {
	e, ok := s.byPkg[pkg]
	if !ok {
		return Extension{}, false
	}
	out := Extension{
		Name: e.name, Issues: Issues{Count: len(e.open), Top: make([]Issue, len(e.top))},
		Fixed: make([]Issue, len(e.fixed)), Version: e.version,
	}
	for i, k := range e.top {
		out.Issues.Top[i] = k.issue()
		out.Issues.Top[i].Updated = k.at
	}
	for i, k := range e.fixed {
		out.Fixed[i] = k.issue()
		out.Fixed[i].Closed = k.at
	}
	return out, true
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
