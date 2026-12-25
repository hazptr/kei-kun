package filing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/github/filing/internal/queries"
	"github.com/hazptr/kei-kun/internal/github/issueform"
)

// The statements about drafts and filings, each on the db.DBTX it is given.

// status is where a filing is (ADR 0026 §9).
type status string

const (
	statusQueued  status = "queued"
	statusSending status = "sending" // its request may be running
	statusUnclear status = "unclear" // nobody knows whether its issue exists
	statusFiled   status = "filed"
	statusFailed  status = "failed"
	statusExpired status = "expired"
	// statusRejected is one whose member may no longer file.
	statusRejected status = "rejected"
)

// ended reports whether nothing more happens to the filing by itself.
func (s status) ended() bool {
	switch s {
	case statusFiled, statusFailed, statusExpired, statusRejected:
		return true
	case statusQueued, statusSending, statusUnclear:
	}
	return false
}

// reason is why a filing waits, or why it failed.
type reason string

const (
	// Waiting.
	reasonOff     reason = "off"
	reasonAccount reason = "account"
	reasonTarget  reason = "target"
	reasonLimit   reason = "limit"
	reasonGitHub  reason = "github"
	reasonDiscord reason = "discord" // it doesn't say whether the member is still there
	// reasonChecking is an unclear filing's, never stored.
	reasonChecking reason = "checking"
	// Failed.
	reasonUnclear      reason = "unclear"
	reasonFormOff      reason = "form_off"
	reasonTargetGone   reason = "target_gone"
	reasonOtherAccount reason = "other_account"
	reasonRefused      reason = "refused"
	// Rejected.
	reasonBlocked    reason = "blocked"
	reasonLeft       reason = "left"
	reasonNotAllowed reason = "not_allowed" // outside ScopeOnly
)

// told is how the member heard of the outcome.
type told string

const (
	toldNot    told = ""
	toldCard   told = "card"
	toldDM     told = "dm"
	toldClosed told = "closed" // the member takes no DMs
	toldFailed told = "failed" // no DM got through
)

// filing is a stored filing as its member and the log see it.
type filing struct {
	number    int64
	repo      string
	title     string
	status    status
	reason    reason
	issue     int // 0 while there is none
	dropped   []string
	user      snowflake.ID
	submitted time.Time
}

func filingRow(r *queries.MemberFilingsRow) filing {
	f := filing{
		number: r.Number, repo: r.Repo, title: r.Title, status: status(r.Status), reason: reason(r.Reason), dropped: r.Dropped,
		user: db.FromDB(r.UserID), submitted: r.SubmittedAt,
	}
	if r.Issue != nil {
		f.issue = int(*r.Issue)
	}
	return f
}

// attempt names one state of one filing: a write about an earlier one changes nothing.
type attempt struct {
	number int64
	status status
	n      int32
}

// queued is a filing to send.
type queued struct {
	attempt
	user      snowflake.ID
	repoID    int64
	repo      string
	file      string
	account   int64
	issue     newIssue
	mark      issueform.Mark
	wasResent bool
}

// unclear is a filing to look for.
type unclear struct {
	attempt
	repoID    int64
	account   int64
	labels    []string
	mark      issueform.Mark
	wasResent bool
	at        time.Time
	from      time.Time
	looks     int
}

func lockFilings(ctx context.Context, q db.DBTX, guild snowflake.ID) error {
	if err := queries.New().LockFilings(ctx, q, db.ID64(guild)); err != nil {
		return fmt.Errorf("lock filings: %w", err)
	}
	return nil
}

// insertFiling stores f, waiting to be sent, under draft's ID.
func insertFiling(ctx context.Context, q db.DBTX, guild, user snowflake.ID, d *draft, r *rendered, why reason, now time.Time) error {
	err := queries.New().InsertFiling(ctx, q, queries.InsertFilingParams{
		GuildID: db.ID64(guild), Number: d.number, DraftID: d.id, UserID: db.ID64(user), RepoID: r.target.id, Repo: r.target.name,
		File: d.file, Form: r.form, AccountID: r.account, Title: r.issue.Title, Body: &r.issue.Body, Labels: r.issue.Labels,
		Assignees: r.issue.Assignees, IssueType: r.issue.Type, Mark: d.mark[:], RepeatHash: r.repeat[:], Reason: string(why), Now: now,
	})
	if err != nil {
		return fmt.Errorf("store filing: %w", err)
	}
	return nil
}

// filingOfDraft is the filing that draft id became; false when it became none.
func filingOfDraft(ctx context.Context, q db.DBTX, guild, user snowflake.ID, id string) (filing, bool, error) {
	r, err := queries.New().FilingOfDraft(ctx, q, queries.FilingOfDraftParams{GuildID: db.ID64(guild), UserID: db.ID64(user), DraftID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return filing{}, false, nil
	}
	if err != nil {
		return filing{}, false, fmt.Errorf("read filing: %w", err)
	}
	row := queries.MemberFilingsRow(r)
	return filingRow(&row), true, nil
}

func memberFilings(ctx context.Context, q db.DBTX, guild, user snowflake.ID, limit int32) ([]filing, error) {
	rows, err := queries.New().MemberFilings(ctx, q, queries.MemberFilingsParams{GuildID: db.ID64(guild), UserID: db.ID64(user), MaxRows: limit})
	if err != nil {
		return nil, fmt.Errorf("list member's filings: %w", err)
	}
	out := make([]filing, len(rows))
	for i := range rows {
		out[i] = filingRow(&rows[i])
	}
	return out, nil
}

// submittedBy is when user submitted since then, newest first, at most limit.
func submittedBy(ctx context.Context, q db.DBTX, guild, user snowflake.ID, since time.Time, limit int32) ([]time.Time, error) {
	out, err := queries.New().SubmittedBy(ctx, q, queries.SubmittedByParams{
		GuildID: db.ID64(guild), UserID: db.ID64(user), Since: since, MaxRows: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("count member's filings: %w", err)
	}
	return out, nil
}

// publishedSince is when issues were or may have been created since then, newest first, at most limit.
func publishedSince(ctx context.Context, q db.DBTX, guild snowflake.ID, since time.Time, limit int32) ([]time.Time, error) {
	out, err := queries.New().PublishedSince(ctx, q, queries.PublishedSinceParams{GuildID: db.ID64(guild), Since: since, MaxRows: limit})
	if err != nil {
		return nil, fmt.Errorf("count published filings: %w", err)
	}
	return out, nil
}

// repeatOf is the filing of the same text since then.
func repeatOf(ctx context.Context, q db.DBTX, guild snowflake.ID, hash [32]byte, since time.Time) (filing, bool, error) {
	r, err := queries.New().RepeatOf(ctx, q, queries.RepeatOfParams{GuildID: db.ID64(guild), RepeatHash: hash[:], Since: since})
	if errors.Is(err, pgx.ErrNoRows) {
		return filing{}, false, nil
	}
	if err != nil {
		return filing{}, false, fmt.Errorf("look for a repeated filing: %w", err)
	}
	row := queries.MemberFilingsRow(r)
	return filingRow(&row), true, nil
}

// known is what the bot knows of an issue it filed.
type known struct {
	Duplicate
	sameTitle bool // another member's, lately, under the title asked for
	removed   bool
}

// knownIssues are the issues filed in repository repo that are among numbers, or that others filed under
// title since then.
func knownIssues(ctx context.Context, q db.DBTX, guild, user snowflake.ID, repo int64, title string, since time.Time, numbers []int32) ([]known, error) {
	rows, err := queries.New().KnownIssues(ctx, q, queries.KnownIssuesParams{
		GuildID: db.ID64(guild), RepoID: repo, UserID: db.ID64(user), Since: since, Title: title, Numbers: numbers,
		MaxRows: int32(len(numbers)) + maxDuplicate, //nolint:gosec // at most maxLook
	})
	if err != nil {
		return nil, fmt.Errorf("look for filings known: %w", err)
	}
	out := make([]known, len(rows))
	for i, r := range rows {
		out[i] = known{Duplicate{Number: int(r.Issue), Title: r.Title, Closed: r.Closed, Reason: r.Reason}, r.SameTitle, r.Removed}
	}
	return out, nil
}

// open is what waits: how many filings, since when the first, how many of them unclear.
type open struct {
	count   int
	oldest  time.Time
	unclear int
}

func countOpen(ctx context.Context, q db.DBTX, guild snowflake.ID) (open, error) {
	r, err := queries.New().CountOpen(ctx, q, db.ID64(guild))
	if err != nil {
		return open{}, fmt.Errorf("count waiting filings: %w", err)
	}
	return open{count: int(r.Count), oldest: r.Oldest, unclear: int(r.Unclear)}, nil
}

// countOutcomes counts the filings since then that failed, and those without a label of their form in a
// repository where the account's role still sets none.
func countOutcomes(ctx context.Context, q db.DBTX, guild snowflake.ID, since time.Time) (failed, unlabelled int, err error) {
	r, err := queries.New().CountOutcomes(ctx, q, queries.CountOutcomesParams{
		GuildID: db.ID64(guild), Since: since, NoLabels: []string{string(RoleRead), string(RoleNone)},
	})
	if err != nil {
		return 0, 0, fmt.Errorf("count failed filings: %w", err)
	}
	return int(r.Failed), int(r.Unlabelled), nil
}

// interrupted puts what was being sent when the bot stopped among the unclear.
func interrupted(ctx context.Context, q db.DBTX, guild snowflake.ID) (int64, error) {
	n, err := queries.New().Interrupted(ctx, q, db.ID64(guild))
	if err != nil {
		return 0, fmt.Errorf("take up interrupted filings: %w", err)
	}
	return n, nil
}

func nextQueued(ctx context.Context, q db.DBTX, guild snowflake.ID, now time.Time) (queued, bool, error) {
	r, err := queries.New().NextQueued(ctx, q, queries.NextQueuedParams{GuildID: db.ID64(guild), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return queued{}, false, nil
	}
	if err != nil {
		return queued{}, false, fmt.Errorf("read next filing: %w", err)
	}
	return queued{
		attempt: attempt{r.Number, statusQueued, r.Attempts}, user: db.FromDB(r.UserID), repoID: r.RepoID, repo: r.Repo, file: r.File,
		account:   r.AccountID,
		issue:     newIssue{Title: r.Title, Body: r.Body, Labels: r.Labels, Assignees: r.Assignees, Type: r.IssueType},
		mark:      issueform.Mark(r.Mark),
		wasResent: r.Resent,
	}, true, nil
}

func nextUnclear(ctx context.Context, q db.DBTX, guild snowflake.ID, now time.Time) (unclear, bool, error) {
	r, err := queries.New().NextUnclear(ctx, q, queries.NextUnclearParams{GuildID: db.ID64(guild), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return unclear{}, false, nil
	}
	if err != nil {
		return unclear{}, false, fmt.Errorf("read next unclear filing: %w", err)
	}
	return unclear{
		attempt: attempt{r.Number, statusUnclear, r.Attempts}, repoID: r.RepoID, account: r.AccountID, labels: r.Labels,
		mark: issueform.Mark(r.Mark), wasResent: r.Resent, at: r.AttemptAt, from: r.SearchFrom, looks: int(r.Looks),
	}, true, nil
}

// nextDue is when the next filing in st is due; false without one.
func nextDue(ctx context.Context, q db.DBTX, guild snowflake.ID, st status) (time.Time, bool, error) {
	at, err := queries.New().NextDue(ctx, q, queries.NextDueParams{GuildID: db.ID64(guild), Status: string(st)})
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read when the next filing is due: %w", err)
	}
	return at, true, nil
}

// changed turns a conditional write's count into whether the row was still in that state.
func changed(n int64, err error, what string) (bool, error) {
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return n > 0, nil
}

// startSending commits that f's request is about to be made at now; from is the oldest an issue of it
// can be by GitHub's clock.
func startSending(ctx context.Context, q db.DBTX, guild snowflake.ID, a attempt, now, from time.Time) (bool, error) {
	n, err := queries.New().StartSending(ctx, q, queries.StartSendingParams{
		GuildID: db.ID64(guild), Number: a.number, Attempts: a.n, Now: now, SearchFrom: from,
	})
	return changed(n, err, "start sending filing")
}

func requeue(ctx context.Context, q db.DBTX, guild snowflake.ID, a attempt, why reason, next time.Time) (bool, error) {
	n, err := queries.New().Requeue(ctx, q, queries.RequeueParams{
		GuildID: db.ID64(guild), Number: a.number, Status: string(a.status), Attempts: a.n, Reason: string(why), NextAt: next,
	})
	return changed(n, err, "queue filing again")
}

// holdAll gives everything queued the same reason to wait.
func holdAll(ctx context.Context, q db.DBTX, guild snowflake.ID, why reason) error {
	if err := queries.New().HoldAll(ctx, q, queries.HoldAllParams{GuildID: db.ID64(guild), Reason: string(why)}); err != nil {
		return fmt.Errorf("hold filings: %w", err)
	}
	return nil
}

// holdRepository keeps what is queued for repository repo waiting until next.
func holdRepository(ctx context.Context, q db.DBTX, guild snowflake.ID, repo int64, why reason, next time.Time) error {
	err := queries.New().HoldRepository(ctx, q, queries.HoldRepositoryParams{GuildID: db.ID64(guild), RepoID: repo, Reason: string(why), NextAt: next})
	if err != nil {
		return fmt.Errorf("hold a repository's filings: %w", err)
	}
	return nil
}

func markUnclear(ctx context.Context, q db.DBTX, guild snowflake.ID, a attempt, next time.Time) (bool, error) {
	n, err := queries.New().MarkUnclear(ctx, q, queries.MarkUnclearParams{
		GuildID: db.ID64(guild), Number: a.number, Attempts: a.n, NextAt: next,
	})
	return changed(n, err, "mark filing unclear")
}

func looked(ctx context.Context, q db.DBTX, guild snowflake.ID, a attempt, looks int, next time.Time) error {
	_, err := queries.New().Looked(ctx, q, queries.LookedParams{
		GuildID: db.ID64(guild), Number: a.number, Attempts: a.n, Looks: int32(looks), NextAt: next, //nolint:gosec // at most len(lookAt)
	})
	if err != nil {
		return fmt.Errorf("record a look for a filing: %w", err)
	}
	return nil
}

func resend(ctx context.Context, q db.DBTX, guild snowflake.ID, a attempt, next time.Time) error {
	_, err := queries.New().Resend(ctx, q, queries.ResendParams{GuildID: db.ID64(guild), Number: a.number, Attempts: a.n, NextAt: next})
	if err != nil {
		return fmt.Errorf("queue unclear filing again: %w", err)
	}
	return nil
}

func finishFiled(ctx context.Context, q db.DBTX, guild snowflake.ID, a attempt, issue int, dropped []string, now time.Time) (bool, error) {
	n, err := queries.New().FinishFiled(ctx, q, queries.FinishFiledParams{
		GuildID: db.ID64(guild), Number: a.number, Status: string(a.status), Attempts: a.n, Dropped: dropped,
		Issue: int32(issue), Now: now, //nolint:gosec // validIssue
	})
	return changed(n, err, "finish filing")
}

func finishFailed(ctx context.Context, q db.DBTX, guild snowflake.ID, a attempt, why reason, now time.Time) (bool, error) {
	n, err := queries.New().FinishFailed(ctx, q, queries.FinishFailedParams{
		GuildID: db.ID64(guild), Number: a.number, Status: string(a.status), Attempts: a.n, Reason: string(why), Now: now,
	})
	return changed(n, err, "end filing")
}

// reject ends a queued filing whose member may no longer file.
func reject(ctx context.Context, q db.DBTX, guild snowflake.ID, a attempt, why reason, now time.Time) error {
	_, err := queries.New().RejectFiling(ctx, q, queries.RejectFilingParams{
		GuildID: db.ID64(guild), Number: a.number, Attempts: a.n, Reason: string(why), Now: now,
	})
	if err != nil {
		return fmt.Errorf("reject filing: %w", err)
	}
	return nil
}

// expire ends what has waited since before.
func expire(ctx context.Context, q db.DBTX, guild snowflake.ID, before, now time.Time) error {
	if _, err := queries.New().ExpireFilings(ctx, q, queries.ExpireFilingsParams{GuildID: db.ID64(guild), Before: before, Now: now}); err != nil {
		return fmt.Errorf("expire filings: %w", err)
	}
	return nil
}

func dropBodies(ctx context.Context, q db.DBTX, guild snowflake.ID, before time.Time) error {
	if err := queries.New().DropBodies(ctx, q, queries.DropBodiesParams{GuildID: db.ID64(guild), Before: before}); err != nil {
		return fmt.Errorf("drop bodies of old filings: %w", err)
	}
	return nil
}

func issueTaken(ctx context.Context, q db.DBTX, guild snowflake.ID, repo int64, issue int) (bool, error) {
	taken, err := queries.New().IssueTaken(ctx, q, queries.IssueTakenParams{
		GuildID: db.ID64(guild), RepoID: repo, Issue: int32(issue), //nolint:gosec // validIssue
	})
	if err != nil {
		return false, fmt.Errorf("look for the issue's filing: %w", err)
	}
	return taken, nil
}

// untold is an ended filing with who still has to hear of it.
type untold struct {
	filing
	finished time.Time
	logged   bool
	tells    int32 // the DMs that failed
}

func listUntold(ctx context.Context, q db.DBTX, guild snowflake.ID, now time.Time, limit int32) ([]untold, error) {
	rows, err := queries.New().Untold(ctx, q, queries.UntoldParams{GuildID: db.ID64(guild), Now: now, MaxRows: limit})
	if err != nil {
		return nil, fmt.Errorf("list ended filings: %w", err)
	}
	out := make([]untold, len(rows))
	for i := range rows {
		r := &rows[i]
		out[i] = untold{finished: r.FinishedAt, logged: r.Logged, tells: r.Tells, filing: filingRow(&queries.MemberFilingsRow{
			Number: r.Number, Repo: r.Repo, Title: r.Title, Status: r.Status, Reason: r.Reason, Issue: r.Issue, Dropped: r.Dropped,
			UserID: r.UserID, SubmittedAt: r.SubmittedAt,
		})}
	}
	return out, nil
}

// setTold, tellLater and setLogged write only while f is still what was told: a retry starts it over.
func setTold(ctx context.Context, q db.DBTX, guild snowflake.ID, f *untold, how told) error {
	err := queries.New().SetTold(ctx, q, queries.SetToldParams{GuildID: db.ID64(guild), Number: f.number, Told: string(how), Finished: f.finished})
	if err != nil {
		return fmt.Errorf("record that the member was told: %w", err)
	}
	return nil
}

// tellLater has the member told again at then.
func tellLater(ctx context.Context, q db.DBTX, guild snowflake.ID, f *untold, then time.Time) error {
	err := queries.New().TellLater(ctx, q, queries.TellLaterParams{
		GuildID: db.ID64(guild), Number: f.number, Tells: f.tells, TellAt: then, Finished: f.finished,
	})
	if err != nil {
		return fmt.Errorf("record when to tell the member again: %w", err)
	}
	return nil
}

// nextTell is when a member is told again; zero when none is.
func nextTell(ctx context.Context, q db.DBTX, guild snowflake.ID) (time.Time, error) {
	at, err := queries.New().NextTell(ctx, q, db.ID64(guild))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, fmt.Errorf("read when to tell a member again: %w", err)
	}
	return at, nil
}

func setLogged(ctx context.Context, q db.DBTX, guild snowflake.ID, f *untold) error {
	if err := queries.New().SetLogged(ctx, q, queries.SetLoggedParams{GuildID: db.ID64(guild), Number: f.number, Finished: f.finished}); err != nil {
		return fmt.Errorf("record that the filing was logged: %w", err)
	}
	return nil
}

// waiting is why those of numbers that wait do.
func waiting(ctx context.Context, q db.DBTX, guild snowflake.ID, numbers []int64) (map[int64]reason, error) {
	rows, err := queries.New().Waiting(ctx, q, queries.WaitingParams{GuildID: db.ID64(guild), Numbers: numbers})
	if err != nil {
		return nil, fmt.Errorf("read waiting filings: %w", err)
	}
	out := make(map[int64]reason, len(rows))
	for _, r := range rows {
		out[r.Number] = reason(r.Reason)
		if status(r.Status) == statusUnclear {
			out[r.Number] = reasonChecking
		}
	}
	return out, nil
}
