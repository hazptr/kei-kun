package levels

import (
	"context"
	"fmt"
	"slices"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
)

// resyncPage is how many members one statement of Resync queues.
const resyncPage = 1000

// Resync queues a full role sync (ADR 0015 §7) for every member of guild in the server whose stored
// XP reaches the lowest rewarded level, in pages of resyncPage by user, and returns how many it
// queued; with member set, for that member alone, whatever their XP. A sync already queued is
// merged into. The running bot's rolesync takes them within 30 s; a member whose roles are already
// right costs no Discord call. Each page is its own statement: an error leaves the pages before it
// queued. A resync of every member is noted on the import it began after (LastImport.Synced).
func Resync(ctx context.Context, pool *pgxpool.Pool, guild, member snowflake.ID) (int64, error) {
	q := queries.New()
	if member != 0 {
		if err := q.ResyncMember(ctx, pool, queries.ResyncMemberParams{GuildID: db.ID64(guild), UserID: db.ID64(member)}); err != nil {
			return 0, fmt.Errorf("queue sync of %d: %w", member, err)
		}
		return 1, nil
	}
	// Read before the first page: an import written meanwhile isn't covered.
	last, err := pgImport{pool: pool, guild: guild}.last(ctx)
	if err != nil {
		return 0, err
	}
	n, err := resyncPages(ctx, pool, guild, func(ids []int64) error {
		_, qerr := q.QueueFullSyncs(ctx, pool, queries.QueueFullSyncsParams{GuildID: db.ID64(guild), UserIds: ids})
		return qerr //nolint:wrapcheck // resyncPages wraps it
	})
	if err != nil {
		return n, err
	}
	if last == nil {
		return n, nil
	}
	if err := q.SyncedImport(ctx, pool, queries.SyncedImportParams{GuildID: db.ID64(guild), ImportedAt: last.At}); err != nil {
		return n, fmt.Errorf("note resync on the last import: %w", err)
	}
	return n, nil
}

// ResyncCount is how many members Resync would queue now: for the whole server the same pages,
// counted; with member set, that member alone, as Resync queues them whatever their XP.
func ResyncCount(ctx context.Context, pool *pgxpool.Pool, guild, member snowflake.ID) (int64, error) {
	if member != 0 {
		return 1, nil
	}
	return resyncPages(ctx, pool, guild, func([]int64) error { return nil })
}

// resyncPages hands each page of a resync's members (ResyncCandidates) to page, in user order, and
// returns how many members it handed.
func resyncPages(ctx context.Context, pool *pgxpool.Pool, guild snowflake.ID, page func(ids []int64) error) (int64, error) {
	q := queries.New()
	var n, after int64
	for {
		ids, err := q.ResyncCandidates(ctx, pool, queries.ResyncCandidatesParams{GuildID: db.ID64(guild), After: after, PageSize: resyncPage})
		if err == nil && len(ids) > 0 {
			err = page(ids)
		}
		if err != nil {
			return n, fmt.Errorf("resync after %d members: %w", n, err)
		}
		n += int64(len(ids))
		if len(ids) < resyncPage {
			return n, nil
		}
		after = slices.Max(ids)
	}
}
