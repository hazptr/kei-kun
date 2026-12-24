package modlog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/modlog/internal/queries"
)

// Files are the copied files whose rows DeleteMember deleted.
type Files []fileHash

// DeleteMember deletes member's messages, their files' rows and their history (ADR 0013, amendment
// delete-member-data). The cache goes before the log and the log before the copies, as a deleted
// message moves through them. The files are for DropFiles once q's transaction has committed.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) (Files, error) {
	qs, id := queries.New(), db.ID64(member)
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
	if err := qs.DeleteMemberEvents(ctx, q, id); err != nil {
		return nil, fmt.Errorf("delete a member's history: %w", err)
	}
	var files Files
	for _, sum := range sums {
		if len(sum) == len(fileHash{}) {
			files = append(files, fileHash(sum))
		}
	}
	return files, nil
}

// DropFiles deletes those of files no other copy names. One that can't be is tried again by the
// hourly purge.
func (s *Module) DropFiles(ctx context.Context, files Files) error {
	if len(files) == 0 {
		return nil
	}
	select {
	case <-s.copies.ready:
	case <-ctx.Done():
		return fmt.Errorf("wait for the attachment directory: %w", ctx.Err())
	}
	store, err := s.copies.state()
	if err != nil {
		return fmt.Errorf("delete attachment files: %w", err)
	}
	var errs []error
	for _, sum := range files {
		errs = append(errs, store.drop(ctx, sum, nil))
	}
	return errors.Join(errs...)
}

// SweepFiles is DropFiles while Logging doesn't run: it deletes every file in dir no copy names, those
// an earlier failure left among them. A running module's directory must not be swept under it.
func SweepFiles(ctx context.Context, dir string, q db.DBTX, files Files, log *slog.Logger) error {
	store, err := OpenAttachmentStore(dir, q)
	if err != nil && len(files) == 0 {
		return nil // no directory of copies
	}
	if err != nil {
		return fmt.Errorf("delete attachment files: %w", err)
	}
	res, err := store.sweep(ctx, log)
	if err == nil && res.stuck > 0 {
		err = fmt.Errorf("%d attachment files not deleted", res.stuck)
	}
	return errors.Join(err, store.Close())
}
