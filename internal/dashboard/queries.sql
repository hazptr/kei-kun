-- name: CreateSession :exec
INSERT INTO dashboard_sessions (token_hash, guild_id, user_id, display_name, avatar, admin, role_ids, permissions, owner,
                                username, timeout_until, created_at, seen_at, checked_at, expires_at)
VALUES (sqlc.arg(token_hash), sqlc.arg(guild_id), sqlc.arg(user_id), sqlc.arg(display_name), sqlc.narg(avatar),
        sqlc.arg(admin), sqlc.arg(role_ids)::bigint[], sqlc.arg(permissions), sqlc.arg(owner), sqlc.arg(username),
        sqlc.narg(timeout_until), sqlc.arg(now), sqlc.arg(now), sqlc.arg(now), sqlc.arg(expires_at));

-- name: GetSession :one
-- A live session: before its absolute end and seen since idle_since.
SELECT user_id, display_name, avatar, admin, role_ids, permissions, owner, username, timeout_until, created_at, seen_at,
       checked_at, expires_at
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
    avatar = sqlc.narg(avatar), role_ids = sqlc.arg(role_ids)::bigint[], permissions = sqlc.arg(permissions),
    owner = sqlc.arg(owner), username = sqlc.arg(username), timeout_until = sqlc.narg(timeout_until)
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

-- name: ListAudit :many
-- A page of the audit, newest first: ids below before, with the optional filters checked on each
-- row. The guild is matched with = ANY so it stays in the sort order: only the guild's own index
-- returns rows in it, where with guild_id = $1 the planner may walk the primary key through
-- another server's rows (one the deployment was bound to before). One bound on id only: a
-- second (a range) makes the generic plan expect few rows and sort them all.
SELECT id, user_id, method, route, section, status, summary, at
FROM dashboard_audit
WHERE guild_id = ANY(sqlc.arg(guilds)::bigint[]) AND id < sqlc.arg(before)
  AND (sqlc.narg(section)::text IS NULL OR section = sqlc.narg(section))
  AND (NOT sqlc.arg(failed)::boolean OR status >= 400)
ORDER BY guild_id, id DESC
LIMIT sqlc.arg(max_rows);

-- name: ListAuditByUser :many
-- ListAudit for one member, on the member's index.
SELECT id, user_id, method, route, section, status, summary, at
FROM dashboard_audit
WHERE guild_id = ANY(sqlc.arg(guilds)::bigint[]) AND user_id = sqlc.arg(user_id) AND id < sqlc.arg(before)
  AND (sqlc.narg(section)::text IS NULL OR section = sqlc.narg(section))
  AND (NOT sqlc.arg(failed)::boolean OR status >= 400)
ORDER BY guild_id, user_id, id DESC
LIMIT sqlc.arg(max_rows);

-- name: AuditFirstIDFrom :one
-- The id of the earliest row at or after from_at: a date range's lower id bound.
SELECT id FROM dashboard_audit
WHERE guild_id = sqlc.arg(guild_id) AND at >= sqlc.arg(from_at)
ORDER BY at, id
LIMIT 1;

-- name: AuditLastIDBefore :one
-- The id of the latest row before to_at: a date range's upper id bound.
SELECT id FROM dashboard_audit
WHERE guild_id = sqlc.arg(guild_id) AND at < sqlc.arg(to_at)
ORDER BY at DESC, id DESC
LIMIT 1;

-- name: DeleteMemberSessions :exec
DELETE FROM dashboard_sessions WHERE user_id = sqlc.arg(user_id);

-- name: DeleteMemberSignIns :exec
DELETE FROM dashboard_audit WHERE user_id = sqlc.arg(user_id) AND route = sqlc.arg(route);

-- name: BlankMemberAudit :exec
-- Takes a member's ID out of what staff did, but not out of the deletions themselves.
UPDATE dashboard_audit SET summary = regexp_replace(summary, '\m' || sqlc.arg(user_id)::bigint || '\M', '—', 'g')
WHERE summary ~ ('\m' || sqlc.arg(user_id)::bigint || '\M') AND route <> sqlc.arg(deletion);
