package modlog

import (
	"context"
	"fmt"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/modlog/internal/queries"
)

// DeleteMember deletes member's messages, their files and their history (ADR 0013, amendment
// delete-member-data) in q's transaction; without moderation their kicks and bans stay, without their
// names. The files go first, which takes seconds for many: from the cache's rows on, a delete event of the
// member's messages waits, and with it the others of a bulk delete. The cache goes before the log, as a
// deleted message moves through them. A file someone else posted too stays.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID, moderation bool) error {
	qs, id := queries.New(), db.ID64(member)
	if err := lockFiles(ctx, q); err != nil {
		return err
	}
	if err := qs.DeleteMemberCopies(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's attachment copies: %w", err)
	}
	if _, err := deleteUnnamedFiles(ctx, q, 0); err != nil {
		return err
	}
	if err := qs.DeleteMemberEvents(ctx, q, queries.DeleteMemberEventsParams{UserID: id, Moderation: moderation}); err != nil {
		return fmt.Errorf("delete a member's history: %w", err)
	}
	if err := qs.BlankMemberEvents(ctx, q, id); err != nil {
		return fmt.Errorf("take a member's names out of their kicks and bans: %w", err)
	}
	if err := qs.DeleteMemberCached(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's cached messages: %w", err)
	}
	if err := qs.DeleteMemberLogged(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's logged messages: %w", err)
	}
	return nil
}
