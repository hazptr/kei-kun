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

-- name: FixedIssues :many
-- The issues (not pull requests) of repo closed as completed after cutoff, the newest closing first, at
-- most max_rows. An issue is updated when it is closed: updated_at only lets the index narrow them.
SELECT number, title, form_value, labels, closed_at
FROM github_items
WHERE guild_id = $1 AND repo = $2 AND state = 'closed' AND state_reason = 'completed' AND NOT is_pr
  AND closed_at > sqlc.arg(cutoff)::timestamptz AND updated_at > sqlc.arg(cutoff)::timestamptz
ORDER BY closed_at DESC, number DESC
LIMIT sqlc.arg(max_rows);

-- name: HintThread :one
-- What a thread's stored hint limits decide on (ADR 0011 §9): whether it was dismissed, the
-- extensions hinted in it, and how many hints it got; of both, those with an open issue.
SELECT EXISTS (SELECT 1 FROM github_hint_dismissals d WHERE d.guild_id = $1 AND d.thread_id = $2) AS dismissed,
       coalesce((SELECT array_agg(t.pkg ORDER BY t.pkg) FROM github_hint_threads t
                 WHERE t.guild_id = $1 AND t.thread_id = $2), '{}')::text[] AS pkgs,
       coalesce((SELECT array_agg(t.pkg ORDER BY t.pkg) FROM github_hint_threads t
                 WHERE t.guild_id = $1 AND t.thread_id = $2 AND t.open), '{}')::text[] AS open_pkgs,
       (SELECT count(DISTINCT t.message_id) FROM github_hint_threads t
        WHERE t.guild_id = $1 AND t.thread_id = $2)::int AS hints,
       (SELECT count(DISTINCT t.message_id) FROM github_hint_threads t
        WHERE t.guild_id = $1 AND t.thread_id = $2 AND t.open)::int AS open_hints;

-- name: AddHintThreads :exec
-- A hint sent in a thread, one row per extension it named (pkgs[i] shown from repos[i], opens[i] with an
-- open issue). A repository removed meanwhile gets no row; an extension hinted already keeps its row.
INSERT INTO github_hint_threads (guild_id, thread_id, pkg, open, hinted_at, message_id, repo)
SELECT $1, $2, p.pkg, o.open, sqlc.arg(hinted_at)::timestamptz, sqlc.arg(message_id)::bigint, q.repo
FROM unnest(sqlc.arg(pkgs)::text[]) WITH ORDINALITY AS p (pkg, n)
JOIN unnest(sqlc.arg(repos)::text[]) WITH ORDINALITY AS q (repo, n) ON q.n = p.n
JOIN unnest(sqlc.arg(opens)::boolean[]) WITH ORDINALITY AS o (open, n) ON o.n = p.n
JOIN github_repos r ON r.guild_id = $1 AND r.repo = q.repo
ON CONFLICT DO NOTHING;

-- name: AddHintDismissal :exec
-- A thread where a hint was dismissed (ADR 0011 §9): no more hints there. The first dismissal
-- stays.
INSERT INTO github_hint_dismissals (guild_id, thread_id, dismissed_at, dismissed_by)
VALUES ($1, $2, sqlc.arg(dismissed_at)::timestamptz, sqlc.arg(dismissed_by)::bigint)
ON CONFLICT DO NOTHING;

-- name: SimilarItems :many
-- Issues, open or (with closed_after) closed after then, whose title has at least half of the words of
-- title (of three letters and more), and the open ones among same. Open ones come first: of those the
-- ones among same with same_first, else the title's matches; then the most shared words.
WITH words AS (
    SELECT array_agg(lexeme) AS list,
           string_agg('''' || replace(replace(lexeme, '\', '\\'), '''', '''''') || '''', ' | ')::tsquery AS query
    FROM unnest(to_tsvector('simple', sqlc.arg(title)::text))
    WHERE length(lexeme) >= 3
)
SELECT i.number, i.title, i.state, i.state_reason
FROM github_items i, words w
WHERE i.guild_id = $1 AND i.repo = $2 AND NOT i.is_pr
  AND (i.state = 'open' OR i.closed_at > sqlc.narg(closed_after)::timestamptz)
  AND (i.state = 'open' AND i.number = ANY(sqlc.arg(same)::integer[])
    OR i.title_tsv @@ w.query
      AND 2 * cardinality(ARRAY(SELECT unnest(tsvector_to_array(i.title_tsv)) INTERSECT SELECT unnest(w.list))) >= cardinality(w.list))
ORDER BY i.state = 'open' DESC, CASE WHEN sqlc.arg(same_first)::boolean THEN i.number = ANY(sqlc.arg(same)::integer[])
              ELSE 2 * cardinality(ARRAY(SELECT unnest(tsvector_to_array(i.title_tsv)) INTERSECT SELECT unnest(w.list))) >= cardinality(w.list) END DESC,
         cardinality(ARRAY(SELECT unnest(tsvector_to_array(i.title_tsv)) INTERSECT SELECT unnest(w.list))) DESC,
         ts_rank(i.title_tsv, w.query) DESC, i.updated_at DESC, i.number DESC
LIMIT sqlc.arg(max_rows);

-- Fixed replies (ADR 0027). A mention is due once its issue's fix is published, unless the channel
-- began to wait only after that or was told about this closing already.

-- name: AddMention :execrows
-- A message naming an issue: stored when the item is an issue, open or closed after cutoff, of a
-- repository whose rows are in use. A channel whose messages were all deleted begins to wait anew.
WITH mention AS (
    INSERT INTO github_mentions AS m (guild_id, repo, number, channel_id, created_at, mentioned_at)
    SELECT i.guild_id, i.repo, i.number, sqlc.arg(channel_id)::bigint, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz
    FROM github_items i
    JOIN github_repos r ON r.guild_id = i.guild_id AND r.repo = i.repo
    WHERE i.guild_id = sqlc.arg(guild_id) AND i.repo = sqlc.arg(repo) AND i.number = sqlc.arg(number) AND NOT i.is_pr
      AND (i.state = 'open' OR i.closed_at > sqlc.arg(cutoff)::timestamptz) AND r.state IN ('ok', 'renamed')
    ON CONFLICT (guild_id, repo, number, channel_id) DO UPDATE SET
        created_at = CASE WHEN EXISTS (
            SELECT 1 FROM github_asks a
            WHERE a.guild_id = m.guild_id AND a.repo = m.repo AND a.number = m.number AND a.channel_id = m.channel_id)
            THEN m.created_at ELSE EXCLUDED.created_at END,
        mentioned_at = greatest(m.mentioned_at, EXCLUDED.mentioned_at)
    RETURNING m.guild_id, m.repo, m.number, m.channel_id
)
INSERT INTO github_asks (guild_id, repo, number, channel_id, message_id, asker_id, asked_at)
SELECT n.guild_id, n.repo, n.number, n.channel_id, sqlc.arg(message_id)::bigint, sqlc.narg(asker_id)::bigint, sqlc.arg(at)::timestamptz
FROM mention n
ON CONFLICT DO NOTHING;

-- name: TrimAsks :exec
-- Keeps the newest messages of a mention: as many with an asker as without one.
DELETE FROM github_asks a
USING (
    SELECT o.message_id, row_number() OVER (PARTITION BY o.asker_id IS NULL ORDER BY o.message_id DESC) AS n
    FROM github_asks o
    WHERE o.guild_id = $1 AND o.repo = $2 AND o.number = $3 AND o.channel_id = $4
) x
WHERE a.guild_id = $1 AND a.repo = $2 AND a.number = $3 AND a.channel_id = $4 AND a.message_id = x.message_id
  AND x.n > sqlc.arg(keep)::int;

-- name: ListAsks :many
-- The messages of a channel's mentions (repos[i], numbers[i]), the newest first.
SELECT a.repo, a.number, a.message_id, a.hint, a.asker_id, a.asked_at
FROM github_asks a
JOIN unnest(sqlc.arg(repos)::text[]) WITH ORDINALITY AS r (repo, n) ON r.repo = a.repo
JOIN unnest(sqlc.arg(numbers)::int[]) WITH ORDINALITY AS b (number, n) ON b.n = r.n AND b.number = a.number
WHERE a.guild_id = $1 AND a.channel_id = $2
ORDER BY a.message_id DESC, a.repo, a.number;

-- name: DeleteAsks :exec
-- The messages messages[i] of a channel no longer name the issues (repos[i], numbers[i]).
DELETE FROM github_asks a
USING unnest(sqlc.arg(repos)::text[]) WITH ORDINALITY AS r (repo, n)
JOIN unnest(sqlc.arg(numbers)::int[]) WITH ORDINALITY AS b (number, n) ON b.n = r.n
JOIN unnest(sqlc.arg(messages)::bigint[]) WITH ORDINALITY AS c (message, n) ON c.n = r.n
WHERE a.guild_id = $1 AND a.channel_id = $2 AND a.repo = r.repo AND a.number = b.number AND a.message_id = c.message;

-- name: AddHintMentions :exec
-- The issues (repos[i], numbers[i]) of a hint sent in a thread, where the thread doesn't wait yet.
WITH mention AS (
    INSERT INTO github_mentions (guild_id, repo, number, channel_id, created_at, mentioned_at)
    SELECT i.guild_id, i.repo, i.number, sqlc.arg(channel_id)::bigint, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz
    FROM unnest(sqlc.arg(repos)::text[]) WITH ORDINALITY AS a (repo, n)
    JOIN unnest(sqlc.arg(numbers)::int[]) WITH ORDINALITY AS b (number, n) ON b.n = a.n
    JOIN github_items i ON i.guild_id = sqlc.arg(guild_id) AND i.repo = a.repo AND i.number = b.number AND NOT i.is_pr
    ON CONFLICT DO NOTHING
    RETURNING guild_id, repo, number, channel_id
)
INSERT INTO github_asks (guild_id, repo, number, channel_id, message_id, hint, asked_at)
SELECT n.guild_id, n.repo, n.number, n.channel_id, sqlc.arg(hint_id)::bigint, true, sqlc.arg(at)::timestamptz
FROM mention n;

-- name: DeleteHintMentions :exec
-- What a hint made its thread wait for, but where someone named the issue too.
WITH hints AS (
    DELETE FROM github_asks a WHERE a.guild_id = $1 AND a.message_id = sqlc.arg(hint_id)::bigint AND a.hint
    RETURNING a.guild_id, a.repo, a.number, a.channel_id
)
DELETE FROM github_mentions m USING hints h
WHERE m.guild_id = h.guild_id AND m.repo = h.repo AND m.number = h.number AND m.channel_id = h.channel_id
  AND NOT EXISTS (
    SELECT 1 FROM github_asks a
    WHERE a.guild_id = m.guild_id AND a.repo = m.repo AND a.number = m.number AND a.channel_id = m.channel_id
      AND a.message_id <> sqlc.arg(hint_id)::bigint);

-- name: DropStaleFixes :execrows
-- Rows whose issue is open, gone, closed at another time or closed for another reason than the row
-- says. What was being sent about them isn't any more.
WITH gone AS (
    DELETE FROM github_fixes f
    WHERE f.guild_id = sqlc.arg(guild_id) AND NOT EXISTS (
        SELECT 1 FROM github_items i
        WHERE i.guild_id = f.guild_id AND i.repo = f.repo AND i.number = f.number AND i.state = 'closed'
          AND i.closed_at = f.closed_at
          AND (i.state_reason = 'completed') = (f.reason NOT IN ('not_planned', 'duplicate')))
    RETURNING f.guild_id, f.repo, f.number
), freed AS (
    UPDATE github_mentions m SET nonce = NULL
    FROM gone g
    WHERE m.guild_id = g.guild_id AND m.repo = g.repo AND m.number = g.number AND m.nonce IS NOT NULL
)
SELECT 1 FROM gone;

-- name: DeleteFix :exec
WITH freed AS (
    UPDATE github_mentions m SET nonce = NULL
    WHERE m.guild_id = $1 AND m.repo = $2 AND m.number = $3 AND m.nonce IS NOT NULL
)
DELETE FROM github_fixes f WHERE f.guild_id = $1 AND f.repo = $2 AND f.number = $3;

-- name: LiveFixes :many
-- The rows still to be decided or told: waiting, or published after cutoff.
SELECT f.repo, f.number, f.closed_at, f.state, f.reason, f.packages, f.after_change, f.passed, f.published_at, f.decided_at,
       i.title, i.form_value, i.labels
FROM github_fixes f
JOIN github_items i ON i.guild_id = f.guild_id AND i.repo = f.repo AND i.number = f.number
WHERE f.guild_id = $1 AND (f.state = 'waiting' OR f.state = 'published' AND f.decided_at > sqlc.arg(cutoff)::timestamptz)
ORDER BY f.closed_at, f.repo, f.number;

-- name: NewClosings :many
-- The issues of repos closed after cutoff that a channel waits for and that have no row, the oldest
-- closing first.
SELECT i.repo, i.number, i.state_reason, i.labels, i.closed_at
FROM github_items i
WHERE i.guild_id = $1 AND i.repo = ANY(sqlc.arg(repos)::text[]) AND i.state = 'closed' AND NOT i.is_pr
  AND i.closed_at > sqlc.arg(cutoff)::timestamptz
  AND EXISTS (SELECT 1 FROM github_mentions m
              WHERE m.guild_id = i.guild_id AND m.repo = i.repo AND m.number = i.number
                AND m.told_closing IS DISTINCT FROM i.closed_at)
  AND NOT EXISTS (SELECT 1 FROM github_fixes f WHERE f.guild_id = i.guild_id AND f.repo = i.repo AND f.number = i.number)
ORDER BY i.closed_at, i.repo, i.number;

-- name: AddFix :exec
INSERT INTO github_fixes (guild_id, repo, number, closed_at, state, reason, after_change, decided_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT DO NOTHING;

-- name: UpdateFix :exec
UPDATE github_fixes
SET state = $5, reason = $6, packages = $7, after_change = $8, passed = $9, published_at = $10, decided_at = $11
WHERE guild_id = $1 AND repo = $2 AND number = $3 AND closed_at = $4;

-- name: GiveUpFixes :execrows
-- Rows no publish was tied to in time, since the closing or since they were withdrawn (which stays said).
UPDATE github_fixes
SET state = 'closed', reason = CASE WHEN reason = '' THEN 'no_version' ELSE reason END, decided_at = sqlc.arg(now)::timestamptz
WHERE guild_id = $1 AND state = 'waiting' AND coalesce(decided_at, closed_at) <= sqlc.arg(cutoff)::timestamptz;

-- name: ExpireMentions :execrows
-- Mentions still due once their fix was decided too long ago.
UPDATE github_mentions m
SET told_closing = f.closed_at, told_at = sqlc.arg(now)::timestamptz, result = 'expired', nonce = NULL, pinged_id = NULL
FROM github_fixes f
WHERE m.guild_id = $1 AND f.guild_id = m.guild_id AND f.repo = m.repo AND f.number = m.number AND f.state = 'published'
  AND f.decided_at <= sqlc.arg(cutoff)::timestamptz AND m.told_closing IS DISTINCT FROM f.closed_at
  AND m.created_at < f.published_at;

-- name: DueMentions :many
-- Every due mention of repos, the longest waiting first. pinged are whom messages about this closing
-- pinged already, in other channels.
SELECT m.repo, m.number, m.channel_id, m.nonce, f.closed_at, f.reason, f.packages,
       f.passed, f.after_change, f.published_at, f.decided_at, r.full_name, i.title, i.labels,
       ARRAY(SELECT o.pinged_id FROM github_mentions o
             WHERE o.guild_id = m.guild_id AND o.repo = m.repo AND o.number = m.number
               AND o.told_closing = f.closed_at AND o.pinged_id IS NOT NULL)::bigint[] AS pinged
FROM github_mentions m
JOIN github_fixes f ON f.guild_id = m.guild_id AND f.repo = m.repo AND f.number = m.number
JOIN github_items i ON i.guild_id = m.guild_id AND i.repo = m.repo AND i.number = m.number
JOIN github_repos r ON r.guild_id = m.guild_id AND r.repo = m.repo
WHERE m.guild_id = $1 AND m.repo = ANY(sqlc.arg(repos)::text[]) AND f.state = 'published'
  AND f.decided_at > sqlc.arg(cutoff)::timestamptz AND m.told_closing IS DISTINCT FROM f.closed_at
  AND m.created_at < f.published_at
  AND i.state = 'closed' AND i.state_reason = 'completed' AND i.closed_at = f.closed_at
ORDER BY f.published_at, m.created_at, m.repo, m.number, m.channel_id;

-- name: RecentlyTold :many
-- The channels sent a fixed reply after cutoff.
SELECT DISTINCT channel_id FROM github_mentions
WHERE guild_id = $1 AND result = 'sent' AND told_at > sqlc.arg(cutoff)::timestamptz;

-- name: MarkSending :exec
-- The mentions (repos[i], numbers[i]) of a channel are in the message with this nonce, and no others.
UPDATE github_mentions m
SET nonce = CASE WHEN EXISTS (
        SELECT 1 FROM unnest(sqlc.arg(repos)::text[]) WITH ORDINALITY AS a (repo, n)
        JOIN unnest(sqlc.arg(numbers)::int[]) WITH ORDINALITY AS b (number, n) ON b.n = a.n
        WHERE a.repo = m.repo AND b.number = m.number) THEN sqlc.arg(nonce)::text END
WHERE m.guild_id = $1 AND m.channel_id = $2;

-- name: TellMentions :exec
-- What came of the mentions (repos[i], numbers[i]) of a channel for the closing closings[i];
-- pinged[i] is whom the message pinged for it, 0 nobody.
UPDATE github_mentions m
SET told_closing = c.closing, told_at = sqlc.arg(now)::timestamptz, result = sqlc.arg(result)::text, nonce = NULL,
    pinged_id = nullif(d.pinged, 0)
FROM unnest(sqlc.arg(repos)::text[]) WITH ORDINALITY AS a (repo, n)
JOIN unnest(sqlc.arg(numbers)::int[]) WITH ORDINALITY AS b (number, n) ON b.n = a.n
JOIN unnest(sqlc.arg(closings)::timestamptz[]) WITH ORDINALITY AS c (closing, n) ON c.n = a.n
JOIN unnest(sqlc.arg(pinged)::bigint[]) WITH ORDINALITY AS d (pinged, n) ON d.n = a.n
WHERE m.guild_id = $1 AND m.channel_id = $2 AND m.repo = a.repo AND m.number = b.number;

-- name: PurgeFixes :execrows
DELETE FROM github_fixes WHERE guild_id = $1 AND closed_at <= sqlc.arg(cutoff)::timestamptz;

-- name: PurgeMentions :execrows
-- Mentions not renewed since cutoff whose issue has no row, and the oldest past the most kept.
DELETE FROM github_mentions m
WHERE m.guild_id = $1 AND (
    m.mentioned_at <= sqlc.arg(cutoff)::timestamptz AND NOT EXISTS (
        SELECT 1 FROM github_fixes f WHERE f.guild_id = m.guild_id AND f.repo = m.repo AND f.number = m.number)
    OR m.mentioned_at < (SELECT o.mentioned_at FROM github_mentions o WHERE o.guild_id = $1
                         ORDER BY o.mentioned_at DESC OFFSET sqlc.arg(keep)::int - 1 LIMIT 1));

-- name: PurgeAskers :exec
-- Forgets who asked, or was pinged, before cutoff, though others keep naming the issue.
WITH pinged AS (
    UPDATE github_mentions m SET pinged_id = NULL
    WHERE m.guild_id = $1 AND m.pinged_id IS NOT NULL AND m.told_at <= sqlc.arg(cutoff)::timestamptz
)
UPDATE github_asks a SET asker_id = NULL
WHERE a.guild_id = $1 AND a.asker_id IS NOT NULL AND a.asked_at <= sqlc.arg(cutoff)::timestamptz;

-- name: DeleteMentions :execrows
DELETE FROM github_mentions WHERE guild_id = $1 AND (sqlc.narg(repo)::text IS NULL OR repo = sqlc.narg(repo)::text);

-- name: DeleteFixes :execrows
DELETE FROM github_fixes WHERE guild_id = $1 AND (sqlc.narg(repo)::text IS NULL OR repo = sqlc.narg(repo)::text);

-- name: CountWaitingFixes :one
SELECT count(*) FROM github_fixes WHERE guild_id = $1 AND state = 'waiting' AND reason = '';

-- name: FixPage :many
-- The Fixes page: rows with the reason status ('' waiting; NULL any), the newest closing first, after the
-- position (before_at, before_id) when it is given.
SELECT f.id, f.repo, f.number, f.closed_at, f.reason, f.packages, f.published_at, r.full_name, i.title
FROM github_fixes f
JOIN github_repos r ON r.guild_id = f.guild_id AND r.repo = f.repo
JOIN github_items i ON i.guild_id = f.guild_id AND i.repo = f.repo AND i.number = f.number
WHERE f.guild_id = $1
  AND (sqlc.narg(status)::text IS NULL OR f.reason = sqlc.narg(status)::text)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (f.closed_at, f.id) < (sqlc.narg(before_at)::timestamptz, sqlc.arg(before_id)::bigint))
ORDER BY f.closed_at DESC, f.id DESC
LIMIT sqlc.arg(max_rows);

-- name: FixMentions :many
-- The channels waiting for, or told about, each of the fixes ids, first come first, at most max_channels;
-- total is how many there are, message_id the newest message naming the issue (0: deleted). One that
-- began to wait once the fix was out isn't among them.
SELECT x.id, x.channel_id, x.message_id, x.result, x.told_at, x.total
FROM (
    SELECT f.id, m.channel_id,
           coalesce((SELECT max(a.message_id) FROM github_asks a
                     WHERE a.guild_id = m.guild_id AND a.repo = m.repo AND a.number = m.number AND a.channel_id = m.channel_id), 0)::bigint AS message_id,
           (CASE WHEN m.told_closing = f.closed_at THEN m.result ELSE '' END)::text AS result,
           m.told_at,
           count(*) OVER (PARTITION BY f.id) AS total,
           row_number() OVER (PARTITION BY f.id ORDER BY m.created_at, m.channel_id) AS n
    FROM github_fixes f
    JOIN github_mentions m ON m.guild_id = f.guild_id AND m.repo = f.repo AND m.number = f.number
    WHERE f.guild_id = $1 AND f.id = ANY(sqlc.arg(ids)::bigint[]) AND (f.published_at IS NULL OR m.created_at < f.published_at)
) x
WHERE x.n <= sqlc.arg(max_channels)::int
ORDER BY x.id, x.n;

-- name: BlankAsker :exec
UPDATE github_asks SET asker_id = NULL WHERE asker_id = sqlc.arg(user_id)::bigint;

-- name: BlankPinged :exec
UPDATE github_mentions SET pinged_id = NULL WHERE pinged_id = sqlc.arg(user_id)::bigint;

-- name: BlankDismisser :exec
-- The row stays: it keeps the hint from coming back.
UPDATE github_hint_dismissals SET dismissed_by = 0 WHERE dismissed_by = sqlc.arg(user_id);
