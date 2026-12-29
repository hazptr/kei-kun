-- name: Get :one
-- The message's row; no row when it never was on the starboard.
SELECT channel_id, parent_id, post_channel_id, post_id, stars, shown, needed, needed_any, counted, posted_at, nonce, removing, blocked, original_id
FROM starboard_posts WHERE message_id = $1;

-- name: Start :execrows
-- A post about to be sent, before it is; 0 rows when the message has a row, or its quote or original (starboard_posts_one).
INSERT INTO starboard_posts (guild_id, message_id, channel_id, parent_id, author_id, post_channel_id, stars, shown, needed, needed_any, counted, posted_at, nonce, original_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT DO NOTHING;

-- name: Taken :one
-- Whether a message or a quote of it has a row.
SELECT EXISTS (SELECT FROM starboard_posts WHERE coalesce(original_id, message_id) = sqlc.arg(message)::bigint);

-- name: Posted :exec
-- The post is up, also when it is to be deleted meanwhile; not when staff deleted it already.
UPDATE starboard_posts SET post_id = sqlc.arg(post_id)::bigint WHERE message_id = $1 AND (removing OR NOT blocked);

-- name: Drop :exec
-- A post that never landed: its message can be posted again.
DELETE FROM starboard_posts WHERE message_id = $1 AND post_id IS NULL AND NOT blocked AND NOT removing;

-- name: SetShown :exec
UPDATE starboard_posts SET stars = $2, shown = $3, counted = $4 WHERE message_id = $1 AND NOT blocked;

-- name: Listed :many
-- The messages whose post is up, may be, or is to be deleted.
SELECT message_id, channel_id, parent_id, post_channel_id, post_id, needed_any, removing, closed_at FROM starboard_posts
WHERE guild_id = $1 AND (removing OR post_id IS NOT NULL OR NOT blocked);

-- name: Removing :many
SELECT message_id, channel_id, parent_id, post_channel_id, post_id, needed_any, removing, closed_at FROM starboard_posts
WHERE guild_id = $1 AND removing;

-- name: SetClosed :exec
-- Since when the channel of these messages is closed; NULL: it is open.
UPDATE starboard_posts SET closed_at = sqlc.narg(at) WHERE message_id = ANY(sqlc.arg(messages)::bigint[]);

-- name: Mark :exec
-- Posts to be deleted, before they are; for_good: their messages are never posted again.
UPDATE starboard_posts SET removing = true, blocked = blocked OR sqlc.arg(for_good)::boolean
WHERE message_id = ANY(sqlc.arg(messages)::bigint[]);

-- name: Block :exec
-- Staff deleted these posts: their messages are never posted again. What they showed is forgotten.
UPDATE starboard_posts SET post_id = NULL, blocked = true, removing = false, stars = 0, shown = 0, counted = 0 WHERE message_id = ANY(sqlc.arg(messages)::bigint[]);

-- name: SettleBlocked :exec
-- The posts of these messages are gone: those never to be posted again are remembered.
UPDATE starboard_posts SET post_id = NULL, removing = false, stars = 0, shown = 0, counted = 0
WHERE message_id = ANY(sqlc.arg(messages)::bigint[]) AND blocked;

-- name: SettleRest :exec
-- The others can be posted again.
DELETE FROM starboard_posts WHERE message_id = ANY(sqlc.arg(messages)::bigint[]) AND NOT blocked;

-- name: PostedSince :many
SELECT posted_at FROM starboard_posts WHERE guild_id = $1 AND posted_at > $2 ORDER BY posted_at;

-- name: Up :one
SELECT count(*)::bigint FROM starboard_posts WHERE guild_id = $1 AND post_id IS NOT NULL AND NOT removing;

-- name: Expire :exec
-- Messages taken off for good that are too old to be posted anyway: those with an ID below before.
DELETE FROM starboard_posts WHERE guild_id = $1 AND blocked AND NOT removing AND message_id < sqlc.arg(before)::bigint;

-- name: EraseAuthor :exec
-- Takes a member's messages off for good; the rows no longer say whose they were, nor what was shown.
UPDATE starboard_posts SET removing = removing OR NOT blocked, blocked = true, author_id = NULL, stars = 0, shown = 0, counted = 0 WHERE author_id = $1;
