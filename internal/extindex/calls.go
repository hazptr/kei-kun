package extindex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex/internal/queries"
	"github.com/hazptr/kei-kun/internal/extindex/internal/search"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// RepoState is what a consumer can tell of a repository by URL (ADR 0017 §3).
type RepoState int

// Repository states.
const (
	RepoUnknown RepoState = iota // can't tell yet: hold the rows
	RepoPresent                  // configured, its feed stored and seeded
	RepoRemoved                  // not configured, and a poll has deleted its feed
)

// ChangeSet is one change log row: a changed index's changes.
type ChangeSet struct {
	ID  int64
	URL string    // normalised
	At  time.Time // the database's clock (ADR 0017 §5)
	// Since is when the index was last known to be current before this set, on the same clock: what
	// changed did so between Since and At. Zero when unknown.
	Since   time.Time
	Changes []Change           // Compare order, capped at 2 MiB of JSON
	Omitted map[ChangeKind]int // past the cap, by kind
	// Listed is how many packages the repository lists once the changes are applied, whatever the
	// display filters; 0 when unknown (a row logged before it was counted).
	Listed int
}

// SearchQuery is /ext's autocomplete read: Text as typed, Filter applied, at most Limit rows.
type SearchQuery struct {
	Text   string
	Filter Filter
	Limit  int
}

// ExactQuery is /ext's free-text read: packages with a key equal to Text, Filter applied, at
// most Limit rows.
type ExactQuery struct {
	Text   string
	Filter Filter
	Limit  int
}

// CloseQuery is the read for a name that may be spelled wrong: packages with a name close to one of Texts, Filter
// applied, at most Limit rows.
type CloseQuery struct {
	Texts  []string
	Filter Filter
	Limit  int
}

// closeEnough is the least trigram similarity of two names that may be one spelled wrong. Lower, it finds more
// typos, and on what people really type as many wrong names as right ones.
const closeEnough = 0.5

// Found is a package one of /ext's reads found.
type Found struct {
	ID   int64
	Repo Repo // the index's name, and the configured link settings (none while invalid)
	// Package holds what the read selects: Search, Exact and Close Pkg, Name, Version, Code and Langs;
	// Row every field.
	Package   Package
	Rank      int        // Search: SearchPackages' rank
	Matches   int        // Exact: the rows on the same side (listed or removed)
	RemovedAt *time.Time // a tombstone's removal
	VersionAt *time.Time // Row: when the bot saw its code published; nil from the seed
}

// Configured is the number of repositories in the current settings. valid is false (and n 0)
// while the group is invalid.
func (s *Service) Configured() (n int, valid bool) {
	cur, ok := s.current()
	if !ok {
		return 0, false
	}
	return len(repositories(&cur)), true
}

// Sources are the GitHub repositories of the current settings (Repository.Source), each once; none while
// the group is invalid.
func (s *Service) Sources() []string {
	cur, _ := s.current()
	var out []string
	for _, r := range repositories(&cur) {
		if r.conf.Source != "" && !slices.Contains(out, r.conf.Source) {
			out = append(out, r.conf.Source)
		}
	}
	return out
}

// Filter is the display filter of the current settings (content, languages). While the group is
// invalid it fails closed: safe extensions only.
func (s *Service) Filter() Filter {
	cur, ok := s.current()
	if !ok {
		return Filter{Content: ContentSafeOnly}
	}
	langs, _ := ParseLanguages(cur.Languages) // Validate keeps it valid; an invalid one lists every language
	return Filter{Content: cur.Content, Languages: langs}
}

// Repository is a repository's state by URL (normalised here). When state is RepoPresent it also
// returns the repository (name: the index's, else ""; link settings) and its feed's seeded_at.
// RepoUnknown never deletes anything: while the group is invalid every URL is RepoUnknown, and so is a
// configured URL not seeded yet and an unconfigured one whose feed no poll has deleted yet.
func (s *Service) Repository(ctx context.Context, q db.DBTX, url string) (r Repo, seededAt time.Time, state RepoState, err error) {
	cur, ok := s.current()
	if !ok {
		return Repo{}, time.Time{}, RepoUnknown, nil
	}
	norm, ok := NormaliseURL(url)
	if !ok {
		return Repo{}, time.Time{}, RepoUnknown, nil
	}
	var conf *Repository
	for _, rp := range repositories(&cur) {
		if rp.url == norm {
			conf = &rp.conf
			break
		}
	}
	row, err := queries.New().GetFeed(ctx, q, queries.GetFeedParams{GuildID: db.ID64(s.guild), Url: norm})
	stored := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Repo{}, time.Time{}, RepoUnknown, fmt.Errorf("read feed %s: %w", norm, err)
	}
	switch {
	case conf == nil && !stored:
		return Repo{}, time.Time{}, RepoRemoved, nil
	case conf == nil || !stored || row.SeededAt == nil:
		return Repo{}, time.Time{}, RepoUnknown, nil
	}
	return Repo{Name: row.RepoName, URL: norm, Source: conf.Source, Link: conf.Link, PageURL: conf.PageURL}, *row.SeededAt, RepoPresent, nil
}

// scope is what /ext's reads cover: the configured repositories with their settings, or every
// stored feed (without link settings) while the group is invalid.
type scope struct {
	urls  []string
	repos map[string]Repository
}

func (s *Service) scope(ctx context.Context, q db.DBTX) (scope, error) {
	cur, ok := s.current()
	if ok {
		repos := repositories(&cur)
		sc := scope{urls: make([]string, len(repos)), repos: make(map[string]Repository, len(repos))}
		for i := range repos {
			sc.urls[i] = repos[i].url
			sc.repos[repos[i].url] = repos[i].conf
		}
		return sc, nil
	}
	urls, err := queries.New().FeedURLs(ctx, q, db.ID64(s.guild))
	if err != nil {
		return scope{}, fmt.Errorf("list feeds: %w", err)
	}
	return scope{urls: urls, repos: map[string]Repository{}}, nil
}

func (sc *scope) repo(url, name string) Repo {
	conf := sc.repos[url]
	link := conf.Link
	if link == "" {
		link = LinkNone
	}
	return Repo{Name: name, URL: url, Source: conf.Source, Link: link, PageURL: conf.PageURL}
}

// filterArgs are the filter as SearchPackages and ExactPackages take it, the same rule as
// Filter.Pass: any content, or the contents passed; the languages with "all", or none for
// every language.
func (f Filter) filterArgs() (anyContent bool, contents, langs []string) {
	switch f.Content {
	case ContentAll, "":
		anyContent = true
	case ContentHideNSFW:
		contents = []string{string(ContentSafe), string(ContentMixed)}
	default: // safe_only, and an unknown filter fails closed
		contents = []string{string(ContentSafe)}
	}
	if contents == nil {
		contents = []string{}
	}
	langs = []string{}
	if len(f.Languages) > 0 {
		for _, l := range f.Languages {
			langs = append(langs, strings.ToLower(l))
		}
		langs = append(langs, "all")
	}
	return anyContent, contents, langs
}

// typed is a typed name as matched: NULs removed (Postgres refuses them in text), trimmed.
func typed(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\x00", "")) }

// exactKeys are the keys a typed name matches exactly: its normalised words, those words joined
// (`manga dex` names MangaDex) and its lower-cased text (a pkg as typed), each once and not empty.
func exactKeys(v string) []string {
	keys := []string{}
	n := extmatch.Normalize(v)
	for _, k := range []string{n, strings.ReplaceAll(n, " ", ""), strings.ToLower(v)} {
		if k != "" && len(k) <= search.MaxKey && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// Search is /ext's autocomplete (ADR 0010 §13): the listed packages of the
// configured repositories that pass in.Filter and whose words start with each typed word
// (names, source names, the pkg's last segment), or have the typed words joined, or whose pkg
// starts with the text; best first (rank, then name key), at most in.Limit.
func (s *Service) Search(ctx context.Context, q db.DBTX, in SearchQuery) ([]Found, error) {
	sc, err := s.scope(ctx, q)
	if err != nil || len(sc.urls) == 0 {
		return nil, err
	}
	v := typed(in.Text)
	words := search.Words(v)
	patterns := make([]string, len(words))
	for i, w := range words {
		patterns[i] = "% " + w + "%" // a normalised word holds no LIKE wildcard or escape
	}
	anyContent, contents, langs := in.Filter.filterArgs()
	prefix, joinedPrefix := strings.Join(words, " "), strings.Join(words, "")
	var joined, pkgPrefix *string
	if len(words) > 1 {
		j := "% " + joinedPrefix + "%"
		joined = &j
	}
	if v != "" {
		pp := db.EscapeLike(strings.ToLower(v)) + "%"
		pkgPrefix = &pp
	}
	// The longest word of 3 letters or more also goes alone, where the trigram index can take
	// it; shorter words have no trigram to look up, and the scan is faster than the index.
	longest, most := "%", 2
	for _, w := range words {
		if n := utf8.RuneCountInString(w); n > most {
			longest, most = "% "+w+"%", n
		}
	}
	rows, err := queries.New().SearchPackages(ctx, q, queries.SearchPackagesParams{
		GuildID: db.ID64(s.guild), Urls: sc.urls, Exact: exactKeys(v), Prefix: prefix,
		KeyPrefixes: []string{"%|" + prefix + "%", "%|" + joinedPrefix + "%"},
		Joined:      joined, PkgPrefix: pkgPrefix, Longest: longest, Patterns: patterns, AnyContent: anyContent,
		Contents: contents, Langs: langs, MaxRows: int32(min(in.Limit, 1000)), //nolint:gosec // bounded
	})
	if err != nil {
		return nil, fmt.Errorf("search packages: %w", err)
	}
	out := make([]Found, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = Found{
			ID: deref(r.ID), Repo: sc.repo(r.Url, r.RepoName), Rank: int(r.Rank),
			Package: Package{Pkg: r.Pkg, Name: r.Name, Version: r.Version, Code: r.Code, Langs: nilIfEmpty(r.Langs)},
		}
	}
	return out, nil
}

// Exact is /ext's free-text read: the packages of the configured repositories passing
// in.Filter with a key equal to the text, listed ones first by name key, then tombstones newest
// removed first, at most in.Limit; Matches counts the rows on the same side.
func (s *Service) Exact(ctx context.Context, q db.DBTX, in ExactQuery) ([]Found, error) {
	sc, err := s.scope(ctx, q)
	if err != nil || len(sc.urls) == 0 {
		return nil, err
	}
	keys := exactKeys(typed(in.Text))
	if len(keys) == 0 {
		return nil, nil
	}
	anyContent, contents, langs := in.Filter.filterArgs()
	rows, err := queries.New().ExactPackages(ctx, q, queries.ExactPackagesParams{
		GuildID: db.ID64(s.guild), Urls: sc.urls, Exact: keys, AnyContent: anyContent, Contents: contents,
		Langs: langs, MaxRows: int32(min(in.Limit, 1000)), //nolint:gosec // bounded
	})
	if err != nil {
		return nil, fmt.Errorf("find packages: %w", err)
	}
	out := make([]Found, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = Found{
			ID: deref(r.ID), Repo: sc.repo(r.Url, r.RepoName), Matches: int(r.Matches), RemovedAt: r.RemovedAt,
			Package: Package{Pkg: r.Pkg, Name: r.Name, Version: r.Version, Code: r.Code, Langs: nilIfEmpty(r.Langs)},
		}
	}
	return out, nil
}

// Close finds typos: the listed packages of the configured repositories passing in.Filter with a name that
// reads nearly as one of in.Texts, spaces aside, the closest first, at most in.Limit.
func (s *Service) Close(ctx context.Context, q db.DBTX, in CloseQuery) ([]Found, error) {
	sc, err := s.scope(ctx, q)
	if err != nil || len(sc.urls) == 0 {
		return nil, err
	}
	var texts []string
	for _, t := range in.Texts {
		if k := extmatch.Key(typed(t)); k != "" && len(k) <= search.MaxKey && !slices.Contains(texts, k) {
			texts = append(texts, k)
		}
	}
	if len(texts) == 0 {
		return nil, nil
	}
	anyContent, contents, langs := in.Filter.filterArgs()
	rows, err := queries.New().ClosePackages(ctx, q, queries.ClosePackagesParams{
		GuildID: db.ID64(s.guild), Urls: sc.urls, Texts: texts, Least: closeEnough, AnyContent: anyContent, Contents: contents,
		Langs: langs, MaxRows: int32(min(in.Limit, 1000)), //nolint:gosec // bounded
	})
	if err != nil {
		return nil, fmt.Errorf("find packages of a close name: %w", err)
	}
	out := make([]Found, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = Found{
			ID: deref(r.ID), Repo: sc.repo(r.Url, r.RepoName),
			Package: Package{Pkg: r.Pkg, Name: r.Name, Version: r.Version, Code: r.Code, Langs: nilIfEmpty(r.Langs)},
		}
	}
	return out, nil
}

// Row is the package id of the configured repositories, listed or not, whole; false when no
// such row exists or f hides it.
func (s *Service) Row(ctx context.Context, q db.DBTX, id int64, f Filter) (Found, bool, error) {
	sc, err := s.scope(ctx, q)
	if err != nil || len(sc.urls) == 0 {
		return Found{}, false, err
	}
	r, err := queries.New().GetPackage(ctx, q, queries.GetPackageParams{GuildID: db.ID64(s.guild), ID: &id, Urls: sc.urls})
	if errors.Is(err, pgx.ErrNoRows) {
		return Found{}, false, nil
	}
	if err != nil {
		return Found{}, false, fmt.Errorf("get package %d: %w", id, err)
	}
	var src []storedSource
	if err := json.Unmarshal(r.Sources, &src); err != nil {
		return Found{}, false, fmt.Errorf("package %d: decode sources: %w", id, err)
	}
	p := Package{
		Pkg: r.Pkg, Name: r.Name, Code: r.Code, Version: r.Version, Langs: nilIfEmpty(r.Langs), Content: Content(r.Content),
		APK: r.Apk, Icon: deref(r.Icon), Lib: deref(r.Lib), Sources: make([]Source, len(src)),
	}
	for i, s := range src {
		p.Sources[i] = Source(s)
	}
	if !f.Pass(&p) {
		return Found{}, false, nil
	}
	return Found{
		ID: id, Repo: sc.repo(r.Url, r.RepoName), Package: p, RemovedAt: r.RemovedAt, VersionAt: r.VersionAt,
	}, true, nil
}

// Changes are the change log's rows after id, oldest first, at most limit, and the highest ID
// the retention purge has deleted: rows after id were purged unread when purged > after (a
// consumer that was away longer than the retention), and every ID up to purged is gone. The rows
// are read before purged, so a purge between the two reads shows in purged.
func (s *Service) Changes(ctx context.Context, q db.DBTX, after int64, limit int) (cs []ChangeSet, purged int64, err error) {
	rows, err := queries.New().ListChanges(ctx, q, queries.ListChangesParams{
		GuildID: db.ID64(s.guild), After: after, MaxRows: int32(min(max(limit, 1), 1000)),
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list changes: %w", err)
	}
	purged, err = queries.New().PurgedThrough(ctx, q, db.ID64(s.guild))
	if err != nil {
		return nil, 0, fmt.Errorf("read change log state: %w", err)
	}
	cs = make([]ChangeSet, len(rows))
	for i := range rows {
		c, err := DecodeChanges(rows[i].Diff)
		if err != nil {
			return nil, 0, fmt.Errorf("change %d: %w", rows[i].ID, err)
		}
		c.ID, c.URL, c.At, c.Since = rows[i].ID, rows[i].Url, rows[i].CreatedAt, deref(rows[i].Since)
		cs[i] = c
	}
	return cs, purged, nil
}

// Head is the change log's head on q: the highest change ID it has held, purged ones included; 0
// before any change. A consumer that sets its cursor here skips every change so far (ADR 0020 §4:
// extannounce's Resume).
func (s *Service) Head(ctx context.Context, q db.DBTX) (int64, error) {
	id, err := queries.New().ChangesHead(ctx, q, db.ID64(s.guild))
	if err != nil {
		return 0, fmt.Errorf("read change log head: %w", err)
	}
	return id, nil
}

// HeadAt is Head as it was at t: a consumer that reads after it gets every set logged since t, one
// it learns of later included (ADR 0027 §1).
func (s *Service) HeadAt(ctx context.Context, q db.DBTX, t time.Time) (int64, error) {
	id, err := queries.New().ChangesHeadAt(ctx, q, queries.ChangesHeadAtParams{GuildID: db.ID64(s.guild), At: t})
	if err != nil {
		return 0, fmt.Errorf("read change log head at %s: %w", t.UTC().Format(time.RFC3339), err)
	}
	return id, nil
}

// Listing is a repository listing a package.
type Listing struct {
	URL     string // normalised
	Name    string // as ShownName gives it
	Lang    string // as ShownLang gives it
	Code    int64
	Version string
	// At is when the version was first listed, on the database's clock, and Since when the index was
	// last known to be current before that: it came out between the two, as a ChangeSet's changes did.
	// Zero when unknown: At for a version listed since the seed, or below one listed before.
	At, Since time.Time
	// Added is since when the package itself is known to be listed, on the same clock; never zero.
	Added time.Time
}

// Listed is which repositories list each of pkgs, by package; one nobody lists is missing.
func (s *Service) Listed(ctx context.Context, q db.DBTX, pkgs []string) (map[string][]Listing, error) {
	out := make(map[string][]Listing, len(pkgs))
	if len(pkgs) == 0 {
		return out, nil
	}
	rows, err := queries.New().Listed(ctx, q, queries.ListedParams{GuildID: db.ID64(s.guild), Pkgs: pkgs})
	if err != nil {
		return nil, fmt.Errorf("read listed packages: %w", err)
	}
	for i := range rows {
		r := &rows[i]
		l := Listing{
			URL: r.Url, Name: ShownName(&Package{Pkg: r.Pkg, Name: r.Name}), Lang: ShownLang(r.Langs),
			Code: r.Code, Version: r.Version, Added: r.FirstAt,
		}
		if r.Code == r.TopCode && r.TopAt != nil {
			l.At, l.Since = *r.TopAt, deref(r.TopSince)
		}
		out[r.Pkg] = append(out[r.Pkg], l)
	}
	return out, nil
}

// Interval is how often a repository is polled; 0 while the group is invalid.
func (s *Service) Interval() time.Duration {
	cur, _ := s.current()
	return cur.Interval
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}
