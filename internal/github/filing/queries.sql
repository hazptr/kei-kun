-- name: GetAccount :one
SELECT account_id, login, avatar, expires_at, state, connected_by, connected_at, checked_at, expiry_notice
FROM github_filing_account
WHERE guild_id = $1;

-- name: PutAccount :exec
-- The account connected now. The expiry notices start over with another expiry.
INSERT INTO github_filing_account (guild_id, account_id, login, avatar, expires_at, connected_by, connected_at, checked_at)
VALUES ($1, $2, $3, $4, $5, $6, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (guild_id) DO UPDATE
SET account_id = EXCLUDED.account_id, login = EXCLUDED.login, avatar = EXCLUDED.avatar, expires_at = EXCLUDED.expires_at,
    state = 'ok', connected_by = EXCLUDED.connected_by, connected_at = EXCLUDED.connected_at, checked_at = EXCLUDED.checked_at,
    expiry_notice = CASE WHEN github_filing_account.expires_at IS NOT DISTINCT FROM EXCLUDED.expires_at
                         THEN github_filing_account.expiry_notice ELSE 0 END;

-- name: DeleteAccount :exec
-- Its targets and their forms go with it.
DELETE FROM github_filing_account
WHERE guild_id = $1;

-- name: CheckedAccount :exec
-- A check that read the account, if it is still the connection of connected_at.
UPDATE github_filing_account
SET login = $3, expires_at = $4, state = 'ok', checked_at = $5
WHERE guild_id = $1 AND connected_at = $2;

-- name: SetAccountState :execrows
-- A state other than ok; no row when it was in it already, or another connection came.
UPDATE github_filing_account
SET state = $3, checked_at = $4
WHERE guild_id = $1 AND connected_at = $2 AND state <> $3;

-- name: SetExpiryNotice :execrows
UPDATE github_filing_account
SET expiry_notice = $3
WHERE guild_id = $1 AND connected_at = $2 AND expiry_notice <> $3;

-- name: ListTargets :many
SELECT repo_id, name, role, state, forms_source, forms_etag, forms_read_at
FROM github_filing_targets
WHERE guild_id = $1
ORDER BY position, repo_id;

-- name: PutTarget :exec
-- A target chosen and checked: its forms stay while it does.
INSERT INTO github_filing_targets (guild_id, repo_id, name, role, position)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (guild_id, repo_id) DO UPDATE
SET name = EXCLUDED.name, role = EXCLUDED.role, position = EXCLUDED.position, state = 'ok';

-- name: DeleteOtherTargets :exec
DELETE FROM github_filing_targets
WHERE guild_id = $1 AND NOT repo_id = ANY (sqlc.arg(keep)::bigint[]);

-- name: CheckedTarget :exec
UPDATE github_filing_targets
SET role = $3, state = $4
WHERE guild_id = $1 AND repo_id = $2;

-- name: LockTarget :one
-- Holds the target's row while its forms are written, so none is written for one removed meanwhile.
SELECT repo_id
FROM github_filing_targets
WHERE guild_id = $1 AND repo_id = $2
FOR UPDATE;

-- name: SetTargetForms :exec
UPDATE github_filing_targets
SET forms_source = $3, forms_etag = $4, forms_read_at = sqlc.arg(read_at)::timestamptz
WHERE guild_id = $1 AND repo_id = $2;

-- name: ListForms :many
-- Every form without its text.
SELECT repo_id, file, sha, size
FROM github_forms
WHERE guild_id = $1
ORDER BY repo_id, file;

-- name: FormBody :one
SELECT body
FROM github_forms
WHERE guild_id = $1 AND repo_id = $2 AND file = $3;

-- name: PutForm :exec
INSERT INTO github_forms (guild_id, repo_id, file, sha, size, body)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (guild_id, repo_id, file) DO UPDATE
SET sha = EXCLUDED.sha, size = EXCLUDED.size, body = EXCLUDED.body;

-- name: DeleteOtherForms :exec
DELETE FROM github_forms
WHERE guild_id = $1 AND repo_id = $2 AND NOT file = ANY (sqlc.arg(keep)::text[]);

-- name: GetRevocation :one
SELECT login, state, started_at, accepted_at, finished_at
FROM github_filing_revocation
WHERE guild_id = $1;

-- name: PutRevocation :exec
INSERT INTO github_filing_revocation (guild_id, login, state, started_at, finished_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (guild_id) DO UPDATE
SET login = EXCLUDED.login, state = EXCLUDED.state, started_at = EXCLUDED.started_at, accepted_at = NULL,
    finished_at = EXCLUDED.finished_at;

-- name: AcceptRevocation :exec
UPDATE github_filing_revocation
SET accepted_at = sqlc.arg(accepted_at)::timestamptz
WHERE guild_id = $1 AND state = 'running';

-- name: FinishRevocation :exec
UPDATE github_filing_revocation
SET finished_at = sqlc.arg(finished_at)::timestamptz, state = $2
WHERE guild_id = $1 AND state = 'running';

-- name: DeleteRevocation :one
-- One that is over; its login.
DELETE FROM github_filing_revocation
WHERE guild_id = $1 AND state <> 'running'
RETURNING login;

-- name: LockFilings :exec
-- Serialises what submits, and what counts it against the limits.
SELECT pg_advisory_xact_lock(hashtextextended('github_filings', sqlc.arg(guild_id)::bigint));

-- name: DraftOf :one
SELECT id, repo_id, file, title, title_kept, answers, number, mark, passed
FROM github_drafts
WHERE guild_id = $1 AND user_id = $2 AND updated_at > sqlc.arg(since);

-- name: LockDraft :one
-- The member's own draft of that ID, held until the transaction ends.
SELECT id, repo_id, file, title, title_kept, answers, number, mark, passed
FROM github_drafts
WHERE guild_id = $1 AND user_id = $2 AND id = $3 AND updated_at > sqlc.arg(since)
FOR UPDATE;

-- name: CountDrafts :one
SELECT count(*)
FROM github_drafts
WHERE guild_id = $1;

-- name: PutDraft :exec
INSERT INTO github_drafts (guild_id, user_id, id, repo_id, file, title, title_kept, answers, passed, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (guild_id, user_id) DO UPDATE
SET id = EXCLUDED.id, repo_id = EXCLUDED.repo_id, file = EXCLUDED.file, title = EXCLUDED.title,
    title_kept = EXCLUDED.title_kept, answers = EXCLUDED.answers, passed = EXCLUDED.passed, updated_at = EXCLUDED.updated_at,
    number = CASE WHEN github_drafts.id = EXCLUDED.id THEN github_drafts.number END,
    mark = CASE WHEN github_drafts.id = EXCLUDED.id THEN github_drafts.mark END;

-- name: MarkDraft :one
-- Draws the draft's number, once.
UPDATE github_drafts
SET number = nextval('github_filing_numbers'), mark = $4
WHERE guild_id = $1 AND user_id = $2 AND id = $3 AND number IS NULL
RETURNING number::bigint;

-- name: PassDraft :execrows
UPDATE github_drafts
SET passed = $4, updated_at = $5
WHERE guild_id = $1 AND user_id = $2 AND id = $3;

-- name: DeleteDraft :execrows
DELETE FROM github_drafts
WHERE guild_id = $1 AND user_id = $2 AND id = $3;

-- name: PurgeDrafts :exec
DELETE FROM github_drafts
WHERE guild_id = $1 AND updated_at <= sqlc.arg(before);

-- name: InsertFiling :exec
INSERT INTO github_filings (guild_id, number, draft_id, user_id, repo_id, repo, file, form, account_id, title, body, labels,
                            assignees, issue_type, mark, repeat_hash, reason, submitted_at, next_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, sqlc.arg(now)::timestamptz,
        sqlc.arg(now)::timestamptz);

-- name: FilingOfDraft :one
SELECT number, repo, title, status, reason, issue, dropped, user_id, submitted_at
FROM github_filings
WHERE guild_id = $1 AND user_id = $2 AND draft_id = $3;

-- name: MemberFilings :many
-- The member's filings, newest first.
SELECT number, repo, title, status, reason, issue, dropped, user_id, submitted_at
FROM github_filings
WHERE guild_id = $1 AND user_id = $2
ORDER BY submitted_at DESC, number DESC
LIMIT sqlc.arg(max_rows);

-- name: SubmittedBy :many
-- When the member submitted since then, newest first.
SELECT submitted_at
FROM github_filings
WHERE guild_id = $1 AND user_id = $2 AND submitted_at > sqlc.arg(since)
ORDER BY submitted_at DESC
LIMIT sqlc.arg(max_rows);

-- name: RepeatOf :one
-- The first filing of the same text sent or retried since then that has not ended without an issue.
SELECT number, repo, title, status, reason, issue, dropped, user_id, submitted_at
FROM github_filings
WHERE guild_id = $1 AND coalesce(retried_at, submitted_at) > sqlc.arg(since)::timestamptz AND repeat_hash = $2 AND status NOT IN ('failed', 'expired', 'rejected')
ORDER BY submitted_at, number
LIMIT 1;

-- name: KnownIssues :many
-- What the bot knows of issues filed in the repository: of those among numbers, and of those other members
-- filed since then under the same title, open ones first. A deleted member's issue has no title left, which
-- is no other's. Closed is as the index has it, unless the bot closed the issue after what the index saw.
SELECT f.issue::integer AS issue, f.title,
       (f.user_id <> $3 AND f.submitted_at > sqlc.arg(since) AND f.removed_at IS NULL AND f.title <> '' AND lower(f.title) = lower(sqlc.arg(title)::text))::boolean AS same_title,
       (f.removed_at IS NOT NULL)::boolean AS removed,
       (CASE WHEN i.updated_at > coalesce(f.closed_at, '-infinity') THEN i.state = 'closed' ELSE f.closed_at IS NOT NULL END)::boolean AS closed,
       coalesce(i.state_reason, '') AS reason
FROM github_filings f
LEFT JOIN github_repos r ON r.guild_id = f.guild_id AND r.repo_id = f.repo_id
LEFT JOIN github_items i ON i.guild_id = r.guild_id AND i.repo = r.repo AND i.number = f.issue
WHERE f.guild_id = $1 AND f.repo_id = $2 AND f.status = 'filed'
  AND (f.issue = ANY(sqlc.arg(numbers)::integer[])
    OR f.user_id <> $3 AND f.submitted_at > sqlc.arg(since) AND f.removed_at IS NULL AND f.title <> '' AND lower(f.title) = lower(sqlc.arg(title)::text))
ORDER BY f.issue = ANY(sqlc.arg(numbers)::integer[]) DESC, closed, f.submitted_at DESC
LIMIT sqlc.arg(max_rows);

-- name: CountOpen :one
-- What waits: how many, and since when the first of them.
SELECT count(*), coalesce(min(coalesce(retried_at, submitted_at)), 'epoch')::timestamptz AS oldest
FROM github_filings
WHERE guild_id = $1 AND finished_at IS NULL;

-- name: CountOutcomes :one
-- Of what ended since then: how many failed, and how many are without a label of their form where the account's role
-- is one of no_labels now.
SELECT count(*) FILTER (WHERE f.status = 'failed') AS failed,
       count(*) FILTER (WHERE f.dropped <> '{}' AND t.role = ANY(sqlc.arg(no_labels)::text[])) AS unlabelled
FROM github_filings f
LEFT JOIN github_filing_targets t ON t.guild_id = f.guild_id AND t.repo_id = f.repo_id
WHERE f.guild_id = $1 AND f.finished_at > sqlc.arg(since)::timestamptz;

-- name: PublishedSince :many
-- When requests that did or may have created an issue were made since then, newest first.
SELECT attempt_at::timestamptz AS attempt_at
FROM github_filings
WHERE guild_id = $1 AND attempt_at > sqlc.arg(since)::timestamptz AND status IN ('filed', 'sending', 'unclear')
ORDER BY attempt_at DESC
LIMIT sqlc.arg(max_rows);

-- name: Interrupted :execrows
-- Filings whose request was running when the bot stopped: nobody knows how it ended.
UPDATE github_filings
SET status = 'unclear', looks = 0, next_at = attempt_at + interval '15 seconds'
WHERE guild_id = $1 AND status = 'sending';

-- name: NextQueued :one
-- The filing to send now. body is only NULL on one that ended.
SELECT number, user_id, repo_id, file, account_id, title, body::text AS body, labels, assignees, issue_type, attempts
FROM github_filings
WHERE guild_id = $1 AND status = 'queued' AND next_at <= sqlc.arg(now)
ORDER BY number
LIMIT 1;

-- name: NextUnclear :one
-- The filing to look for now.
SELECT number, repo_id, account_id, labels, mark, attempts, resent, attempt_at::timestamptz AS attempt_at, search_from::timestamptz AS search_from, looks
FROM github_filings
WHERE guild_id = $1 AND status = 'unclear' AND next_at <= sqlc.arg(now)
ORDER BY next_at, number
LIMIT 1;

-- name: NextDue :one
SELECT min(next_at)::timestamptz AS next_at
FROM github_filings
WHERE guild_id = $1 AND status = $2
HAVING min(next_at) IS NOT NULL;

-- name: StartSending :execrows
UPDATE github_filings
SET status = 'sending', reason = '', attempts = attempts + 1, attempt_at = sqlc.arg(now)::timestamptz,
    search_from = LEAST(search_from, sqlc.arg(search_from)::timestamptz), looks = 0
WHERE guild_id = $1 AND number = $2 AND status = 'queued' AND attempts = $3;

-- name: Requeue :execrows
-- Nothing was created: it waits until next_at for reason.
UPDATE github_filings
SET status = 'queued', reason = $5, next_at = $6
WHERE guild_id = $1 AND number = $2 AND status = $3 AND attempts = $4;

-- name: HoldAll :exec
-- Everything queued waits for the same reason.
UPDATE github_filings
SET reason = $2
WHERE guild_id = $1 AND status = 'queued' AND reason <> $2;

-- name: HoldRepository :exec
-- What is queued for one repository waits until next_at.
UPDATE github_filings
SET reason = $3, next_at = sqlc.arg(next_at)::timestamptz
WHERE guild_id = $1 AND repo_id = $2 AND status = 'queued' AND next_at < sqlc.arg(next_at)::timestamptz;

-- name: MarkUnclear :execrows
UPDATE github_filings
SET status = 'unclear', looks = 0, next_at = $4
WHERE guild_id = $1 AND number = $2 AND status = 'sending' AND attempts = $3;

-- name: Looked :execrows
-- A read that did not find the issue (looks counts it), or that failed.
UPDATE github_filings
SET looks = $4, next_at = $5
WHERE guild_id = $1 AND number = $2 AND status = 'unclear' AND attempts = $3;

-- name: Resend :execrows
UPDATE github_filings
SET status = 'queued', reason = '', resent = true, next_at = $4
WHERE guild_id = $1 AND number = $2 AND status = 'unclear' AND attempts = $3 AND NOT resent;

-- name: FinishFiled :execrows
UPDATE github_filings
SET status = 'filed', reason = '', issue = sqlc.arg(issue)::integer, dropped = $5, finished_at = sqlc.arg(now)::timestamptz
WHERE guild_id = $1 AND number = $2 AND status = $3 AND attempts = $4;

-- name: FinishFailed :execrows
UPDATE github_filings
SET status = 'failed', reason = $5, finished_at = sqlc.arg(now)::timestamptz
WHERE guild_id = $1 AND number = $2 AND status = $3 AND attempts = $4;

-- name: RejectFiling :execrows
-- A queued one whose member may no longer file.
UPDATE github_filings
SET status = 'rejected', reason = $4, finished_at = sqlc.arg(now)::timestamptz
WHERE guild_id = $1 AND number = $2 AND status = 'queued' AND attempts = $3;

-- name: RejectMember :execrows
-- Everything the member has in the queue. What may be on GitHub already isn't touched.
UPDATE github_filings
SET status = 'rejected', reason = $3, finished_at = sqlc.arg(now)::timestamptz
WHERE guild_id = $1 AND user_id = $2 AND status = 'queued';

-- name: ExpireFilings :execrows
-- One whose issue may exist ends as failed: nobody could tell for that long.
UPDATE github_filings
SET status = CASE status WHEN 'unclear' THEN 'failed' ELSE 'expired' END,
    reason = CASE status WHEN 'unclear' THEN 'unclear' ELSE reason END, finished_at = sqlc.arg(now)::timestamptz
WHERE guild_id = $1 AND status IN ('queued', 'unclear') AND coalesce(retried_at, submitted_at) <= sqlc.arg(before)::timestamptz;

-- name: DropBodies :exec
UPDATE github_filings
SET body = NULL
WHERE guild_id = $1 AND body IS NOT NULL AND finished_at <= sqlc.arg(before)::timestamptz;

-- name: IssueTaken :one
SELECT EXISTS (SELECT FROM github_filings WHERE guild_id = $1 AND repo_id = $2 AND issue = sqlc.arg(issue)::integer);

-- name: Untold :many
-- Ended filings the member or the mod log is to hear of now.
SELECT number, repo, title, status, reason, issue, dropped, user_id, submitted_at, logged, tells, finished_at::timestamptz AS finished_at
FROM github_filings
WHERE guild_id = $1 AND finished_at IS NOT NULL AND (told = '' OR NOT logged)
  AND (tell_at IS NULL OR tell_at <= sqlc.arg(now)::timestamptz)
ORDER BY number
LIMIT sqlc.arg(max_rows);

-- name: SetTold :exec
UPDATE github_filings
SET told = $3
WHERE guild_id = $1 AND number = $2 AND finished_at = sqlc.arg(finished)::timestamptz;

-- name: TellLater :exec
UPDATE github_filings
SET tells = $3, tell_at = sqlc.arg(tell_at)::timestamptz
WHERE guild_id = $1 AND number = $2 AND finished_at = sqlc.arg(finished)::timestamptz;

-- name: NextTell :one
SELECT min(tell_at)::timestamptz AS tell_at
FROM github_filings
WHERE guild_id = $1 AND finished_at IS NOT NULL AND (told = '' OR NOT logged)
HAVING min(tell_at) IS NOT NULL;

-- name: SetLogged :exec
UPDATE github_filings
SET logged = true
WHERE guild_id = $1 AND number = $2 AND finished_at = sqlc.arg(finished)::timestamptz;

-- name: Waiting :many
-- Why each of these filings waits; an unclear one is being looked for.
SELECT number, status, reason
FROM github_filings
WHERE guild_id = $1 AND number = ANY (sqlc.arg(numbers)::bigint[]) AND finished_at IS NULL AND (reason <> '' OR status = 'unclear');

-- name: FilingPage :many
-- The Issues page: the filings in one of statuses (NULL: any), of user_id and of form when given, the
-- newest first, before the number before when given.
SELECT number, user_id, repo, form, title, status, reason, issue, submitted_at, finished_at, closed_at, removed_at
FROM github_filings
WHERE guild_id = $1
  AND (sqlc.narg(statuses)::text[] IS NULL OR status = ANY (sqlc.narg(statuses)::text[]))
  AND (sqlc.narg(user_id)::bigint IS NULL OR user_id = sqlc.narg(user_id)::bigint)
  AND (sqlc.narg(form)::text IS NULL OR form = sqlc.narg(form)::text)
  AND (sqlc.narg(before)::bigint IS NULL OR number < sqlc.narg(before)::bigint)
ORDER BY number DESC
LIMIT sqlc.arg(max_rows);

-- name: FilingForms :many
-- The forms filings were made with, for the page's filter.
SELECT DISTINCT form
FROM github_filings
WHERE guild_id = $1
ORDER BY form
LIMIT sqlc.arg(max_rows);

-- name: GetFiling :one
SELECT number, user_id, repo_id, repo, form, account_id, title, body, labels, dropped, mark, status, reason, issue, submitted_at,
       finished_at, retried_at, retried_by, closed_at, closed_by, comment, removed_at, removed_by
FROM github_filings
WHERE guild_id = $1 AND number = $2;

-- name: CloseFiling :execrows
-- Its issue is closed; comment 'unclear': one is about to be posted.
UPDATE github_filings
SET closed_at = sqlc.arg(now)::timestamptz, closed_by = sqlc.arg(closed_by)::bigint, comment = $3
WHERE guild_id = $1 AND number = $2 AND status = 'filed' AND closed_at IS NULL;

-- name: SetComment :exec
UPDATE github_filings
SET comment = $3
WHERE guild_id = $1 AND number = $2;

-- name: RemoveFiling :execrows
-- Its text is off GitHub's page and goes here too. The issue is closed with it.
UPDATE github_filings
SET removed_at = sqlc.arg(now)::timestamptz, removed_by = sqlc.arg(removed_by)::bigint, title = $3, body = NULL,
    closed_at = coalesce(closed_at, sqlc.arg(now)::timestamptz), closed_by = coalesce(closed_by, sqlc.arg(removed_by)::bigint)
WHERE guild_id = $1 AND number = $2 AND status = 'filed' AND removed_at IS NULL;

-- name: RetryFiling :execrows
-- A failed one starts over, told and logged anew: queued for the account now connected, or, when its
-- issue may exist, looked for as by the account of then.
UPDATE github_filings f
SET status = CASE f.reason WHEN 'unclear' THEN 'unclear' ELSE 'queued' END,
    account_id = CASE f.reason WHEN 'unclear' THEN f.account_id ELSE sqlc.arg(account_id)::bigint END,
    reason = '', looks = 0, resent = false, next_at = sqlc.arg(now)::timestamptz, finished_at = NULL,
    retried_at = sqlc.arg(now)::timestamptz, retried_by = sqlc.arg(retried_by)::bigint, told = '', tells = 0, tell_at = NULL, logged = false
WHERE f.guild_id = $1 AND f.number = $2 AND f.status = 'failed' AND f.body IS NOT NULL;

-- name: SameTextFiled :one
-- Whether the text of the filing was submitted again, or another filing of it retried, since then or
-- since the filing itself, and not without an issue.
SELECT EXISTS (
    SELECT
    FROM github_filings f
    JOIN github_filings o ON o.guild_id = f.guild_id AND o.repeat_hash = f.repeat_hash AND o.number <> f.number
    WHERE f.guild_id = $1 AND f.number = $2 AND coalesce(o.retried_at, o.submitted_at) > LEAST(sqlc.arg(since)::timestamptz, f.submitted_at) AND o.status NOT IN ('failed', 'expired', 'rejected'));

-- name: CountFixed :one
-- How many issues the member filed a merged change closed. One staff removed doesn't count.
SELECT count(*)
FROM github_filings
WHERE guild_id = $1 AND user_id = $2 AND fixed_at IS NOT NULL AND removed_at IS NULL;

-- name: ForgetReopened :exec
-- Filed issues the index has as open again, or as closed for another reason, are not fixed. One the index
-- doesn't hold keeps what it had.
UPDATE github_filings f
SET fixed_at = NULL, closing_asked = NULL
FROM github_repos r
JOIN github_items i ON i.guild_id = r.guild_id AND i.repo = r.repo
WHERE f.guild_id = $1 AND f.closing_asked IS NOT NULL AND r.guild_id = f.guild_id AND r.repo_id = f.repo_id
  AND r.state IN ('ok', 'renamed') AND i.number = f.issue AND NOT (i.state = 'closed' AND i.state_reason = 'completed');

-- name: UnaskedClosings :many
-- Filed issues closed as completed whose closing GitHub wasn't asked about: repository after_repo's after all
-- others', a repository's together, its newest closing first. Without the repositories skip_repos and the filings skip_numbers.
SELECT f.number, f.issue::integer AS issue, f.repo_id, coalesce(nullif(r.full_name, ''), r.repo)::text AS repo,
       i.closed_at::timestamptz AS closed_at
FROM github_filings f
JOIN github_repos r ON r.guild_id = f.guild_id AND r.repo_id = f.repo_id AND r.state IN ('ok', 'renamed')
JOIN github_items i ON i.guild_id = r.guild_id AND i.repo = r.repo AND i.number = f.issue
WHERE f.guild_id = $1 AND f.status = 'filed' AND f.removed_at IS NULL AND f.user_id <> 0
  AND i.state = 'closed' AND i.state_reason = 'completed' AND i.closed_at IS NOT NULL
  AND f.closing_asked IS DISTINCT FROM i.closed_at
  AND f.repo_id <> ALL(sqlc.arg(skip_repos)::bigint[]) AND f.number <> ALL(sqlc.arg(skip_numbers)::bigint[])
ORDER BY f.repo_id > sqlc.arg(after_repo)::bigint DESC, f.repo_id, i.closed_at DESC, f.number
LIMIT sqlc.arg(max_rows);

-- name: SetClosings :exec
-- What closed the filings numbers[i] at closings[i]. One whose member's data was deleted meanwhile stays as it is.
UPDATE github_filings f
SET closing_asked = b.closing, fixed_at = CASE WHEN c.fixed THEN b.closing END
FROM unnest(sqlc.arg(numbers)::bigint[]) WITH ORDINALITY AS a (number, n)
JOIN unnest(sqlc.arg(closings)::timestamptz[]) WITH ORDINALITY AS b (closing, n) ON b.n = a.n
JOIN unnest(sqlc.arg(fixed)::boolean[]) WITH ORDINALITY AS c (fixed, n) ON c.n = a.n
WHERE f.guild_id = $1 AND f.number = a.number AND f.user_id <> 0;

-- name: IsBlocked :one
SELECT EXISTS (
    SELECT FROM github_filing_blocks
    WHERE guild_id = $1 AND user_id = $2 AND (until IS NULL OR until > sqlc.arg(now)::timestamptz));

-- name: PutBlock :exec
INSERT INTO github_filing_blocks (guild_id, user_id, until, reason, blocked_by, blocked_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (guild_id, user_id) DO UPDATE
SET until = EXCLUDED.until, reason = EXCLUDED.reason, blocked_by = EXCLUDED.blocked_by, blocked_at = EXCLUDED.blocked_at;

-- name: DeleteBlock :execrows
DELETE FROM github_filing_blocks
WHERE guild_id = $1 AND user_id = $2;

-- name: PurgeBlocks :exec
DELETE FROM github_filing_blocks
WHERE guild_id = $1 AND until <= sqlc.arg(now)::timestamptz;

-- name: BlockPage :many
-- The blocks in force, of user_id when given, the newest first, before the position when given.
SELECT user_id, until, reason, blocked_by, blocked_at
FROM github_filing_blocks
WHERE guild_id = $1 AND (until IS NULL OR until > sqlc.arg(now)::timestamptz)
  AND (sqlc.narg(user_id)::bigint IS NULL OR user_id = sqlc.narg(user_id)::bigint)
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (blocked_at, user_id) < (sqlc.narg(before_at)::timestamptz, sqlc.arg(before_user)::bigint))
ORDER BY blocked_at DESC, user_id DESC
LIMIT sqlc.arg(max_rows);

-- name: DeleteMemberDrafts :exec
DELETE FROM github_drafts WHERE user_id = sqlc.arg(user_id);

-- name: DeleteMemberUnfiled :exec
DELETE FROM github_filings WHERE user_id = sqlc.arg(user_id) AND status <> 'filed';

-- name: BlankMemberFiled :exec
-- An issue on GitHub keeps its row, by which the bot knows it as its own, without the member: nobody
-- is told of it any more.
UPDATE github_filings
SET user_id = 0, title = '', body = NULL, repeat_hash = '', told = CASE told WHEN '' THEN 'failed' ELSE told END,
    tell_at = NULL, logged = true, fixed_at = NULL, closing_asked = NULL
WHERE user_id = sqlc.arg(user_id);

-- name: DeleteMemberBlocks :exec
DELETE FROM github_filing_blocks WHERE user_id = sqlc.arg(user_id);
