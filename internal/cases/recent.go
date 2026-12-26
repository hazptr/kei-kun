package cases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/cases/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
)

// LastWithin returns when the newest of the member's cases of action in the guild was opened, from any
// source, if that is within window before now, false if there is none. Now is the database's now(), the
// start of q's transaction (of the statement, outside one): the clock a case's opening time is written
// with.
func (s *Service) LastWithin(ctx context.Context, q db.DBTX, guildID, targetID snowflake.ID, action string,
	window time.Duration,
) (time.Time, bool, error) {
	at, err := queries.New().LastCaseWithin(ctx, q, queries.LastCaseWithinParams{
		GuildID: db.ID64(guildID), TargetID: db.ID64(targetID), Action: action, WindowMicros: window.Microseconds(),
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return time.Time{}, false, nil
	case err != nil:
		return time.Time{}, false, fmt.Errorf("last %s case of %d: %w", action, targetID, err)
	}
	return at, true, nil
}
