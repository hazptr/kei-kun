package levels

import (
	"context"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/levels/internal/queries"
)

// This week's XP (ADR 0015 §18): a member's row carries the week they last earned in and its XP, so
// nothing resets when a week begins; a row of an earlier week is out of date and reads as none.

// week is a week by its Monday, in days since 1970-01-01, in UTC; 0 is none.
type week int32

const daySeconds = 24 * 60 * 60

// weekOf is the week t, after 1970-01-04, is in.
func weekOf(t time.Time) week {
	days := t.Unix() / daySeconds
	return week(days - (days+3)%7) //nolint:gosec // 1970-01-01 was a Thursday; days fit for millions of years
}

// date is w's Monday, as stored.
func (w week) date() time.Time { return time.Unix(int64(w)*daySeconds, 0).UTC() }

func (p pgBoard) readWeek(ctx context.Context, w week, fn func(r pageReader) error) error {
	err := db.Read(ctx, p.pool, func(q db.DBTX) error {
		return fn(pgWeekTx{q: q, guild: db.ID64(p.guild), week: w.date()})
	})
	if err != nil {
		return fmt.Errorf("read weekly leaderboard: %w", err)
	}
	return nil
}

// pgWeekTx is pageReader over the XP of one week, in one read.
type pgWeekTx struct {
	q     db.DBTX
	guild int64
	week  time.Time
}

// weekRows converts any of the generated row types, all {UserID, WeekXp, Xp}.
func weekRows[R ~struct {
	UserID int64
	WeekXp int64
	Xp     int64
}](in []R, err error,
) ([]lbRow, error) {
	if err != nil {
		return nil, err
	}
	out := make([]lbRow, len(in))
	for i, r := range in {
		s := struct {
			UserID int64
			WeekXp int64
			Xp     int64
		}(r)
		out[i] = lbRow{user: db.FromDB(s.UserID), xp: s.WeekXp, total: s.Xp}
	}
	return out, nil
}

func (t pgWeekTx) top(ctx context.Context, n int) ([]lbRow, error) {
	return weekRows(queries.New().WeekTop(ctx, t.q, queries.WeekTopParams{
		GuildID: t.guild, Week: t.week, N: int32(n), //nolint:gosec // a page
	}))
}

func (t pgWeekTx) after(ctx context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error) {
	return weekRows(queries.New().WeekAfter(ctx, t.q, queries.WeekAfterParams{
		GuildID: t.guild, Week: t.week, WeekXp: xp, UserID: db.ID64(user), N: int32(n), //nolint:gosec // a page
	}))
}

func (t pgWeekTx) before(ctx context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error) {
	return weekRows(queries.New().WeekBefore(ctx, t.q, queries.WeekBeforeParams{
		GuildID: t.guild, Week: t.week, WeekXp: xp, UserID: db.ID64(user), N: int32(n), //nolint:gosec // a page
	}))
}

func (t pgWeekTx) bottom(ctx context.Context, n int) ([]lbRow, error) {
	return weekRows(queries.New().WeekBottom(ctx, t.q, queries.WeekBottomParams{
		GuildID: t.guild, Week: t.week, N: int32(n), //nolint:gosec // a page
	}))
}

func (t pgWeekTx) position(ctx context.Context, xp int64, user snowflake.ID) (above, tiedBefore int64, err error) {
	r, err := queries.New().WeekPosition(ctx, t.q, queries.WeekPositionParams{
		GuildID: t.guild, Week: t.week, WeekXp: xp, UserID: db.ID64(user),
	})
	if err != nil {
		return 0, 0, err //nolint:wrapcheck // wrapped by readWeek
	}
	return r.Above, r.TiedBefore, nil
}
