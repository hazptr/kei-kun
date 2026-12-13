-- name: GetBinding :one
SELECT guild_id, via FROM binding;

-- name: InsertBinding :one
-- The row, unless one exists already (no row).
INSERT INTO binding (guild_id, via)
VALUES (sqlc.arg(guild_id), sqlc.arg(via)::text)
ON CONFLICT (one) DO NOTHING
RETURNING guild_id, via;

-- name: DeleteBinding :one
-- The row, only if it names guild_id (no row otherwise).
DELETE FROM binding WHERE guild_id = sqlc.arg(guild_id)
RETURNING guild_id, via;

-- name: InsertLog :exec
INSERT INTO binding_log (action, guild_id)
VALUES (sqlc.arg(action)::text, sqlc.arg(guild_id));

-- name: ListLog :many
-- A page of one server's log, newest first: ids below before. A server bound before keeps its
-- rows, unread while another is bound (ADR 0012).
SELECT id, at, action, guild_id FROM binding_log
WHERE guild_id = sqlc.arg(guild_id) AND id < sqlc.arg(before)
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);
