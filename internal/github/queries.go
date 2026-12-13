package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/internal/queries"
)

// repoState is a repository's state as the check and the issues list found it (ADR 0011 §5).
type repoState string

const (
	stateOK             repoState = "ok"
	statePrivate        repoState = "private"
	stateRenamed        repoState = "renamed"
	stateMoved          repoState = "moved"
	stateNotFound       repoState = "not_found"
	stateIssuesDisabled repoState = "issues_disabled"
)

// failing reports whether the state is one the check repeats hourly rather than daily. Only ok
// and renamed use the repository's rows.
func (s repoState) failing() bool { return s != stateOK && s != stateRenamed }

// repoRow is a repository's github_repos row.
type repoRow struct {
	Repo       string // lower-case owner/name, the settings' key
	RepoID     int64  // 0 before the first check
	FullName   string // as GitHub cases it; "" before the first check
	State      repoState
	StateSince *time.Time
	CheckedAt  *time.Time // nil: never checked, or a check asked for
	// Cursor is the backfill's next page; "" when the backfill isn't running.
	Cursor string
	Pages  int
	Capped bool
	// Restarted marks a backfill started over from page 1 after GitHub refused its cursor: a
	// second refusal ends it as capped. Cleared when a backfill ends.
	Restarted bool
	// Since is the incremental poll's since; nil until the backfill's first page.
	Since     *time.Time
	ETag      string
	NextAt    *time.Time // the failure backoff; nil when not failing
	Failures  int
	LastError string
}

// backfilling reports whether the backfill hasn't finished: not started, a cursor stored, or
// restarted and its first page not yet listed.
func (r *repoRow) backfilling() bool {
	return r.Since == nil || r.Cursor != "" || r.Restarted && r.Pages == 0
}

// resetSync forgets the index's progress: the next sync backfills from the start.
func (r *repoRow) resetSync() {
	r.Cursor, r.Pages, r.Capped, r.Restarted, r.Since, r.ETag = "", 0, false, false, nil, ""
}

func listRepos(ctx context.Context, q queries.DBTX, guild snowflake.ID) ([]repoRow, error) {
	rows, err := queries.New().ListRepos(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	out := make([]repoRow, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = repoRow{
			Repo: r.Repo, FullName: r.FullName, State: repoState(r.State), StateSince: r.StateSince,
			CheckedAt: r.CheckedAt, Pages: int(r.BackfillPages), Capped: r.BackfillCapped, Restarted: r.BackfillRestarted, Since: r.Since,
			ETag: r.Etag, NextAt: r.NextAt, Failures: int(r.Failures), LastError: r.LastError,
		}
		if r.RepoID != nil {
			out[i].RepoID = *r.RepoID
		}
		if r.BackfillCursor != nil {
			out[i].Cursor = *r.BackfillCursor
		}
	}
	return out, nil
}

// syncRepos makes the stored repositories the given ones: new ones are added, due at once; the
// rest are deleted with their items and hint rows. It returns the deleted repositories.
func syncRepos(ctx context.Context, q queries.DBTX, guild snowflake.ID, repos []string) ([]string, error) {
	if repos == nil {
		repos = []string{}
	}
	gone, err := queries.New().DeleteReposExcept(ctx, q, queries.DeleteReposExceptParams{GuildID: db.ID64(guild), Keep: repos})
	if err != nil {
		return nil, fmt.Errorf("delete removed repositories: %w", err)
	}
	if len(repos) > 0 {
		if err := queries.New().AddRepos(ctx, q, queries.AddReposParams{GuildID: db.ID64(guild), Repos: repos}); err != nil {
			return nil, fmt.Errorf("add repositories: %w", err)
		}
	}
	return gone, nil
}

func updateRepo(ctx context.Context, q queries.DBTX, guild snowflake.ID, r *repoRow) error {
	var id *int64
	if r.RepoID != 0 {
		id = &r.RepoID
	}
	var cursor *string
	if r.Cursor != "" {
		cursor = &r.Cursor
	}
	err := queries.New().UpdateRepo(ctx, q, queries.UpdateRepoParams{
		GuildID: db.ID64(guild), Repo: r.Repo, RepoID: id, FullName: r.FullName, State: string(r.State),
		StateSince: r.StateSince, CheckedAt: r.CheckedAt, BackfillCursor: cursor, BackfillPages: clamp32(r.Pages),
		BackfillCapped: r.Capped, BackfillRestarted: r.Restarted, Since: r.Since, Etag: r.ETag, NextAt: r.NextAt, Failures: clamp32(r.Failures),
		LastError: r.LastError,
	})
	if err != nil {
		return fmt.Errorf("update repository %s: %w", r.Repo, err)
	}
	return nil
}

// storedItem is an item as github_items stores it, encoded for UpsertItems.
type storedItem struct {
	Number      int        `json:"number"`
	IsPR        bool       `json:"is_pr"`
	Title       string     `json:"title"`
	FormValue   string     `json:"form_value"`
	State       string     `json:"state"`
	StateReason string     `json:"state_reason"`
	Merged      bool       `json:"merged"`
	Draft       bool       `json:"draft"`
	Author      string     `json:"author"`
	Labels      []string   `json:"labels"`
	Comments    int        `json:"comments"`
	Created     time.Time  `json:"created_at"`
	Updated     time.Time  `json:"updated_at"`
	Closed      *time.Time `json:"closed_at"`
}

// toStored is it as stored: its form field parsed from the body with labels (the body itself is
// dropped), NULs removed (Postgres refuses them in text), counts and the state kept in the
// columns' range. false for an item the table can't hold: a number outside 1 to 2³¹−1.
func toStored(it *Item, labels []string) (storedItem, bool) {
	if it.Number < 1 || it.Number > math.MaxInt32 {
		return storedItem{}, false
	}
	s := storedItem{
		Number: it.Number, IsPR: it.IsPR, Title: noNUL(it.Title), FormValue: formValue(it.Body, labels),
		State: "closed", StateReason: noNUL(it.StateReason), Merged: it.Merged, Draft: it.Draft,
		Author: noNUL(it.Author), Labels: make([]string, len(it.Labels)), Comments: min(max(it.Comments, 0), math.MaxInt32),
		Created: it.Created, Updated: it.Updated,
	}
	if it.State == "open" {
		s.State = "open"
	}
	for i, l := range it.Labels {
		s.Labels[i] = noNUL(l)
	}
	if !it.Closed.IsZero() {
		c := it.Closed
		s.Closed = &c
	}
	return s, true
}

func noNUL(s string) string { return strings.ReplaceAll(s, "\x00", "") }

// upsertItems stores items of repo as listed; one equal to the stored row writes nothing. It
// returns the rows written.
func upsertItems(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string, items []storedItem) (int64, error) {
	if len(items) == 0 {
		return 0, nil
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return 0, fmt.Errorf("encode items: %w", err)
	}
	n, err := queries.New().UpsertItems(ctx, q, queries.UpsertItemsParams{GuildID: db.ID64(guild), Repo: repo, Items: raw})
	if err != nil {
		return 0, fmt.Errorf("upsert items of %s: %w", repo, err)
	}
	return n, nil
}

// dropRows deletes repo's items and the hint rows of its issues.
func dropRows(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string) (int64, error) {
	n, err := queries.New().DeleteItems(ctx, q, queries.DeleteItemsParams{GuildID: db.ID64(guild), Repo: repo})
	if err != nil {
		return 0, fmt.Errorf("delete items of %s: %w", repo, err)
	}
	if err := queries.New().DeleteRepoHints(ctx, q, queries.DeleteRepoHintsParams{GuildID: db.ID64(guild), Repo: repo}); err != nil {
		return 0, fmt.Errorf("delete hints of %s: %w", repo, err)
	}
	return n, nil
}

// purgeHints deletes hint and dismissal rows from before cutoff.
func purgeHints(ctx context.Context, q queries.DBTX, guild snowflake.ID, cutoff time.Time) error {
	if _, err := queries.New().PurgeHintThreads(ctx, q, queries.PurgeHintThreadsParams{GuildID: db.ID64(guild), Cutoff: cutoff}); err != nil {
		return fmt.Errorf("purge hints: %w", err)
	}
	if _, err := queries.New().PurgeHintDismissals(ctx, q, queries.PurgeHintDismissalsParams{GuildID: db.ID64(guild), Cutoff: cutoff}); err != nil {
		return fmt.Errorf("purge dismissals: %w", err)
	}
	return nil
}

// countItems is the number of stored items per repository.
func countItems(ctx context.Context, q queries.DBTX, guild snowflake.ID) (map[string]int, error) {
	rows, err := queries.New().CountItems(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("count items: %w", err)
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Repo] = int(r.Items)
	}
	return out, nil
}

// storedRef is item number of repo as replies show it, when the index holds it and the
// repository's state uses its rows (ok, renamed): its repository and links named by the
// stored full_name, so a renamed repository shows and links its current name. false when not held
// or not used.
func (m *Module) storedRef(ctx context.Context, repo string, number int) (Ref, bool, error) {
	return getRef(ctx, m.pool, m.guild, repo, number)
}

// getRef is storedRef on q.
func getRef(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string, number int) (Ref, bool, error) {
	if number < 1 || number > math.MaxInt32 {
		return Ref{}, false, nil
	}
	r, err := queries.New().GetItem(ctx, q, queries.GetItemParams{GuildID: db.ID64(guild), Repo: repo, Number: int32(number)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Ref{}, false, nil
	}
	if err != nil {
		return Ref{}, false, fmt.Errorf("get %s#%d: %w", repo, number, err)
	}
	name := displayName(repo, r.FullName)
	it := Item{
		Number: int(r.Number), Title: r.Title, State: r.State, StateReason: r.StateReason, IsPR: r.IsPr,
		Merged: r.Merged, Draft: r.Draft, Author: r.Author, URL: itemURL(name, int(r.Number), r.IsPr),
		Labels: r.Labels, Comments: int(r.Comments), Created: r.CreatedAt, Updated: r.UpdatedAt,
	}
	if r.ClosedAt != nil {
		it.Closed = *r.ClosedAt
	}
	return Ref{Repo: name, Item: it}, true, nil
}

// displayName is how a repository is named and linked: GitHub's full_name once the check stored
// it, else the configured key.
func displayName(repo, fullName string) string {
	if fullName == "" {
		return repo
	}
	return fullName
}

// itemURL is the link to an item (ADR 0011 §6): /pull/ for a pull request, /issues/ otherwise,
// under the repository's name as displayName gives it.
func itemURL(name string, number int, isPR bool) string {
	kind := "/issues/"
	if isPR {
		kind = "/pull/"
	}
	return githubURL + name + kind + fmt.Sprint(number)
}

func clamp32(n int) int32 { return int32(min(max(n, 0), math.MaxInt32)) }
