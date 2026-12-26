-- name: Insert :exec
INSERT INTO bot_messages (id, guild_id, channel_id, content, embed, ping_role_id, created_by, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz);

-- name: Message :one
SELECT id, channel_id, message_id, content, embed, ping_role_id, created_by, created_at, updated_by, updated_at
FROM bot_messages WHERE id = $1 AND guild_id = $2;

-- name: Attempt :exec
-- A message without a confirmation is sent again: the next look for it starts here.
UPDATE bot_messages SET updated_at = sqlc.arg(at)::timestamptz WHERE id = $1 AND message_id IS NULL;

-- name: Confirm :exec
UPDATE bot_messages SET message_id = sqlc.arg(message_id)::bigint, updated_at = sqlc.arg(at)::timestamptz
WHERE id = $1 AND message_id IS NULL;

-- name: Edit :execrows
UPDATE bot_messages SET content = $2, embed = $3, updated_by = sqlc.arg(by)::bigint, updated_at = sqlc.arg(at)::timestamptz
WHERE id = $1;

-- name: Remove :exec
DELETE FROM bot_messages WHERE id = $1;

-- name: MessagesDeleted :execrows
-- Messages were deleted in Discord.
DELETE FROM bot_messages WHERE message_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: Known :many
-- Which of the messages ids are a row's.
SELECT message_id::bigint AS message_id FROM bot_messages WHERE message_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: Page :many
-- The messages in the channels open, and those in neither these nor hidden, whose channel is deleted: all of
-- them, or those the member deleted_of sent. Newest first, after the row (before_at, before_id) when given.
SELECT id, channel_id, message_id, content, embed, ping_role_id, created_by, created_at, updated_by, updated_at
FROM bot_messages
WHERE guild_id = $1 AND channel_id <> ALL(sqlc.arg(hidden)::bigint[])
  AND (channel_id = ANY(sqlc.arg(open)::bigint[]) OR sqlc.narg(deleted_of)::bigint IS NULL OR created_by = sqlc.narg(deleted_of)::bigint)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC LIMIT sqlc.arg(most)::int;
