-- name: RecordHoneypotHit :exec
INSERT INTO honeypot_hits (guild_id, user_id, user_tag, channel_id, message_id, content, attachments,
                           action, shadow, error, case_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: HoneypotNotice :one
SELECT channel_id, message_id, card FROM honeypot_notice WHERE guild_id = $1;

-- name: SaveHoneypotNotice :exec
INSERT INTO honeypot_notice (guild_id, channel_id, message_id, card)
VALUES ($1, $2, $3, $4)
ON CONFLICT (guild_id) DO UPDATE SET channel_id = excluded.channel_id, message_id = excluded.message_id,
                                     card = excluded.card, updated_at = now();

-- name: DeleteHoneypotNotice :exec
DELETE FROM honeypot_notice WHERE guild_id = $1 AND message_id = $2;

-- name: HoneypotBans :one
-- The hits whose ban went through: a failed ban has an error and no case, a softban whose unban
-- failed both.
SELECT count(*) FROM honeypot_hits
WHERE guild_id = $1 AND NOT shadow AND (error IS NULL OR case_id IS NOT NULL);
