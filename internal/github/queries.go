package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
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
	Since *time.Time
	ETag  string
	// FormFields is the record's form_fields as the last complete open resync parsed open items
	// with; ResyncedAt is when that resync completed, nil before the first.
	FormFields string
	ResyncedAt *time.Time
	NextAt     *time.Time // the failure backoff; nil when not failing
	Failures   int
	LastError  string
}

// backfilling reports whether the backfill hasn't finished: not started, a cursor stored, or
// restarted and its first page not yet listed.
func (r *repoRow) backfilling() bool {
	return r.Since == nil || r.Cursor != "" || r.Restarted && r.Pages == 0
}

// resetSync forgets the index's progress: the next sync backfills from the start, then resyncs.
func (r *repoRow) resetSync() {
	r.Cursor, r.Pages, r.Capped, r.Restarted, r.Since, r.ETag = "", 0, false, false, nil, ""
	r.FormFields, r.ResyncedAt = "", nil
}

// usesRows reports whether readers use r's rows: in ok and renamed only (ADR 0011 §5.1).
func (r *repoRow) usesRows() bool { return r.State == stateOK || r.State == stateRenamed }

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
			ETag: r.Etag, FormFields: r.FormFields, ResyncedAt: r.ResyncedAt, NextAt: r.NextAt, Failures: int(r.Failures),
			LastError: r.LastError,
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

// syncRepos makes the stored repositories the given ones, at now: a removed repository in
// renamed whose full_name, lower-cased, is a newly added key is renamed in place, its items and
// hint rows following (renamed maps old key to new); other new ones are added, due at once; the
// rest are deleted with their items and hint rows. It returns the deleted repositories, and the
// stored rows when nothing changed (nil otherwise: the caller lists them again).
func syncRepos(ctx context.Context, q queries.DBTX, guild snowflake.ID, repos []string, now time.Time) (
	gone []string, renamed map[string]string, rows []repoRow, err error,
) {
	if repos == nil {
		repos = []string{}
	}
	if rows, err = listRepos(ctx, q, guild); err != nil {
		return nil, nil, nil, err
	}
	stored := make(map[string]bool, len(rows))
	extra := false
	for i := range rows {
		stored[rows[i].Repo] = true
		extra = extra || !slices.Contains(repos, rows[i].Repo)
	}
	added := make(map[string]bool, len(repos))
	for _, r := range repos {
		if !stored[r] {
			added[r] = true
		}
	}
	if len(added) == 0 && !extra {
		return nil, nil, rows, nil
	}
	if len(added) > 0 && extra {
		if renamed, err = renameRepos(ctx, q, guild, rows, repos, added, now); err != nil {
			return nil, nil, nil, err
		}
	}
	gone, err = queries.New().DeleteReposExcept(ctx, q, queries.DeleteReposExceptParams{GuildID: db.ID64(guild), Keep: repos})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("delete removed repositories: %w", err)
	}
	if len(added) > 0 {
		if err := queries.New().AddRepos(ctx, q, queries.AddReposParams{GuildID: db.ID64(guild), Repos: repos}); err != nil {
			return nil, nil, nil, fmt.Errorf("add repositories: %w", err)
		}
	}
	return gone, renamed, nil, nil
}

// renameRepos renames in place each stored row that isn't among repos, is in renamed and whose
// full_name, lower-cased, is in added (keys not stored yet): staff re-adding a renamed repository
// under its new name keep its index instead of a new backfill. The first such row in key order
// takes a key. It returns old key to new.
func renameRepos(ctx context.Context, q queries.DBTX, guild snowflake.ID, rows []repoRow, repos []string,
	added map[string]bool, now time.Time,
) (map[string]string, error) {
	rows = slices.Clone(rows)
	slices.SortFunc(rows, func(a, b repoRow) int { return strings.Compare(a.Repo, b.Repo) })
	renamed := map[string]string{}
	for i := range rows {
		r := &rows[i]
		key := strings.ToLower(r.FullName)
		if r.State != stateRenamed || !added[key] || slices.Contains(repos, r.Repo) {
			continue
		}
		if _, err := queries.New().RenameRepo(ctx, q, queries.RenameRepoParams{
			GuildID: db.ID64(guild), OldRepo: r.Repo, NewRepo: key, Now: now,
		}); err != nil {
			return nil, fmt.Errorf("rename repository %s to %s: %w", r.Repo, key, err)
		}
		added[key] = false
		renamed[r.Repo] = key
	}
	return renamed, nil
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
		BackfillCapped: r.Capped, BackfillRestarted: r.Restarted, Since: r.Since, Etag: r.ETag, FormFields: r.FormFields,
		ResyncedAt: r.ResyncedAt, NextAt: r.NextAt, Failures: clamp32(r.Failures), LastError: r.LastError,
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

// upsertItems stores items of repo, GitHub ID repoID (zero before the check stored one), as
// listed: nothing when the stored row's ID is another; an item equal to the stored one, or
// older, writes nothing. openChanged reports whether it wrote an issue that is open or was:
// the catalog map lists open issues (ADR 0011 §8).
func upsertItems(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string, repoID int64, items []storedItem) (
	openChanged bool, err error,
) {
	if len(items) == 0 {
		return false, nil
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return false, fmt.Errorf("encode items: %w", err)
	}
	var id *int64
	if repoID != 0 {
		id = &repoID
	}
	n, err := queries.New().UpsertItems(ctx, q, queries.UpsertItemsParams{GuildID: db.ID64(guild), Repo: repo, RepoID: id, Items: raw})
	if err != nil {
		return false, fmt.Errorf("upsert items of %s: %w", repo, err)
	}
	return n > 0, nil
}

// openIssue is an open issue as the catalog job maps it.
type openIssue struct {
	Number    int
	Title     string
	FormValue string
	Labels    []string
	Updated   time.Time
}

// openIssuesAfter are at most limit open issues (not pull requests) of repo numbered above
// after, by number.
func openIssuesAfter(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string, after, limit int) ([]openIssue, error) {
	rows, err := queries.New().OpenIssuesAfter(ctx, q, queries.OpenIssuesAfterParams{
		GuildID: db.ID64(guild), Repo: repo, After: clamp32(after), MaxRows: clamp32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list open issues of %s: %w", repo, err)
	}
	out := make([]openIssue, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = openIssue{Number: int(r.Number), Title: r.Title, FormValue: r.FormValue, Labels: r.Labels, Updated: r.UpdatedAt}
	}
	return out, nil
}

// fixedIssue is an issue closed as completed, as the catalog job maps it.
type fixedIssue struct {
	Number    int
	Title     string
	FormValue string
	Labels    []string
	Closed    time.Time
}

// fixedIssues are repo's issues closed as completed after cutoff, the newest closing first, at most limit.
func fixedIssues(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string, cutoff time.Time, limit int) ([]fixedIssue, error) {
	rows, err := queries.New().FixedIssues(ctx, q, queries.FixedIssuesParams{
		GuildID: db.ID64(guild), Repo: repo, Cutoff: cutoff, MaxRows: clamp32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list fixed issues of %s: %w", repo, err)
	}
	out := make([]fixedIssue, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = fixedIssue{Number: int(r.Number), Title: r.Title, FormValue: r.FormValue, Labels: r.Labels, Closed: *r.ClosedAt}
	}
	return out, nil
}

// deleteItem deletes item number of repo: an open resync's confirmation found it gone.
func deleteItem(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string, number int) error {
	err := queries.New().DeleteItem(ctx, q, queries.DeleteItemParams{GuildID: db.ID64(guild), Repo: repo, Number: clamp32(number)})
	if err != nil {
		return fmt.Errorf("delete %s#%d: %w", repo, number, err)
	}
	return nil
}

// staleOpenItems are the numbers of repo's items stored as open and not updated since started,
// in order.
func staleOpenItems(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string, started time.Time) ([]int, error) {
	rows, err := queries.New().StaleOpenItems(ctx, q, queries.StaleOpenItemsParams{GuildID: db.ID64(guild), Repo: repo, StartedAt: started})
	if err != nil {
		return nil, fmt.Errorf("list open items of %s: %w", repo, err)
	}
	out := make([]int, len(rows))
	for i, n := range rows {
		out[i] = int(n)
	}
	return out, nil
}

// lookupRow is what a live lookup decides on: the repository's row (the fields it reads) and
// the highest number its index holds, zero for none.
type lookupRow struct {
	row     repoRow
	highest int
}

// lookupRepo is repo's lookupRow; false when repo isn't stored.
func lookupRepo(ctx context.Context, q queries.DBTX, guild snowflake.ID, repo string) (lookupRow, bool, error) {
	r, err := queries.New().LookupRepo(ctx, q, queries.LookupRepoParams{GuildID: db.ID64(guild), Repo: repo})
	if errors.Is(err, pgx.ErrNoRows) {
		return lookupRow{}, false, nil
	}
	if err != nil {
		return lookupRow{}, false, fmt.Errorf("look up repository %s: %w", repo, err)
	}
	out := lookupRow{highest: int(r.Highest), row: repoRow{
		Repo: repo, FullName: r.FullName, State: repoState(r.State), Pages: int(r.BackfillPages),
		Capped: r.BackfillCapped, Restarted: r.BackfillRestarted, Since: r.Since,
	}}
	if r.RepoID != nil {
		out.row.RepoID = *r.RepoID
	}
	if r.BackfillCursor != nil {
		out.row.Cursor = *r.BackfillCursor
	}
	return out, true, nil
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

// threadHints is what a thread's stored hint limits decide on (ADR 0011 §9).
type threadHints struct {
	dismissed        bool
	pkgs, openPkgs   []string // the extensions hinted in it, and those with an open issue, sorted
	hints, openHints int      // the hints it got, and those with an open issue
}

// free are those of pkgs the thread may still get a hint about: none once dismissed, each once, and
// maxThreadHints hints in all. A hint with only fixed issues counts only against its like.
func (t *threadHints) free(pkgs []hintPkg) []hintPkg {
	return slices.DeleteFunc(slices.Clone(pkgs), func(p hintPkg) bool {
		had, n := t.pkgs, t.hints
		if p.open {
			had, n = t.openPkgs, t.openHints
		}
		return t.dismissed || n >= maxThreadHints || slices.Contains(had, p.pkg)
	})
}

// readThreadHints reads thread's stored hints and dismissal.
func readThreadHints(ctx context.Context, q queries.DBTX, guild, thread snowflake.ID) (threadHints, error) {
	r, err := queries.New().HintThread(ctx, q, queries.HintThreadParams{GuildID: db.ID64(guild), ThreadID: db.ID64(thread)})
	if err != nil {
		return threadHints{}, fmt.Errorf("read hints of thread %d: %w", thread, err)
	}
	return threadHints{
		dismissed: r.Dismissed, pkgs: r.Pkgs, openPkgs: r.OpenPkgs, hints: int(r.Hints), openHints: int(r.OpenHints),
	}, nil
}

// addThreadHints stores the hint message sent in thread at at, one row per extension it named,
// pkgs[i] shown from the repository repos[i].
func addThreadHints(ctx context.Context, q queries.DBTX, guild, thread, message snowflake.ID, at time.Time,
	pkgs []hintPkg, repos []string,
) error {
	names, opens := make([]string, len(pkgs)), make([]bool, len(pkgs))
	for i, p := range pkgs {
		names[i], opens[i] = p.pkg, p.open
	}
	err := queries.New().AddHintThreads(ctx, q, queries.AddHintThreadsParams{
		GuildID: db.ID64(guild), ThreadID: db.ID64(thread), HintedAt: at, MessageID: db.ID64(message),
		Pkgs: names, Opens: opens, Repos: repos,
	})
	if err != nil {
		return fmt.Errorf("store hint in thread %d: %w", thread, err)
	}
	return nil
}

// addDismissal stores thread as dismissed by user at at; a thread dismissed already keeps its
// first dismissal.
func addDismissal(ctx context.Context, q queries.DBTX, guild, thread, user snowflake.ID, at time.Time) error {
	err := queries.New().AddHintDismissal(ctx, q, queries.AddHintDismissalParams{
		GuildID: db.ID64(guild), ThreadID: db.ID64(thread), DismissedAt: at, DismissedBy: db.ID64(user),
	})
	if err != nil {
		return fmt.Errorf("store dismissal of thread %d: %w", thread, err)
	}
	return nil
}

// DeleteMember takes member out of the rows about issues they asked about or were told of, and out of
// the hints they dismissed.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	qs, id := queries.New(), db.ID64(member)
	if err := qs.BlankAsker(ctx, q, id); err != nil {
		return fmt.Errorf("take a member out of asks: %w", err)
	}
	if err := qs.BlankPinged(ctx, q, id); err != nil {
		return fmt.Errorf("take a member out of mentions: %w", err)
	}
	if err := qs.BlankDismisser(ctx, q, id); err != nil {
		return fmt.Errorf("take a member out of dismissed hints: %w", err)
	}
	return nil
}
