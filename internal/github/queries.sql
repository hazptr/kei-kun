-- name: ListRepos :many
SELECT repo, repo_id, full_name, state, state_since, checked_at, backfill_cursor, backfill_pages, backfill_capped,
       backfill_restarted, since, etag, next_at, failures, last_error
FROM github_repos
WHERE guild_id = $1;

-- name: AddRepos :exec
-- A new repository has never been checked: its check is due at once.
INSERT INTO github_repos (guild_id, repo)
SELECT $1, unnest(sqlc.arg(repos)::text[])
ON CONFLICT DO NOTHING;

-- name: DeleteReposExcept :many
-- Deleting a repository deletes its items and hint rows (ON DELETE CASCADE).
DELETE FROM github_repos
WHERE guild_id = $1 AND NOT (repo = ANY(sqlc.arg(keep)::text[]))
RETURNING repo;

-- name: UpdateRepo :exec
UPDATE github_repos
SET repo_id = $3, full_name = $4, state = $5, state_since = $6, checked_at = $7, backfill_cursor = $8,
    backfill_pages = $9, backfill_capped = $10, backfill_restarted = $11, since = $12, etag = $13, next_at = $14,
    failures = $15, last_error = $16
WHERE guild_id = $1 AND repo = $2;

-- name: UpsertItems :execrows
-- Items as listed, given as a JSON array of objects. An item equal to the stored one writes
-- nothing, so the boundary item each incremental page repeats costs no row version.
INSERT INTO github_items (guild_id, repo, number, is_pr, title, form_value, state, state_reason, merged, draft,
                          author, labels, comments, created_at, updated_at, closed_at)
SELECT sqlc.arg(guild_id), sqlc.arg(repo), i.number, i.is_pr, i.title, i.form_value, i.state, i.state_reason,
       i.merged, i.draft, i.author, i.labels, i.comments, i.created_at, i.updated_at, i.closed_at
FROM jsonb_to_recordset(sqlc.arg(items)::jsonb)
    AS i (number int, is_pr boolean, title text, form_value text, state text, state_reason text, merged boolean,
          draft boolean, author text, labels text[], comments int, created_at timestamptz,
          updated_at timestamptz, closed_at timestamptz)
ON CONFLICT (guild_id, repo, number) DO UPDATE SET
    is_pr = EXCLUDED.is_pr,
    title = EXCLUDED.title,
    form_value = EXCLUDED.form_value,
    state = EXCLUDED.state,
    state_reason = EXCLUDED.state_reason,
    merged = EXCLUDED.merged,
    draft = EXCLUDED.draft,
    author = EXCLUDED.author,
    labels = EXCLUDED.labels,
    comments = EXCLUDED.comments,
    created_at = EXCLUDED.created_at,
    updated_at = EXCLUDED.updated_at,
    closed_at = EXCLUDED.closed_at
WHERE (github_items.is_pr, github_items.title, github_items.form_value, github_items.state,
       github_items.state_reason, github_items.merged, github_items.draft, github_items.author,
       github_items.labels, github_items.comments, github_items.created_at, github_items.updated_at,
       github_items.closed_at)
    IS DISTINCT FROM
      (EXCLUDED.is_pr, EXCLUDED.title, EXCLUDED.form_value, EXCLUDED.state, EXCLUDED.state_reason,
       EXCLUDED.merged, EXCLUDED.draft, EXCLUDED.author, EXCLUDED.labels, EXCLUDED.comments,
       EXCLUDED.created_at, EXCLUDED.updated_at, EXCLUDED.closed_at);

-- name: DeleteItems :execrows
DELETE FROM github_items WHERE guild_id = $1 AND repo = $2;

-- name: DeleteRepoHints :exec
DELETE FROM github_hint_threads WHERE guild_id = $1 AND repo = $2;

-- name: PurgeHintThreads :execrows
DELETE FROM github_hint_threads WHERE guild_id = $1 AND hinted_at < sqlc.arg(cutoff)::timestamptz;

-- name: PurgeHintDismissals :execrows
DELETE FROM github_hint_dismissals WHERE guild_id = $1 AND dismissed_at < sqlc.arg(cutoff)::timestamptz;

-- name: CountItems :many
SELECT repo, count(*) AS items
FROM github_items
WHERE guild_id = $1
GROUP BY repo;

-- name: GetItem :one
-- One item of a repository whose state uses its rows, with the repository's full_name as the
-- check stored it (links and names are built from it, ADR 0011 §6).
SELECT r.full_name, i.number, i.is_pr, i.title, i.form_value, i.state, i.state_reason, i.merged, i.draft,
       i.author, i.labels, i.comments, i.created_at, i.updated_at, i.closed_at
FROM github_items i
JOIN github_repos r ON r.guild_id = i.guild_id AND r.repo = i.repo
WHERE i.guild_id = $1 AND i.repo = $2 AND i.number = $3
  AND r.state IN ('ok', 'renamed');

-- name: PrefixQuery :one
-- The text-search query of /issue search's words (ADR 0011 §7): each word of query, as the
-- 'simple' configuration splits and folds it, matched as a prefix, all of them required; '' when
-- query has no word. Quoted for tsquery input: a quote doubled, a backslash escaped.
SELECT coalesce(string_agg('''' || replace(replace(lexeme, '\', '\\'), '''', '''''') || ''':*', ' & '), '')::text
FROM unnest(to_tsvector('simple', sqlc.arg(query)::text));

-- name: SearchItems :many
-- Items of a repository in one of states whose title has every word of query (PrefixQuery's),
-- skip excepted, newest updated first.
SELECT number, is_pr, title, state, state_reason, merged, draft, author, labels, comments, created_at, updated_at,
       closed_at
FROM github_items
WHERE guild_id = $1 AND repo = $2 AND state = ANY(sqlc.arg(states)::text[]) AND number <> sqlc.arg(skip)
  AND title_tsv @@ sqlc.arg(query)::text::tsquery
ORDER BY updated_at DESC, number DESC
LIMIT sqlc.arg(max_rows);

-- name: CountSearchItems :one
SELECT count(*)
FROM github_items
WHERE guild_id = $1 AND repo = $2 AND state = ANY(sqlc.arg(states)::text[]) AND number <> sqlc.arg(skip)
  AND title_tsv @@ sqlc.arg(query)::text::tsquery;

-- name: RecentItems :many
-- Items of a repository in one of states, skip excepted, newest updated first: a search without
-- words.
SELECT number, is_pr, title, state, state_reason, merged, draft, author, labels, comments, created_at, updated_at,
       closed_at
FROM github_items
WHERE guild_id = $1 AND repo = $2 AND state = ANY(sqlc.arg(states)::text[]) AND number <> sqlc.arg(skip)
ORDER BY updated_at DESC, number DESC
LIMIT sqlc.arg(max_rows);

-- name: CountRecentItems :one
SELECT count(*)
FROM github_items
WHERE guild_id = $1 AND repo = $2 AND state = ANY(sqlc.arg(states)::text[]) AND number <> sqlc.arg(skip);
