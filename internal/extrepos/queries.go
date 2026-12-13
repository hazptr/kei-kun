package extrepos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extrepos/internal/queries"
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
	CheckedAt  *time.Time // last fetch that reached the server
	ChangedAt  *time.Time // last body applied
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
			State: feedState(r.State), SeededAt: r.SeededAt, CheckedAt: r.CheckedAt, ChangedAt: r.ChangedAt,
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
		BodyHash: f.BodyHash, State: string(f.State), SeededAt: f.SeededAt, CheckedAt: f.CheckedAt,
		ChangedAt: f.ChangedAt, NextAt: f.NextAt, Failures: int32(min(f.Failures, 1<<30)), //nolint:gosec // bounded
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

// storedSource is a source as extrepo_packages.sources holds it.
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
		out[i] = Stored{Package: p, Removed: r.Removed}
	}
	return out, nil
}

// storedRow is a package as StorePackages reads it from its JSON array.
type storedRow struct {
	Pkg       string         `json:"pkg"`
	Name      string         `json:"name"`
	Code      int64          `json:"code"`
	Version   string         `json:"version"`
	Langs     []string       `json:"langs"`
	Content   Content        `json:"content"`
	APK       string         `json:"apk"`
	Icon      *string        `json:"icon"`
	Lib       *string        `json:"lib"`
	Sources   []storedSource `json:"sources"`
	SourceIDs []int64        `json:"source_ids"`
	searchCols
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
			Sources: make([]storedSource, len(p.Sources)), SourceIDs: make([]int64, len(p.Sources)),
		}
		if r.Langs == nil {
			r.Langs = []string{}
		}
		names := make([]string, len(p.Sources))
		for j, s := range p.Sources {
			r.Sources[j], r.SourceIDs[j], names[j] = storedSource(s), s.ID, s.Name
		}
		r.searchCols = newSearchCols(p.Name, p.Pkg, names)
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

func insertPost(ctx context.Context, q queries.DBTX, guild snowflake.ID, url string, changes []Change, now time.Time) error {
	raw, err := encodeDiff(changes)
	if err != nil {
		return err
	}
	if err := queries.New().InsertPost(ctx, q, queries.InsertPostParams{GuildID: db.ID64(guild), Url: url, Diff: raw, At: now}); err != nil {
		return fmt.Errorf("insert post: %w", err)
	}
	return nil
}

// maxDiff bounds an outbox row's encoded changes: twice the attachment (maxAttachment), as a
// stored change is about its rendered line in JSON and filters drop some at send.
const maxDiff = 2 * maxAttachment

// storedDiff is extrepo_posts.diff: a publish's changes with every field a post shows, so the
// post renders from the row alone, filters applied when it is sent. Changes past maxDiff are
// counted by kind in Omitted, unfiltered.
type storedDiff struct {
	Changes []storedChange     `json:"changes"`
	Omitted map[ChangeKind]int `json:"omitted,omitempty"`
}

// postDiff is an outbox row's diff as read back.
type postDiff struct {
	Changes []Change
	Omitted map[ChangeKind]int
}

type storedChange struct {
	Kind      ChangeKind     `json:"kind"`
	Old       *storedPackage `json:"old,omitempty"`
	New       *storedPackage `json:"new,omitempty"`
	Downgrade bool           `json:"downgrade,omitempty"`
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

// encodeDiff encodes changes in order while they fit maxDiff; the rest are counted in Omitted.
func encodeDiff(changes []Change) ([]byte, error) {
	d := storedDiff{Changes: make([]storedChange, 0, len(changes))}
	size := 0
	for i := range changes {
		c := &changes[i]
		sc := storedChange{Kind: c.Kind, Old: toStoredPackage(&c.Old), New: toStoredPackage(&c.New), Downgrade: c.Downgrade}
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
		d.Omitted[c.Kind]++
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("encode diff: %w", err)
	}
	return raw, nil
}

// decodeDiff reads an outbox row's diff back.
func decodeDiff(raw []byte) (postDiff, error) {
	var d storedDiff
	if err := json.Unmarshal(raw, &d); err != nil {
		return postDiff{}, fmt.Errorf("decode diff: %w", err)
	}
	out := postDiff{Changes: make([]Change, len(d.Changes)), Omitted: d.Omitted}
	for i := range d.Changes {
		c := &d.Changes[i]
		out.Changes[i] = Change{Kind: c.Kind, Old: c.Old.pkg(), New: c.New.pkg(), Downgrade: c.Downgrade}
	}
	return out, nil
}

// deleteSentPosts deletes the rows sent before cutoff.
func deleteSentPosts(ctx context.Context, q queries.DBTX, guild snowflake.ID, cutoff time.Time) (int64, error) {
	n, err := queries.New().DeleteSentPosts(ctx, q, queries.DeleteSentPostsParams{GuildID: db.ID64(guild), Cutoff: cutoff})
	if err != nil {
		return 0, fmt.Errorf("delete sent posts: %w", err)
	}
	return n, nil
}

// droppedPost is an unsent outbox row deleted for its age.
type droppedPost struct {
	URL     string
	Changes int
}

// dropUnsentPosts deletes the unsent rows created before cutoff.
func dropUnsentPosts(ctx context.Context, q queries.DBTX, guild snowflake.ID, cutoff time.Time) ([]droppedPost, error) {
	rows, err := queries.New().DropUnsentPosts(ctx, q, queries.DropUnsentPostsParams{GuildID: db.ID64(guild), Cutoff: cutoff})
	if err != nil {
		return nil, fmt.Errorf("drop unsent posts: %w", err)
	}
	out := make([]droppedPost, len(rows))
	for i, r := range rows {
		out[i] = droppedPost{URL: r.Url, Changes: int(r.Changes)}
	}
	return out, nil
}

// head is a repository's oldest unsent outbox row and its number of unsent rows.
type head struct {
	ID        int64
	URL       string
	NextAt    time.Time
	Attempts  int
	LastError string
	// WaitChannel is the channel the last failed attempt went to; 0 before any.
	WaitChannel snowflake.ID
	Pending     int
}

// unsentHeads is each repository's oldest unsent row.
func unsentHeads(ctx context.Context, q queries.DBTX, guild snowflake.ID) ([]head, error) {
	rows, err := queries.New().UnsentHeads(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("list unsent posts: %w", err)
	}
	out := make([]head, len(rows))
	for i, r := range rows {
		out[i] = head{
			ID: r.ID, URL: r.Url, NextAt: r.NextAt, Attempts: int(r.Attempts), LastError: r.LastError, Pending: int(r.Pending),
		}
		if r.WaitChannel != nil {
			out[i].WaitChannel = db.FromDB(*r.WaitChannel)
		}
	}
	return out, nil
}

// readPost reads an outbox row's raw diff; false when the row is gone.
func readPost(ctx context.Context, q queries.DBTX, guild snowflake.ID, id int64) ([]byte, bool, error) {
	raw, err := queries.New().PostDiff(ctx, q, queries.PostDiffParams{GuildID: db.ID64(guild), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read post %d: %w", id, err)
	}
	return raw, true, nil
}

// markSent records a row's message, unless it is already marked sent.
func markSent(ctx context.Context, q queries.DBTX, guild snowflake.ID, id int64, at time.Time, msg snowflake.ID) error {
	err := queries.New().MarkPostSent(ctx, q, queries.MarkPostSentParams{
		GuildID: db.ID64(guild), ID: id, At: at, MessageID: db.ID64(msg),
	})
	if err != nil {
		return fmt.Errorf("mark post %d sent: %w", id, err)
	}
	return nil
}

// delayPost records a failed attempt: the row's attempts, the reason, the next try and the
// channel it went to.
func delayPost(ctx context.Context, q queries.DBTX, guild snowflake.ID, id int64, attempts int, reason string,
	next time.Time, channel snowflake.ID,
) error {
	ch := db.ID64(channel)
	err := queries.New().DelayPost(ctx, q, queries.DelayPostParams{
		GuildID: db.ID64(guild), ID: id, Attempts: int32(min(attempts, 1<<30)), LastError: reason, NextAt: next, //nolint:gosec // bounded
		WaitChannel: &ch,
	})
	if err != nil {
		return fmt.Errorf("delay post %d: %w", id, err)
	}
	return nil
}

// deletePost deletes a row unsent.
func deletePost(ctx context.Context, q queries.DBTX, guild snowflake.ID, id int64) error {
	if err := queries.New().DeletePost(ctx, q, queries.DeletePostParams{GuildID: db.ID64(guild), ID: id}); err != nil {
		return fmt.Errorf("delete post %d: %w", id, err)
	}
	return nil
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
