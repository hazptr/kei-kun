package extannounce

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/extannounce/internal/queries"
	"github.com/hazptr/kei-kun/internal/extindex"
)

// storedDiff is extannounce_posts.diff: a change set's changes with every field a post shows, so
// the post renders from the row alone, filters applied when it is sent; Omitted counts by kind
// the changes the change log left out past its cap, Listed is the change set's. A sent row whose
// message has no list is emptied to {}.
type storedDiff struct {
	Changes []storedChange              `json:"changes"`
	Omitted map[extindex.ChangeKind]int `json:"omitted,omitempty"`
	Listed  int                         `json:"listed,omitempty"`
}

type storedChange struct {
	Kind      extindex.ChangeKind `json:"kind"`
	Old       *storedPackage      `json:"old,omitempty"`
	New       *storedPackage      `json:"new,omitempty"`
	Downgrade bool                `json:"downgrade,omitempty"`
}

type storedPackage struct {
	Pkg     string           `json:"pkg"`
	Name    string           `json:"name"`
	Code    int64            `json:"code"`
	Version string           `json:"version"`
	Langs   []string         `json:"langs,omitempty"`
	Content extindex.Content `json:"content"`
	APK     string           `json:"apk,omitempty"`
}

func toStoredPackage(p *extindex.Package) *storedPackage {
	if p.Pkg == "" {
		return nil
	}
	return &storedPackage{
		Pkg: p.Pkg, Name: p.Name, Code: p.Code, Version: p.Version, Langs: p.Langs, Content: p.Content, APK: p.APK,
	}
}

func (s *storedPackage) pkg() extindex.Package {
	if s == nil {
		return extindex.Package{}
	}
	return extindex.Package{Pkg: s.Pkg, Name: s.Name, Code: s.Code, Version: s.Version, Langs: s.Langs, Content: s.Content, APK: s.APK}
}

// encodeDiff encodes a change set, already capped by the change log.
func encodeDiff(cs *extindex.ChangeSet) ([]byte, error) {
	d := storedDiff{Changes: make([]storedChange, len(cs.Changes)), Omitted: cs.Omitted, Listed: cs.Listed}
	for i := range cs.Changes {
		c := &cs.Changes[i]
		d.Changes[i] = storedChange{Kind: c.Kind, Old: toStoredPackage(&c.Old), New: toStoredPackage(&c.New), Downgrade: c.Downgrade}
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("encode diff: %w", err)
	}
	return raw, nil
}

// decodeDiff reads an outbox row's diff back.
func decodeDiff(raw []byte) (*publish, error) {
	var d storedDiff
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("decode diff: %w", err)
	}
	changes := make([]extindex.Change, len(d.Changes))
	for i := range d.Changes {
		c := &d.Changes[i]
		changes[i] = extindex.Change{Kind: c.Kind, Old: c.Old.pkg(), New: c.New.pkg(), Downgrade: c.Downgrade}
	}
	return newPublish(changes, d.Omitted, d.Listed), nil
}

// readCursor is the last change handed off; 0 before any.
func readCursor(ctx context.Context, q db.DBTX, guild snowflake.ID) (int64, error) {
	n, err := queries.New().Cursor(ctx, q, db.ID64(guild))
	if err != nil {
		return 0, fmt.Errorf("read cursor: %w", err)
	}
	return n, nil
}

func setCursor(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) error {
	if err := queries.New().SetCursor(ctx, q, queries.SetCursorParams{GuildID: db.ID64(guild), LastChange: id}); err != nil {
		return fmt.Errorf("set cursor: %w", err)
	}
	return nil
}

// insertPost writes an outbox row for c, created at the change's time, due at next.
func insertPost(ctx context.Context, q db.DBTX, guild snowflake.ID, c *extindex.ChangeSet, next time.Time) error {
	raw, err := encodeDiff(c)
	if err != nil {
		return err
	}
	err = queries.New().InsertPost(ctx, q, queries.InsertPostParams{
		GuildID: db.ID64(guild), ChangeID: c.ID, Url: c.URL, CreatedAt: c.At, Diff: raw, NextAt: next,
	})
	if err != nil {
		return fmt.Errorf("insert post: %w", err)
	}
	return nil
}

// deleteUnsentPosts deletes every unsent row.
func deleteUnsentPosts(ctx context.Context, q db.DBTX, guild snowflake.ID) (int64, error) {
	n, err := queries.New().DeleteUnsent(ctx, q, db.ID64(guild))
	if err != nil {
		return 0, fmt.Errorf("delete unsent posts: %w", err)
	}
	return n, nil
}

// countUnsent counts the unsent rows.
func countUnsent(ctx context.Context, q db.DBTX, guild snowflake.ID) (int, error) {
	n, err := queries.New().CountUnsent(ctx, q, db.ID64(guild))
	if err != nil {
		return 0, fmt.Errorf("count unsent posts: %w", err)
	}
	return int(n), nil
}

// deleteSentPosts deletes the rows sent before cutoff.
func deleteSentPosts(ctx context.Context, q db.DBTX, guild snowflake.ID, cutoff time.Time) (int64, error) {
	n, err := queries.New().DeleteSentPosts(ctx, q, queries.DeleteSentPostsParams{GuildID: db.ID64(guild), Cutoff: cutoff})
	if err != nil {
		return 0, fmt.Errorf("delete sent posts: %w", err)
	}
	return n, nil
}

// capListedPosts deletes the sent rows that keep a diff past the newest n.
func capListedPosts(ctx context.Context, q db.DBTX, guild snowflake.ID, n int32) (int64, error) {
	deleted, err := queries.New().CapListedPosts(ctx, q, queries.CapListedPostsParams{GuildID: db.ID64(guild), Newest: n})
	if err != nil {
		return 0, fmt.Errorf("delete listed posts past the newest %d: %w", n, err)
	}
	return deleted, nil
}

// droppedPost is an unsent outbox row deleted for its age.
type droppedPost struct {
	URL     string
	Changes int
}

// dropUnsentPosts deletes the unsent rows older than ttl by the database's clock.
func dropUnsentPosts(ctx context.Context, q db.DBTX, guild snowflake.ID, ttl time.Duration) ([]droppedPost, error) {
	rows, err := queries.New().DropUnsentPosts(ctx, q, queries.DropUnsentPostsParams{GuildID: db.ID64(guild), TtlSeconds: ttl.Seconds()})
	if err != nil {
		return nil, fmt.Errorf("drop unsent posts: %w", err)
	}
	out := make([]droppedPost, len(rows))
	for i, r := range rows {
		out[i] = droppedPost{URL: r.Url, Changes: int(r.Changes)}
	}
	return out, nil
}

// deleteOlderUnsent deletes url's unsent rows created before seededAt: rows of an earlier feed of
// a re-added repository.
func deleteOlderUnsent(ctx context.Context, q db.DBTX, guild snowflake.ID, url string, seededAt time.Time) (int64, error) {
	n, err := queries.New().DeleteOlderUnsent(ctx, q, queries.DeleteOlderUnsentParams{GuildID: db.ID64(guild), Url: url, SeededAt: seededAt})
	if err != nil {
		return 0, fmt.Errorf("delete rows of %s before its seed: %w", url, err)
	}
	return n, nil
}

// deleteUnsentOf deletes url's unsent rows: a removed repository's.
func deleteUnsentOf(ctx context.Context, q db.DBTX, guild snowflake.ID, url string) (int64, error) {
	n, err := queries.New().DeleteUnsentOf(ctx, q, queries.DeleteUnsentOfParams{GuildID: db.ID64(guild), Url: url})
	if err != nil {
		return 0, fmt.Errorf("delete rows of %s: %w", url, err)
	}
	return n, nil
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
func unsentHeads(ctx context.Context, q db.DBTX, guild snowflake.ID) ([]head, error) {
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
func readPost(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) ([]byte, bool, error) {
	raw, err := queries.New().PostDiff(ctx, q, queries.PostDiffParams{GuildID: db.ID64(guild), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read post %d: %w", id, err)
	}
	return raw, true, nil
}

// readListed reads the URL and raw diff of the row a list shows; false when the row is gone.
func readListed(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) (url string, raw []byte, found bool, err error) {
	row, err := queries.New().ListedPost(ctx, q, queries.ListedPostParams{GuildID: db.ID64(guild), ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, fmt.Errorf("read post %d: %w", id, err)
	}
	return row.Url, row.Diff, true, nil
}

// markSent records a row's message, unless it is already marked sent; its diff stays when
// keepDiff (the message has the button that lists it), else it is emptied.
func markSent(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, at time.Time, msg snowflake.ID, keepDiff bool) error {
	err := queries.New().MarkPostSent(ctx, q, queries.MarkPostSentParams{
		GuildID: db.ID64(guild), ID: id, At: at, MessageID: db.ID64(msg), KeepDiff: keepDiff,
	})
	if err != nil {
		return fmt.Errorf("mark post %d sent: %w", id, err)
	}
	return nil
}

// delayPost records a failed attempt: the row's attempts, the reason, the next try and the
// channel it went to.
func delayPost(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64, attempts int, reason string,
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
func deletePost(ctx context.Context, q db.DBTX, guild snowflake.ID, id int64) error {
	if err := queries.New().DeletePost(ctx, q, queries.DeletePostParams{GuildID: db.ID64(guild), ID: id}); err != nil {
		return fmt.Errorf("delete post %d: %w", id, err)
	}
	return nil
}
