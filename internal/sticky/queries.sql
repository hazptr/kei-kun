-- name: AllStickies :many
-- Every sticky of the server, the deleted ones whose copies are still posted too.
SELECT channel_id, content, embed, quiet_seconds, every_messages, enabled, deleted, created_by, created_at, updated_by,
       updated_at, last_message_id, shown, posted_at, old_message_id, posting_after, posting_match
FROM stickies
WHERE guild_id = $1
ORDER BY channel_id;

-- name: CreateSticky :one
-- A new sticky, or a deleted one's row taken over with its copy, which the module then edits or
-- replaces; no row when the channel has a sticky.
INSERT INTO stickies (guild_id, channel_id, content, embed, quiet_seconds, every_messages, enabled, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.arg(created_by)::bigint)
ON CONFLICT (channel_id) DO UPDATE
SET content = EXCLUDED.content, embed = EXCLUDED.embed, quiet_seconds = EXCLUDED.quiet_seconds,
    every_messages = EXCLUDED.every_messages, enabled = EXCLUDED.enabled, created_by = EXCLUDED.created_by,
    created_at = now(), updated_at = now(), updated_by = NULL, deleted = false
WHERE stickies.deleted AND stickies.guild_id = EXCLUDED.guild_id
RETURNING channel_id, content, embed, quiet_seconds, every_messages, enabled, deleted, created_by, created_at, updated_by,
          updated_at, last_message_id, shown, posted_at, old_message_id, posting_after, posting_match;

-- name: UpdateSticky :one
UPDATE stickies
SET content = $3, embed = $4, quiet_seconds = $5, every_messages = $6, enabled = $7,
    updated_by = sqlc.arg(updated_by)::bigint, updated_at = now()
WHERE guild_id = $1 AND channel_id = $2 AND NOT deleted
RETURNING channel_id, content, embed, quiet_seconds, every_messages, enabled, deleted, created_by, created_at, updated_by,
          updated_at, last_message_id, shown, posted_at, old_message_id, posting_after, posting_match;

-- name: LockSticky :one
-- A sticky and its version (updated_at), locked for an edit.
SELECT channel_id, content, embed, quiet_seconds, every_messages, enabled, deleted, created_by, created_at, updated_by,
       updated_at, last_message_id, shown, posted_at, old_message_id, posting_after, posting_match
FROM stickies
WHERE guild_id = $1 AND channel_id = $2 AND NOT deleted
FOR UPDATE;

-- name: CountStickies :one
SELECT count(*) FROM stickies WHERE guild_id = $1 AND NOT deleted;

-- name: MarkDeleted :execrows
UPDATE stickies SET deleted = true, updated_at = now() WHERE guild_id = $1 AND channel_id = $2 AND NOT deleted;

-- name: DropDeleted :exec
-- Removes a deleted sticky's row once no copy of it is posted or may be.
DELETE FROM stickies
WHERE guild_id = $1 AND channel_id = $2 AND deleted
  AND last_message_id IS NULL AND old_message_id IS NULL AND posting_after IS NULL;

-- name: StickyExists :one
SELECT EXISTS (SELECT FROM stickies WHERE guild_id = $1 AND channel_id = $2);

-- name: SaveCopy :execrows
-- What is posted in the channel; the sticky's version (updated_at) stays.
UPDATE stickies
SET last_message_id = $3, shown = $4, posted_at = $5, old_message_id = $6, posting_after = $7, posting_match = $8
WHERE guild_id = $1 AND channel_id = $2;
