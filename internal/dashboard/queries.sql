-- name: CreateSession :exec
INSERT INTO dashboard_sessions (token_hash, guild_id, user_id, display_name, avatar, admin, created_at, seen_at,
                                checked_at, expires_at)
VALUES (sqlc.arg(token_hash), sqlc.arg(guild_id), sqlc.arg(user_id), sqlc.arg(display_name), sqlc.narg(avatar),
        sqlc.arg(admin), sqlc.arg(now), sqlc.arg(now), sqlc.arg(now), sqlc.arg(expires_at));

-- name: GetSession :one
-- A live session: before its absolute end and seen since idle_since.
SELECT user_id, display_name, avatar, admin, created_at, seen_at, checked_at, expires_at
FROM dashboard_sessions
WHERE token_hash = sqlc.arg(token_hash) AND guild_id = sqlc.arg(guild_id)
  AND expires_at > sqlc.arg(now) AND seen_at > sqlc.arg(idle_since);

-- name: TouchSession :exec
-- seen_at moves at most once per throttle: only when it is before seen_before.
UPDATE dashboard_sessions SET seen_at = sqlc.arg(now)
WHERE token_hash = sqlc.arg(token_hash) AND guild_id = sqlc.arg(guild_id) AND seen_at < sqlc.arg(seen_before);

-- name: RecordCheck :exec
-- An allowed access check, on every session of the user.
UPDATE dashboard_sessions
SET checked_at = sqlc.arg(checked_at), admin = sqlc.arg(admin), display_name = sqlc.arg(display_name),
    avatar = sqlc.narg(avatar)
WHERE guild_id = sqlc.arg(guild_id) AND user_id = sqlc.arg(user_id);

-- name: DeleteSession :exec
DELETE FROM dashboard_sessions WHERE token_hash = sqlc.arg(token_hash) AND guild_id = sqlc.arg(guild_id);

-- name: DeleteUserSessions :execrows
DELETE FROM dashboard_sessions WHERE guild_id = sqlc.arg(guild_id) AND user_id = sqlc.arg(user_id);

-- name: SweepSessions :execrows
-- Sessions past their absolute end or idle since idle_since.
DELETE FROM dashboard_sessions
WHERE guild_id = sqlc.arg(guild_id) AND (expires_at <= sqlc.arg(now) OR seen_at <= sqlc.arg(idle_since));

-- name: CountSessions :one
-- Live sessions, counted up to max_rows.
SELECT count(*) FROM (
    SELECT 1 FROM dashboard_sessions
    WHERE guild_id = sqlc.arg(guild_id) AND expires_at > sqlc.arg(now) AND seen_at > sqlc.arg(idle_since)
    LIMIT sqlc.arg(max_rows)
) live;

-- name: InsertAudit :exec
INSERT INTO dashboard_audit (guild_id, user_id, method, route, section, status, summary, at)
VALUES (sqlc.arg(guild_id), sqlc.arg(user_id), sqlc.arg(method), sqlc.arg(route), sqlc.narg(section),
        sqlc.arg(status), sqlc.narg(summary), sqlc.arg(at));
