-- name: PutSecret :exec
INSERT INTO secrets (guild_id, name, key_id, nonce, ciphertext, set_by)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (guild_id, name) DO UPDATE
SET key_id = EXCLUDED.key_id, nonce = EXCLUDED.nonce, ciphertext = EXCLUDED.ciphertext, set_by = EXCLUDED.set_by,
    set_at = now();

-- name: GetSecret :one
SELECT key_id, nonce, ciphertext
FROM secrets
WHERE guild_id = $1 AND name = $2;

-- name: DeleteSecret :exec
DELETE FROM secrets
WHERE guild_id = $1 AND name = $2;
