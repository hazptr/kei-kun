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

// CountRecent returns how many of the member's cases in the guild came from source (one of the
// Source constants) and end within window before now: a case ends when it expires, or when it was
// opened if it doesn't expire. Now is the database's now(), the start of q's transaction (of the
// statement, outside one): the clock a case's opening time is written with. An expiry written from
// another clock shifts that case's window by the skew. Every case counts, undone or not. A window
// under a microsecond is an error, as is an unknown source (ErrUnknownSource).
func (s *Service) CountRecent(ctx context.Context, q db.DBTX, guildID, targetID snowflake.ID, source string,
	window time.Duration,
) (int, error) {
	if window < time.Microsecond {
		return 0, fmt.Errorf("count recent cases of %d: window %v under a microsecond", targetID, window)
	}
	if err := checkSource(source); err != nil {
		return 0, fmt.Errorf("count recent cases of %d: %w", targetID, err)
	}
	n, err := queries.New().CountRecentCases(ctx, q, queries.CountRecentCasesParams{
		GuildID: db.ID64(guildID), TargetID: db.ID64(targetID), Source: source, WindowMicros: window.Microseconds(),
	})
	if err != nil {
		return 0, fmt.Errorf("count recent %s cases of %d: %w", source, targetID, err)
	}
	return int(n), nil
}

// LastWithin returns when the newest of the member's cases of action in the guild was opened, from any
// source, if that is within window before now: CountRecent's clock. False if there is none.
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
