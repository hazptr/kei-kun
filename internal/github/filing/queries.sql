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

-- name: DeleteAccount :execrows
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
