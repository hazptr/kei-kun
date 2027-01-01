package filing

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/github/filing/internal/queries"
	"github.com/hazptr/kei-kun/internal/github/issueform"
)

const (
	// maxAnswers bounds a draft's text, maxDrafts a server's drafts.
	maxAnswers = 60_000
	maxDrafts  = 5000
)

// draft is the issue a member is writing.
type draft struct {
	id    string
	repo  int64
	file  string
	title string // as typed, or as set in the preview
	// titleKept: the member set title in the preview, so nothing is added to it.
	titleKept bool
	kept      map[string]issueform.Kept
	number    int64 // 0 before the first preview
	mark      issueform.Mark
	passed    *string // the title whose duplicates the member went past
}

func newDraft(o *offer) *draft {
	return &draft{id: randomID(), repo: o.target.id, file: o.file, kept: map[string]issueform.Kept{}}
}

// randomID is an ID nobody can guess.
func randomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:]) // never fails
	return hex.EncodeToString(b[:])
}

// size is how many characters d holds.
func (d *draft) size() int {
	n := discordfmt.Units(d.title)
	for _, k := range d.kept {
		n += discordfmt.Units(k.Text)
	}
	return n
}

// repeat identifies d's text under title whatever its spaces and case, for the same issue sent again.
func (d *draft) repeat(title string) [32]byte {
	flat := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	kept := make(map[string]issueform.Kept, len(d.kept))
	for key, k := range d.kept {
		kept[key] = issueform.Kept{Text: flat(k.Text), Picked: k.Picked}
	}
	b, _ := json.Marshal([]any{d.repo, d.file, flat(title), kept}) // strings and numbers never fail
	return sha256.Sum256(b)
}

func draftRow(r *queries.DraftOfRow) (*draft, error) {
	d := &draft{id: r.ID, repo: r.RepoID, file: r.File, title: r.Title, titleKept: r.TitleKept, passed: r.Passed}
	if err := json.Unmarshal(r.Answers, &d.kept); err != nil {
		return nil, fmt.Errorf("read draft's answers: %w", err)
	}
	if r.Number != nil {
		d.number, d.mark = *r.Number, issueform.Mark(r.Mark)
	}
	return d, nil
}

// draftOf is user's draft; nil without one.
func (s *Service) draftOf(ctx context.Context, q db.DBTX, user snowflake.ID) (*draft, error) {
	r, err := queries.New().DraftOf(ctx, q, queries.DraftOfParams{
		GuildID: db.ID64(s.GuildID), UserID: db.ID64(user), Since: s.stamp().Add(-draftFor),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // none is an answer
	}
	if err != nil {
		return nil, fmt.Errorf("read draft: %w", err)
	}
	return draftRow(&r)
}

// lockDraft is user's own draft id, held until the transaction ends; nil when it is gone.
func (s *Service) lockDraft(ctx context.Context, q db.DBTX, user snowflake.ID, id string) (*draft, error) {
	r, err := queries.New().LockDraft(ctx, q, queries.LockDraftParams{
		GuildID: db.ID64(s.GuildID), UserID: db.ID64(user), ID: id, Since: s.stamp().Add(-draftFor),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // none is an answer
	}
	if err != nil {
		return nil, fmt.Errorf("lock draft: %w", err)
	}
	row := queries.DraftOfRow(r)
	return draftRow(&row)
}

// putDraft stores d as user's one draft; false when the server holds as many as it may.
func (s *Service) putDraft(ctx context.Context, q db.DBTX, user snowflake.ID, d *draft) (bool, error) {
	n, err := queries.New().CountDrafts(ctx, q, db.ID64(s.GuildID))
	if err != nil {
		return false, fmt.Errorf("count drafts: %w", err)
	}
	if n >= maxDrafts {
		if have, herr := s.draftOf(ctx, q, user); herr != nil || have == nil {
			return false, herr
		}
	}
	answers, err := json.Marshal(d.kept)
	if err != nil {
		return false, fmt.Errorf("encode draft: %w", err)
	}
	err = queries.New().PutDraft(ctx, q, queries.PutDraftParams{
		GuildID: db.ID64(s.GuildID), UserID: db.ID64(user), ID: d.id, RepoID: d.repo, File: d.file, Title: d.title, TitleKept: d.titleKept,
		Answers: answers, Passed: d.passed, UpdatedAt: s.stamp(),
	})
	if err != nil {
		return false, fmt.Errorf("store draft: %w", err)
	}
	return true, nil
}

// markDraft draws the number and the mark d's issue will have, unless it has them.
func (s *Service) markDraft(ctx context.Context, q db.DBTX, user snowflake.ID, d *draft) error {
	if d.number != 0 {
		return nil
	}
	_, _ = rand.Read(d.mark[:]) // never fails
	n, err := queries.New().MarkDraft(ctx, q, queries.MarkDraftParams{
		GuildID: db.ID64(s.GuildID), UserID: db.ID64(user), ID: d.id, Mark: d.mark[:],
	})
	if err != nil {
		return fmt.Errorf("number draft: %w", err)
	}
	d.number = n
	return nil
}

// passDraft notes that the member went past the duplicates of title, the one d is filed under.
func (s *Service) passDraft(ctx context.Context, q db.DBTX, user snowflake.ID, d *draft, title string) error {
	_, err := queries.New().PassDraft(ctx, q, queries.PassDraftParams{
		GuildID: db.ID64(s.GuildID), UserID: db.ID64(user), ID: d.id, Passed: &title, UpdatedAt: s.stamp(),
	})
	if err != nil {
		return fmt.Errorf("pass draft's duplicates: %w", err)
	}
	d.passed = &title
	return nil
}

func (s *Service) deleteDraft(ctx context.Context, q db.DBTX, user snowflake.ID, id string) error {
	if _, err := queries.New().DeleteDraft(ctx, q, queries.DeleteDraftParams{GuildID: db.ID64(s.GuildID), UserID: db.ID64(user), ID: id}); err != nil {
		return fmt.Errorf("delete draft: %w", err)
	}
	return nil
}

func purgeDrafts(ctx context.Context, q db.DBTX, guild snowflake.ID, before time.Time) error {
	if err := queries.New().PurgeDrafts(ctx, q, queries.PurgeDraftsParams{GuildID: db.ID64(guild), Before: before}); err != nil {
		return fmt.Errorf("purge drafts: %w", err)
	}
	return nil
}
