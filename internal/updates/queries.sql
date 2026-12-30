-- name: Insert :execrows
-- A new draft; no row when the ID is taken.
INSERT INTO status_updates (id, guild_id, state, title, content, short, publish, created_by, created_at, updated_at)
VALUES ($1, $2, 'draft', $3, $4, $5, $6, $7, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz)
ON CONFLICT (id) DO NOTHING;

-- name: Update :one
SELECT * FROM status_updates WHERE id = $1 AND guild_id = $2;

-- name: Names :many
-- What the updates ids are about, each in its order.
SELECT update_id, pkg, name, version FROM status_update_names WHERE update_id = ANY(sqlc.arg(ids)::uuid[]) ORDER BY update_id, position;

-- name: DropNames :exec
DELETE FROM status_update_names WHERE update_id = $1;

-- name: AddName :exec
INSERT INTO status_update_names (update_id, position, pkg, name, version) VALUES ($1, $2, $3, $4, $5);

-- name: SetListed :exec
-- No change of the update: its times stay.
UPDATE status_update_names SET name = $2, version = $3 WHERE update_id = $1 AND pkg = sqlc.arg(pkg)::text;

-- name: CountState :one
SELECT count(*)::bigint FROM status_updates WHERE guild_id = $1 AND state = $2;

-- name: Edit :exec
UPDATE status_updates SET title = $2, content = $3, short = $4, publish = $5, published = $6,
    edited_by = sqlc.arg(by)::bigint, edited_at = sqlc.arg(at)::timestamptz, updated_at = sqlc.arg(at)::timestamptz
WHERE id = $1;

-- name: StartPost :exec
-- Stored before the call: from here the post may be there.
UPDATE status_updates SET state = 'up', posted_at = sqlc.arg(at)::timestamptz, updated_at = sqlc.arg(at)::timestamptz,
    channel_id = sqlc.arg(channel_id)::bigint, message_id = NULL, sent = $2, attempt = $3, tried_at = sqlc.arg(at)::timestamptz,
    published = $4
WHERE id = $1;

-- name: TryAgain :exec
-- A post that isn't confirmed is sent once more: the next look for it starts here.
UPDATE status_updates SET tried_at = sqlc.arg(at)::timestamptz WHERE id = $1 AND attempt = $2 AND message_id IS NULL;

-- name: Confirm :execrows
UPDATE status_updates SET message_id = sqlc.arg(message_id)::bigint WHERE id = $1 AND attempt = $2 AND channel_id IS NOT NULL AND message_id IS NULL;

-- name: Refused :exec
-- Discord refused the post: the update is what it was before, also when its channel was deleted meanwhile.
UPDATE status_updates SET state = $3, channel_id = NULL, sent = '', attempt = NULL, tried_at = NULL, published = NULL,
    posted_at = $4, updated_at = $5
WHERE id = $1 AND (attempt = $2 OR channel_id IS NULL) AND message_id IS NULL;

-- name: End :exec
UPDATE status_updates SET state = 'ended', ended_by = sqlc.arg(by)::bigint, ended_at = sqlc.arg(at)::timestamptz, updated_at = sqlc.arg(at)::timestamptz
WHERE id = $1;

-- name: PostOver :exec
-- The post of the attempt isn't there, or no longer.
UPDATE status_updates SET channel_id = NULL, message_id = NULL, sent = '', attempt = NULL, tried_at = NULL, published = NULL
WHERE id = $1 AND attempt = $2;

-- name: PostsDeleted :execrows
-- Messages were deleted in Discord.
UPDATE status_updates SET channel_id = NULL, message_id = NULL, sent = '', attempt = NULL, tried_at = NULL, published = NULL
WHERE message_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: ChannelDeleted :execrows
UPDATE status_updates SET channel_id = NULL, message_id = NULL, sent = '', attempt = NULL, tried_at = NULL, published = NULL
WHERE channel_id = sqlc.arg(channel_id)::bigint;

-- name: Edited :exec
UPDATE status_updates SET sent = $1 WHERE message_id = sqlc.arg(message_id)::bigint;

-- name: Published :exec
UPDATE status_updates SET published = TRUE WHERE message_id = sqlc.arg(message_id)::bigint AND published = FALSE;

-- name: Discard :execrows
DELETE FROM status_updates WHERE id = $1 AND guild_id = $2 AND state = 'draft';

-- name: Posts :many
-- The updates that are up and those whose post is still to be removed.
SELECT * FROM status_updates WHERE guild_id = $1 AND (state = 'up' OR channel_id IS NOT NULL) ORDER BY updated_at, id;

-- name: Known :many
-- Which of the messages ids are an update's.
SELECT message_id::bigint AS message_id FROM status_updates WHERE message_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: Links :many
-- The other updates, up or prepared, whose text or short answer has link.
SELECT id, title FROM status_updates
WHERE guild_id = $1 AND id <> $2 AND state IN ('draft', 'up') 
  AND (strpos(content, sqlc.arg(link)::text) > 0 OR strpos(short, sqlc.arg(link)::text) > 0)
ORDER BY updated_at DESC, id DESC;

-- name: Page :many
-- The updates of a state, the one changed last first, after the row (before_at, before_id) when given.
SELECT * FROM status_updates
WHERE guild_id = $1 AND state = $2
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (updated_at, id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY updated_at DESC, id DESC LIMIT sqlc.arg(most)::int;

-- name: Titles :many
-- The updates in states, those that are up before the drafts, the one changed last first.
SELECT id, title, state, updated_at FROM status_updates
WHERE guild_id = $1 AND state = ANY(sqlc.arg(states)::text[]) ORDER BY state DESC, updated_at DESC, id DESC;
