package extindex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extindex/internal/queries"
	"github.com/hazptr/kei-kun/internal/extindex/internal/search"
)

// feedState is a repository's stored state: whether its last body was a valid index.
type feedState string

const (
	stateOK      feedState = "ok"
	stateInvalid feedState = "invalid"
)

// feed is a repository's row (ADR 0010 §6).
type feed struct {
	URL        string // normalised
	Validators Validators
	BodyHash   []byte // SHA-256 of the last body stored (applied, or invalid); nil before the first
	State      feedState
	SeededAt   *time.Time
	NextAt     *time.Time // nil: due now
	Failures   int
	LastError  string
	LastStatus int  // HTTP status of the last failure; 0 when it had none
	RetryAfter bool // the last failure's Retry-After set NextAt
	RepoName   string
	// DowngradeHash is the hash of a body held for one poll because its diff has a downgrade.
	DowngradeHash []byte
	Bad           storedBad
	// read is BodyHash as read; updateFeed writes only while the row still has it.
	read []byte
	// seed makes updateFeed set seeded_at to the database's clock (now()), unless it is set.
	seed bool
	// current makes updateFeed move current_at to the database's clock: the check found the
	// stored packages current, or made them so (ADR 0027 §1).
	current bool
}

// storedBad is bad_entries: the last applied index's bad entries by kind, and its entry count.
type storedBad struct {
	Entries   int `json:"entries"`
	Pkg       int `json:"pkg,omitempty"`
	Code      int `json:"code,omitempty"`
	Duplicate int `json:"duplicate,omitempty"`
	Content   int `json:"content,omitempty"`
	Source    int `json:"source,omitempty"`
	Sources   int `json:"sources,omitempty"`
}

func newStoredBad(idx *Index) storedBad {
	b := idx.Bad
	return storedBad{
		Entries: idx.Entries, Pkg: b.Pkg, Code: b.Code, Duplicate: b.Duplicate, Content: b.Content,
		Source: b.Source, Sources: b.Sources,
	}
}

// badEntries is how many entries were skipped, kept as stored or taken in doubt: the entry
// kinds, not the sources.
func (b storedBad) badEntries() int { return b.Pkg + b.Code + b.Duplicate + b.Content }

// any reports whether any kind was counted, sources included.
func (b storedBad) any() bool { return b.badEntries()+b.Source+b.Sources > 0 }

func listFeeds(ctx context.Context, q queries.DBTX, guild snowflake.ID) ([]feed, error) {
	rows, err := queries.New().ListFeeds(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("list feeds: %w", err)
	}
	out := make([]feed, len(rows))
	for i := range rows {
		r := &rows[i]
		f := feed{
			URL: r.Url, Validators: Validators{ETag: r.Etag, LastModified: r.LastModified}, BodyHash: r.BodyHash,
			State: feedState(r.State), SeededAt: r.SeededAt,
			NextAt: r.NextAt, Failures: int(r.Failures), LastError: r.LastError, RetryAfter: r.RetryAfter, RepoName: r.RepoName,
			DowngradeHash: r.DowngradeHash, read: r.BodyHash,
		}
		if r.LastStatus != nil {
			f.LastStatus = int(*r.LastStatus)
		}
		if err := json.Unmarshal(r.BadEntries, &f.Bad); err != nil {
			return nil, fmt.Errorf("feed %s: decode bad entries: %w", r.Url, err)
		}
		out[i] = f
	}
	return out, nil
}

// syncFeeds makes the stored repositories the given URLs: new ones are added, due at once; the
// rest are deleted with their packages and posts. It returns the deleted URLs.
func syncFeeds(ctx context.Context, q queries.DBTX, guild snowflake.ID, urls []string) ([]string, error) {
	if urls == nil {
		urls = []string{}
	}
	gone, err := queries.New().DeleteFeedsExcept(ctx, q, queries.DeleteFeedsExceptParams{GuildID: db.ID64(guild), Keep: urls})
	if err != nil {
		return nil, fmt.Errorf("delete removed feeds: %w", err)
	}
	if len(urls) > 0 {
		if err := queries.New().AddFeeds(ctx, q, queries.AddFeedsParams{GuildID: db.ID64(guild), Urls: urls}); err != nil {
			return nil, fmt.Errorf("add feeds: %w", err)
		}
	}
	return gone, nil
}

// errFeedMoved is updateFeed finding the feed's body_hash other than the one read (or the row
// gone): something else wrote it, so nothing is written over it.
var errFeedMoved = errors.New("feed changed since it was read")

// updateFeed writes f while its row still has the body_hash listFeeds read.
func updateFeed(ctx context.Context, q queries.DBTX, guild snowflake.ID, f *feed) error {
	bad, err := json.Marshal(f.Bad)
	if err != nil {
		return fmt.Errorf("encode bad entries: %w", err)
	}
	var status *int32
	if f.LastStatus != 0 {
		s := int32(f.LastStatus) //nolint:gosec // an HTTP status code, 100 to 999
		status = &s
	}
	n, err := queries.New().UpdateFeed(ctx, q, queries.UpdateFeedParams{
		GuildID: db.ID64(guild), Url: f.URL, Etag: f.Validators.ETag, LastModified: f.Validators.LastModified,
		BodyHash: f.BodyHash, State: string(f.State), Seed: f.seed, Current: f.current,
		NextAt: f.NextAt, Failures: int32(min(f.Failures, 1<<30)), //nolint:gosec // bounded
		LastError: f.LastError, LastStatus: status, RetryAfter: f.RetryAfter, RepoName: f.RepoName, DowngradeHash: f.DowngradeHash,
		BadEntries: bad, OldHash: f.read,
	})
	if err == nil && n == 0 {
		err = errFeedMoved
	}
	if err != nil {
		return fmt.Errorf("update feed %s: %w", f.URL, err)
	}
	return nil
}

// storedSource is a source as extindex_packages.sources holds it.
type storedSource struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Lang string `json:"lang,omitempty"`
	URL  string `json:"url,omitempty"`
}

func listPackages(ctx context.Context, q queries.DBTX, guild snowflake.ID, url string) ([]Stored, error) {
	rows, err := queries.New().ListPackages(ctx, q, queries.ListPackagesParams{GuildID: db.ID64(guild), Url: url})
	if err != nil {
		return nil, fmt.Errorf("list packages: %w", err)
	}
	out := make([]Stored, len(rows))
	for i := range rows {
		r := &rows[i]
		var src []storedSource
		if err := json.Unmarshal(r.Sources, &src); err != nil {
			return nil, fmt.Errorf("package %s: decode sources: %w", r.Pkg, err)
		}
		p := Package{
			Pkg: r.Pkg, Name: r.Name, Code: r.Code, Version: r.Version, Langs: r.Langs, Content: Content(r.Content),
			APK: r.Apk, Icon: deref(r.Icon), Lib: deref(r.Lib),
		}
		if len(p.Langs) == 0 {
			p.Langs = nil // as Parse leaves a package without languages
		}
		for _, s := range src {
			p.Sources = append(p.Sources, Source(s))
		}
		out[i] = Stored{Package: p, Removed: r.Removed, Top: r.TopCode}
	}
	return out, nil
}

// storedRow is a package as StorePackages reads it from its JSON array.
type storedRow struct {
	Pkg     string         `json:"pkg"`
	Name    string         `json:"name"`
	Code    int64          `json:"code"`
	Version string         `json:"version"`
	Langs   []string       `json:"langs"`
	Content Content        `json:"content"`
	APK     string         `json:"apk"`
	Icon    *string        `json:"icon"`
	Lib     *string        `json:"lib"`
	Sources []storedSource `json:"sources"`
	search.Cols
}

// storePackages writes pkgs as listed at now, in one statement; versionAt is a new row's
// version_at (nil on the seed).
func storePackages(ctx context.Context, q queries.DBTX, guild snowflake.ID, url string, pkgs []Package,
	now time.Time, versionAt *time.Time,
) error {
	if len(pkgs) == 0 {
		return nil
	}
	rows := make([]storedRow, len(pkgs))
	for i := range pkgs {
		p := &pkgs[i]
		r := storedRow{
			Pkg: p.Pkg, Name: p.Name, Code: p.Code, Version: p.Version, Langs: p.Langs, Content: p.Content,
			APK: p.APK, Icon: orNil(p.Icon), Lib: orNil(p.Lib),
			Sources: make([]storedSource, len(p.Sources)),
		}
		if r.Langs == nil {
			r.Langs = []string{}
		}
		names := make([]string, len(p.Sources))
		for j, s := range p.Sources {
			r.Sources[j], names[j] = storedSource(s), s.Name
		}
		r.Cols = search.NewCols(p.Name, p.Pkg, names)
		rows[i] = r
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return fmt.Errorf("encode packages: %w", err)
	}
	err = queries.New().StorePackages(ctx, q, queries.StorePackagesParams{
		GuildID: db.ID64(guild), Url: url, At: now, VersionAt: versionAt, Packages: raw,
	})
	if err != nil {
		return fmt.Errorf("store packages: %w", err)
	}
	return nil
}

func markRemoved(ctx context.Context, q queries.DBTX, guild snowflake.ID, url string, pkgs []string, now time.Time) error {
	if len(pkgs) == 0 {
		return nil
	}
	err := queries.New().MarkRemoved(ctx, q, queries.MarkRemovedParams{GuildID: db.ID64(guild), Url: url, Pkgs: pkgs, At: now})
	if err != nil {
		return fmt.Errorf("mark packages removed: %w", err)
	}
	return nil
}

// countListed is each repository's number of listed packages.
func countListed(ctx context.Context, q queries.DBTX, guild snowflake.ID) (map[string]int, error) {
	rows, err := queries.New().CountListed(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("count packages: %w", err)
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Url] = int(r.Packages)
	}
	return out, nil
}

func purgeTombstones(ctx context.Context, q queries.DBTX, guild snowflake.ID, cutoff time.Time) (int64, error) {
	n, err := queries.New().PurgeTombstones(ctx, q, queries.PurgeTombstonesParams{GuildID: db.ID64(guild), Cutoff: cutoff})
	if err != nil {
		return 0, fmt.Errorf("purge tombstones: %w", err)
	}
	return n, nil
}

// insertChange writes a change log row in the index's transaction q; created_at is the
// database's clock, since the feed's current_at, so it runs before updateFeed. The poll job is its only caller (TestChangeLogSingleWriter), so the log's
// IDs commit in order (ADR 0017 §5).
func insertChange(ctx context.Context, q queries.DBTX, guild snowflake.ID, url string, d *Diff) error {
	raw, err := encodeDiff(d.Changes, d.Listed)
	if err != nil {
		return err
	}
	if err := queries.New().InsertChange(ctx, q, queries.InsertChangeParams{GuildID: db.ID64(guild), Url: url, Diff: raw}); err != nil {
		return fmt.Errorf("insert change: %w", err)
	}
	return nil
}

// purgeChanges deletes the change log rows older than ttl by the database's clock, recording
// the highest ID deleted.
func purgeChanges(ctx context.Context, q queries.DBTX, guild snowflake.ID, ttl time.Duration) error {
	if _, err := queries.New().PurgeChanges(ctx, q, queries.PurgeChangesParams{GuildID: db.ID64(guild), TtlSeconds: ttl.Seconds()}); err != nil {
		return fmt.Errorf("purge changes: %w", err)
	}
	return nil
}

// maxDiff bounds a change log row's encoded changes: 2 MiB, about twice a post's attachment, as
// a stored change is about its rendered line in JSON and filters drop some at send.
const maxDiff = 2 << 20

// storedDiff is a change set as stored, in extindex_changes.diff and in the announcements' outbox: its
// changes with every field a post shows, so a post renders from the row alone, filters applied when it is
// sent. Changes past maxDiff are counted by kind in Omitted, unfiltered; Listed is Diff.Listed.
// Rows live for weeks: the keys stay.
type storedDiff struct {
	Changes []storedChange     `json:"changes"`
	Omitted map[ChangeKind]int `json:"omitted,omitempty"`
	Listed  int                `json:"listed,omitempty"`
}

type storedChange struct {
	Kind      ChangeKind     `json:"kind"`
	Old       *storedPackage `json:"old,omitempty"`
	New       *storedPackage `json:"new,omitempty"`
	Downgrade bool           `json:"downgrade,omitempty"`
	Seen      bool           `json:"seen,omitempty"`
}

type storedPackage struct {
	Pkg     string   `json:"pkg"`
	Name    string   `json:"name"`
	Code    int64    `json:"code"`
	Version string   `json:"version"`
	Langs   []string `json:"langs,omitempty"`
	Content Content  `json:"content"`
	APK     string   `json:"apk,omitempty"`
}

func toStoredPackage(p *Package) *storedPackage {
	if p.Pkg == "" {
		return nil
	}
	return &storedPackage{
		Pkg: p.Pkg, Name: p.Name, Code: p.Code, Version: p.Version, Langs: p.Langs, Content: p.Content, APK: p.APK,
	}
}

func (s *storedPackage) pkg() Package {
	if s == nil {
		return Package{}
	}
	return Package{Pkg: s.Pkg, Name: s.Name, Code: s.Code, Version: s.Version, Langs: s.Langs, Content: s.Content, APK: s.APK}
}

func toStoredChange(c *Change) storedChange {
	return storedChange{Kind: c.Kind, Old: toStoredPackage(&c.Old), New: toStoredPackage(&c.New), Downgrade: c.Downgrade, Seen: c.Seen}
}

// Encode encodes c's changes, Omitted and Listed for a consumer that stores them (DecodeChanges).
func (c *ChangeSet) Encode() ([]byte, error) {
	d := storedDiff{Changes: make([]storedChange, len(c.Changes)), Omitted: c.Omitted, Listed: c.Listed}
	for i := range c.Changes {
		d.Changes[i] = toStoredChange(&c.Changes[i])
	}
	return d.encode()
}

func (d *storedDiff) encode() ([]byte, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("encode diff: %w", err)
	}
	return raw, nil
}

// encodeDiff encodes changes in order while they fit maxDiff; the rest are counted in Omitted.
func encodeDiff(changes []Change, listed int) ([]byte, error) {
	d := storedDiff{Changes: make([]storedChange, 0, len(changes)), Listed: listed}
	size := 0
	for i := range changes {
		sc := toStoredChange(&changes[i])
		raw, err := json.Marshal(sc)
		if err != nil {
			return nil, fmt.Errorf("encode diff: %w", err)
		}
		if d.Omitted == nil && size+len(raw)+1 <= maxDiff {
			size += len(raw) + 1
			d.Changes = append(d.Changes, sc)
			continue
		}
		if d.Omitted == nil {
			d.Omitted = map[ChangeKind]int{}
		}
		d.Omitted[sc.Kind]++
	}
	return d.encode()
}

// DecodeChanges reads a stored change set back: its Changes, Omitted and Listed.
func DecodeChanges(raw []byte) (ChangeSet, error) {
	var d storedDiff
	if err := json.Unmarshal(raw, &d); err != nil {
		return ChangeSet{}, fmt.Errorf("decode diff: %w", err)
	}
	out := ChangeSet{Changes: make([]Change, len(d.Changes)), Omitted: d.Omitted, Listed: d.Listed}
	for i := range d.Changes {
		c := &d.Changes[i]
		out.Changes[i] = Change{Kind: c.Kind, Old: c.Old.pkg(), New: c.New.pkg(), Downgrade: c.Downgrade, Seen: c.Seen}
	}
	return out, nil
}

// deref is *p, or T's zero value for nil.
func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func orNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
