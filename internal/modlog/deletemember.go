package modlog

import (
	"context"
	"errors"
	"fmt"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/modlog/internal/queries"
)

// Files are the copied files whose rows DeleteMember deleted.
type Files []fileHash

// DeleteMember deletes member's messages, their files' rows and their history (ADR 0013, amendment
// delete-member-data); without moderation their kicks and bans stay, without their names. The cache goes
// before the log and the log before the copies, as a deleted message moves through them. The files are
// for DropFiles once q's transaction has committed.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID, moderation bool) (Files, error) {
	qs, id := queries.New(), db.ID64(member)
	if err := qs.DeleteMemberEvents(ctx, q, queries.DeleteMemberEventsParams{UserID: id, Moderation: moderation}); err != nil {
		return nil, fmt.Errorf("delete a member's history: %w", err)
	}
	if err := qs.BlankMemberEvents(ctx, q, id); err != nil {
		return nil, fmt.Errorf("take a member's names out of their kicks and bans: %w", err)
	}
	if err := qs.DeleteMemberCached(ctx, q, id); err != nil {
		return nil, fmt.Errorf("delete a member's cached messages: %w", err)
	}
	if err := qs.DeleteMemberLogged(ctx, q, id); err != nil {
		return nil, fmt.Errorf("delete a member's logged messages: %w", err)
	}
	sums, err := qs.DeleteMemberCopies(ctx, q, id)
	if err != nil {
		return nil, fmt.Errorf("delete a member's attachment copies: %w", err)
	}
	var files Files
	for _, sum := range sums {
		if len(sum) == len(fileHash{}) {
			files = append(files, fileHash(sum))
		}
	}
	return files, nil
}

// DropFiles deletes those of files no other copy names. It fails at once while the directory isn't ready:
// the start's sweep deletes the files then.
func (s *Module) DropFiles(ctx context.Context, files Files) error {
	if len(files) == 0 {
		return nil
	}
	store, err := s.copies.state()
	if err != nil {
		return fmt.Errorf("delete attachment files: %w", err)
	}
	if store == nil {
		return errors.New("delete attachment files: directory not set or not ready")
	}
	return store.dropAll(ctx, files)
}

// DropFilesIn is DropFiles in dir, while Logging doesn't run.
func DropFilesIn(ctx context.Context, dir string, q db.DBTX, files Files) error {
	if len(files) == 0 {
		return nil
	}
	store, err := OpenAttachmentStore(dir, q)
	if err != nil {
		return fmt.Errorf("delete attachment files: %w", err)
	}
	return errors.Join(store.dropAll(ctx, files), store.Close())
}

func (s *AttachmentStore) dropAll(ctx context.Context, files Files) error {
	errs := make([]error, len(files))
	for i, sum := range files {
		errs[i] = s.drop(ctx, sum, nil)
	}
	return errors.Join(errs...)
}
