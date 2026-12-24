-- name: RecordHoneypotHit :exec
INSERT INTO honeypot_hits (guild_id, user_id, user_tag, channel_id, message_id, content, attachments,
                           action, shadow, error, case_id, app_id, delete_error)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: HoneypotNotice :one
SELECT channel_id, message_id, card FROM honeypot_notice WHERE guild_id = $1;

-- name: SaveHoneypotNotice :exec
INSERT INTO honeypot_notice (guild_id, channel_id, message_id, card)
VALUES ($1, $2, $3, $4)
ON CONFLICT (guild_id) DO UPDATE SET channel_id = excluded.channel_id, message_id = excluded.message_id,
                                     card = excluded.card, updated_at = now();

-- name: HoneypotBans :one
-- The hits whose ban went through: a failed ban has an error and no case, a softban whose unban
-- failed both.
SELECT count(*) FROM honeypot_hits
WHERE guild_id = $1 AND NOT shadow AND (error IS NULL OR case_id IS NOT NULL);

-- name: HoneypotHits :many
-- The dashboard's list, newest first.
SELECT id, user_id, user_tag, content, attachments, action, shadow, error, case_id, created_at, app_id, delete_error
FROM honeypot_hits
WHERE guild_id = sqlc.arg(guild_id) AND id < sqlc.arg(before)
  AND (sqlc.narg(user_id)::bigint IS NULL OR user_id = sqlc.narg(user_id)::bigint)
  AND (sqlc.narg(case_id)::bigint IS NULL OR case_id = sqlc.narg(case_id)::bigint)
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR created_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR created_at < sqlc.narg(to_at)::timestamptz)
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);

-- name: DeleteMember :exec
DELETE FROM honeypot_hits WHERE user_id = sqlc.arg(user_id);
