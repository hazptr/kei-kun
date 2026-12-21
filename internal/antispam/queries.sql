-- name: RecordHoneypotHit :exec
INSERT INTO honeypot_hits (guild_id, user_id, user_tag, channel_id, message_id, content, attachments,
                           action, shadow, error, case_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: HoneypotNotice :one
SELECT channel_id, message_id FROM honeypot_notice WHERE guild_id = $1;

-- name: SaveHoneypotNotice :exec
INSERT INTO honeypot_notice (guild_id, channel_id, message_id)
VALUES ($1, $2, $3)
ON CONFLICT (guild_id) DO UPDATE SET channel_id = excluded.channel_id, message_id = excluded.message_id,
                                     updated_at = now();

-- name: DeleteHoneypotNotice :exec
DELETE FROM honeypot_notice WHERE guild_id = $1 AND message_id = $2;
