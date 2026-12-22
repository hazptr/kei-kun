-- name: Cursor :one
-- The last change log row handed off; 0 before any.
SELECT coalesce((SELECT last_change FROM extannounce_cursor WHERE guild_id = $1), 0)::bigint;

-- name: SetCursor :exec
INSERT INTO extannounce_cursor (guild_id, last_change) VALUES ($1, $2)
ON CONFLICT (guild_id) DO UPDATE SET last_change = EXCLUDED.last_change;

-- name: InsertPost :exec
-- An outbox row for a change set: created_at the change's, due at next_at. A change set already
-- in the outbox is left as it is.
INSERT INTO extannounce_posts (guild_id, change_id, url, created_at, diff, next_at)
VALUES ($1, $2, $3, sqlc.arg(created_at), $4, sqlc.arg(next_at))
ON CONFLICT (guild_id, change_id) DO NOTHING;

-- name: DeleteSentPosts :execrows
DELETE FROM extannounce_posts
WHERE guild_id = $1 AND sent_at < sqlc.arg(cutoff)::timestamptz;

-- name: CapListedPosts :execrows
-- Sent rows that keep their diff, past the newest ones. An emptied diff ('{}') is told by its
-- stored size, which is read without the diff itself (up to 2 MiB each).
DELETE FROM extannounce_posts
WHERE id IN (
    SELECT p.id FROM extannounce_posts p
    WHERE p.guild_id = $1 AND p.sent_at IS NOT NULL AND pg_column_size(p.diff) > pg_column_size('{}'::jsonb)
    ORDER BY p.sent_at DESC, p.id DESC
    OFFSET sqlc.arg(newest)::int
);

-- name: DropUnsentPosts :many
-- Unsent rows created more than ttl_seconds ago by the database's clock (created_at is the
-- change log's, written by it), with each one's number of changes, for the log.
DELETE FROM extannounce_posts
WHERE guild_id = $1 AND sent_at IS NULL
  AND created_at < now() - make_interval(secs => sqlc.arg(ttl_seconds)::double precision)
RETURNING url, (jsonb_array_length(diff -> 'changes')
    + coalesce((SELECT sum(value::int) FROM jsonb_each_text(diff -> 'omitted')), 0))::int AS changes;

-- name: UnsentHeads :many
-- Each repository's oldest unsent row, with its number of unsent rows: a channel's next post is
-- the lowest id among the heads of the repositories posting to it.
SELECT DISTINCT ON (url) id, url, next_at, attempts, last_error, wait_channel,
       count(*) OVER (PARTITION BY url)::int AS pending
FROM extannounce_posts
WHERE guild_id = $1 AND sent_at IS NULL
ORDER BY url, id;

-- name: DeleteOlderUnsent :execrows
-- A re-added repository's unsent rows from before its feed's seed (ADR 0017 §5).
DELETE FROM extannounce_posts
WHERE guild_id = $1 AND url = $2 AND sent_at IS NULL AND created_at < sqlc.arg(seeded_at)::timestamptz;

-- name: DeleteUnsent :execrows
-- Every unsent row, while posts are off.
DELETE FROM extannounce_posts WHERE guild_id = $1 AND sent_at IS NULL;

-- name: CountUnsent :one
SELECT count(*)::int FROM extannounce_posts WHERE guild_id = $1 AND sent_at IS NULL;

-- name: DeleteUnsentOf :execrows
-- A removed repository's unsent rows.
DELETE FROM extannounce_posts
WHERE guild_id = $1 AND url = $2 AND sent_at IS NULL;

-- name: PostDiff :one
SELECT diff FROM extannounce_posts WHERE guild_id = $1 AND id = $2;

-- name: ListedPost :one
-- What a post's list shows.
SELECT url, diff FROM extannounce_posts WHERE guild_id = $1 AND id = $2;

-- name: MarkPostSent :exec
-- The diff stays only for a message whose button lists it: emptied, the row keeps only its IDs.
UPDATE extannounce_posts
SET sent_at = sqlc.arg(at)::timestamptz, message_id = sqlc.arg(message_id)::bigint, last_error = '',
    wait_channel = NULL, diff = CASE WHEN sqlc.arg(keep_diff)::boolean THEN diff ELSE '{}'::jsonb END
WHERE guild_id = $1 AND id = $2 AND sent_at IS NULL;

-- name: DelayPost :exec
UPDATE extannounce_posts
SET attempts = $3, last_error = $4, next_at = $5, wait_channel = $6
WHERE guild_id = $1 AND id = $2;

-- name: DeletePost :exec
DELETE FROM extannounce_posts WHERE guild_id = $1 AND id = $2;
