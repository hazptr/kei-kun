package filing

import (
	"context"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/filing/internal/queries"
)

// Which filed issues were fixed: closed by a merged pull request or a commit. The github module, which has
// the index and the token, looks them up; the numbers are read here, whatever its mode.

// Closing is a filed issue closed as completed, as the index has it.
type Closing struct {
	Number int64 // the filing's
	Issue  int
	Closed time.Time
}

// RepoClosings are closings of one repository.
type RepoClosings struct {
	ID       int64
	Name     string // as GitHub has it
	Closings []Closing
}

// CountFixed is how many of the issues member filed were fixed.
func CountFixed(ctx context.Context, q db.DBTX, guild, member snowflake.ID) (int, error) {
	n, err := queries.New().CountFixed(ctx, q, queries.CountFixedParams{GuildID: db.ID64(guild), UserID: db.ID64(member)})
	if err != nil {
		return 0, fmt.Errorf("count a member's fixed issues: %w", err)
	}
	return int(n), nil
}

// ForgetReopened takes back what is stored of the filed issues that aren't closed as completed any more.
func ForgetReopened(ctx context.Context, q db.DBTX, guild snowflake.ID) error {
	if err := queries.New().ForgetReopened(ctx, q, db.ID64(guild)); err != nil {
		return fmt.Errorf("forget reopened issues: %w", err)
	}
	return nil
}

// Skips are what UnaskedClosings leaves for later.
type Skips struct {
	After   int64   // the repository asked about last: the next one's turn is first
	Repos   []int64 // repositories, by ID
	Numbers []int64 // filings
}

// UnaskedClosings are at most limit closings GitHub wasn't asked about yet, of one repository; none when no
// repository but those skipped has any.
func UnaskedClosings(ctx context.Context, q db.DBTX, guild snowflake.ID, skip Skips, limit int32) (RepoClosings, error) {
	rows, err := queries.New().UnaskedClosings(ctx, q, queries.UnaskedClosingsParams{
		GuildID: db.ID64(guild), AfterRepo: skip.After, MaxRows: limit,
		SkipRepos: append([]int64{}, skip.Repos...), SkipNumbers: append([]int64{}, skip.Numbers...), // NULL would skip all
	})
	if err != nil {
		return RepoClosings{}, fmt.Errorf("list closed filings: %w", err)
	}
	var out RepoClosings
	for i := range rows {
		r := &rows[i]
		if i == 0 {
			out.ID, out.Name = r.RepoID, r.Repo
		}
		if r.RepoID != out.ID {
			break
		}
		out.Closings = append(out.Closings, Closing{Number: r.Number, Issue: int(r.Issue), Closed: r.ClosedAt})
	}
	return out, nil
}

// SetClosings stores that GitHub was asked about closings, and which issues were fixed: fixed[i] is of
// closings[i].
func SetClosings(ctx context.Context, q db.DBTX, guild snowflake.ID, closings []Closing, fixed []bool) error {
	numbers, times := make([]int64, len(closings)), make([]time.Time, len(closings))
	for i := range closings {
		numbers[i], times[i] = closings[i].Number, closings[i].Closed
	}
	if err := queries.New().SetClosings(ctx, q, queries.SetClosingsParams{
		GuildID: db.ID64(guild), Numbers: numbers, Closings: times, Fixed: fixed,
	}); err != nil {
		return fmt.Errorf("store fixed issues: %w", err)
	}
	return nil
}
