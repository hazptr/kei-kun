-- name: ListRepos :many
SELECT repo, repo_id, full_name, state, state_since, checked_at, backfill_cursor, backfill_pages, backfill_capped,
       backfill_restarted, since, etag, form_fields, resynced_at, next_at, failures, last_error
FROM github_repos
WHERE guild_id = $1;

-- name: RenameRepo :execrows
-- A removed repository's row taken over by its new key: its items and hint rows follow (ON UPDATE
-- CASCADE), and the key now names the repository as GitHub does, so its state is ok. checked_at is
-- cleared: the next run checks the new key.
UPDATE github_repos
SET repo = sqlc.arg(new_repo), state = 'ok', state_since = sqlc.arg(now)::timestamptz, checked_at = NULL
WHERE guild_id = $1 AND repo = sqlc.arg(old_repo) AND state = 'renamed';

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
    backfill_pages = $9, backfill_capped = $10, backfill_restarted = $11, since = $12, etag = $13, form_fields = $14,
    resynced_at = $15, next_at = $16, failures = $17, last_error = $18
WHERE guild_id = $1 AND repo = $2;

-- name: UpsertItems :one
-- Items as listed, given as a JSON array of objects, for the repository with GitHub ID repo_id
-- (NULL before the check stored one): a writer that read the row before its ID changed (a live
-- lookup in flight across a recreated repository) writes nothing. An item equal to the stored one
-- writes nothing, so the boundary item each incremental page repeats costs no row version; an
-- item older than the stored one writes nothing either, so a slower writer (a live lookup, a
-- resync page) can't undo a newer update. Equal timestamps still write, for a form-field re-parse.
-- open_changed counts the written issues (not pull requests) that are open or were: what the
-- catalog map lists (ADR 0011 §8). old reads the rows as they were before the insert (every
-- part of the statement sees one snapshot). A row another writer commits after that snapshot
-- and before the insert (a live lookup and a sync page on one item) is missing from old, so a
-- close over it can go uncounted; the catalog's 10-minute rebuild picks it up.
WITH old AS (
    SELECT o.number, o.state
    FROM github_items o
    WHERE o.guild_id = sqlc.arg(guild_id) AND o.repo = sqlc.arg(repo)
      AND o.number IN (SELECT (e ->> 'number')::int FROM jsonb_array_elements(sqlc.arg(items)::jsonb) AS e)
), written AS (
INSERT INTO github_items (guild_id, repo, number, is_pr, title, form_value, state, state_reason, merged, draft,
                          author, labels, comments, created_at, updated_at, closed_at)
SELECT sqlc.arg(guild_id), sqlc.arg(repo), i.number, i.is_pr, i.title, i.form_value, i.state, i.state_reason,
       i.merged, i.draft, i.author, i.labels, i.comments, i.created_at, i.updated_at, i.closed_at
FROM jsonb_to_recordset(sqlc.arg(items)::jsonb)
    AS i (number int, is_pr boolean, title text, form_value text, state text, state_reason text, merged boolean,
          draft boolean, author text, labels text[], comments int, created_at timestamptz,
          updated_at timestamptz, closed_at timestamptz)
WHERE EXISTS (SELECT 1 FROM github_repos r
              WHERE r.guild_id = sqlc.arg(guild_id) AND r.repo = sqlc.arg(repo)
                AND r.repo_id IS NOT DISTINCT FROM sqlc.narg(repo_id)::bigint)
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
       EXCLUDED.created_at, EXCLUDED.updated_at, EXCLUDED.closed_at)
  AND EXCLUDED.updated_at >= github_items.updated_at
RETURNING number, is_pr, state
)
SELECT count(*) FILTER (WHERE NOT w.is_pr AND (w.state = 'open' OR o.state = 'open'))::int AS open_changed
FROM written w
LEFT JOIN old o ON o.number = w.number;

-- name: DeleteItem :exec
DELETE FROM github_items WHERE guild_id = $1 AND repo = $2 AND number = $3;

-- name: StaleOpenItems :many
-- The open items an open resync started at started_at may not have listed: stored as open and not
-- updated since it started. The caller leaves out the numbers it listed.
SELECT number
FROM github_items
WHERE guild_id = $1 AND repo = $2 AND state = 'open' AND updated_at < sqlc.arg(started_at)::timestamptz
ORDER BY number;

-- name: LookupRepo :one
-- What a live lookup decides on: the repository's row and the highest number its index holds.
SELECT r.repo_id, r.full_name, r.state, r.backfill_cursor, r.backfill_pages, r.backfill_capped, r.backfill_restarted,
       r.since, coalesce((SELECT max(i.number) FROM github_items i WHERE i.guild_id = r.guild_id AND i.repo = r.repo), 0)::int AS highest
FROM github_repos r
WHERE r.guild_id = $1 AND r.repo = $2;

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

-- name: OpenIssuesAfter :many
-- The open issues (not pull requests) of repo numbered above after, by number, at most max_rows:
-- a page of what the catalog job maps (ADR 0011 §8).
SELECT number, title, form_value, labels, updated_at
FROM github_items
WHERE guild_id = $1 AND repo = $2 AND state = 'open' AND NOT is_pr AND number > sqlc.arg(after)
ORDER BY number
LIMIT sqlc.arg(max_rows);

-- name: HintThread :one
-- What a thread's stored hint limits decide on (ADR 0011 §9): whether it was dismissed, the
-- extensions hinted in it, and how many hints it got.
SELECT EXISTS (SELECT 1 FROM github_hint_dismissals d WHERE d.guild_id = $1 AND d.thread_id = $2) AS dismissed,
       coalesce((SELECT array_agg(t.pkg ORDER BY t.pkg) FROM github_hint_threads t
                 WHERE t.guild_id = $1 AND t.thread_id = $2), '{}')::text[] AS pkgs,
       (SELECT count(DISTINCT t.message_id) FROM github_hint_threads t
        WHERE t.guild_id = $1 AND t.thread_id = $2)::int AS hints;

-- name: AddHintThreads :exec
-- A hint sent in a thread, one row per extension it named (pkgs[i] shown from repos[i]). A
-- repository removed meanwhile gets no row; an extension hinted already keeps its row.
INSERT INTO github_hint_threads (guild_id, thread_id, pkg, hinted_at, message_id, repo)
SELECT $1, $2, p.pkg, sqlc.arg(hinted_at)::timestamptz, sqlc.arg(message_id)::bigint, q.repo
FROM unnest(sqlc.arg(pkgs)::text[]) WITH ORDINALITY AS p (pkg, n)
JOIN unnest(sqlc.arg(repos)::text[]) WITH ORDINALITY AS q (repo, n) ON q.n = p.n
JOIN github_repos r ON r.guild_id = $1 AND r.repo = q.repo
ON CONFLICT DO NOTHING;

-- name: AddHintDismissal :exec
-- A thread where a hint was dismissed (ADR 0011 §9): no more hints there. The first dismissal
-- stays.
INSERT INTO github_hint_dismissals (guild_id, thread_id, dismissed_at, dismissed_by)
VALUES ($1, $2, sqlc.arg(dismissed_at)::timestamptz, sqlc.arg(dismissed_by)::bigint)
ON CONFLICT DO NOTHING;

-- name: SimilarItems :many
-- Issues, open or closed after then, whose title has at least half of the words of title (of three
-- letters and more), the most shared words first.
WITH words AS (
    SELECT array_agg(lexeme) AS list,
           string_agg('''' || replace(replace(lexeme, '\', '\\'), '''', '''''') || '''', ' | ')::tsquery AS query
    FROM unnest(to_tsvector('simple', sqlc.arg(title)::text))
    WHERE length(lexeme) >= 3
)
SELECT i.number, i.title, i.state
FROM github_items i, words w
WHERE i.guild_id = $1 AND i.repo = $2 AND NOT i.is_pr AND i.title_tsv @@ w.query
  AND (i.state = 'open' OR i.closed_at > sqlc.arg(closed_after)::timestamptz)
  AND 2 * cardinality(ARRAY(SELECT unnest(tsvector_to_array(i.title_tsv)) INTERSECT SELECT unnest(w.list))) >= cardinality(w.list)
ORDER BY cardinality(ARRAY(SELECT unnest(tsvector_to_array(i.title_tsv)) INTERSECT SELECT unnest(w.list))) DESC,
         ts_rank(i.title_tsv, w.query) DESC, i.updated_at DESC, i.number DESC
LIMIT sqlc.arg(max_rows);
