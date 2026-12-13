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
// queued.
func Resync(ctx context.Context, pool *pgxpool.Pool, guild, member snowflake.ID) (int64, error) {
	q := queries.New()
	if member != 0 {
		if err := q.ResyncMember(ctx, pool, queries.ResyncMemberParams{GuildID: db.ID64(guild), UserID: db.ID64(member)}); err != nil {
			return 0, fmt.Errorf("queue sync of %d: %w", member, err)
		}
		return 1, nil
	}
	var n, after int64
	for {
		got, err := q.ResyncPage(ctx, pool, queries.ResyncPageParams{GuildID: db.ID64(guild), After: after, PageSize: resyncPage})
		if err != nil {
			return n, fmt.Errorf("queue syncs after %d members: %w", n, err)
		}
		n += int64(len(got))
		if len(got) < resyncPage {
			return n, nil
		}
		after = slices.Max(got)
	}
}
