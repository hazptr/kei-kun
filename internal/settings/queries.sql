-- name: GetSettings :one
-- The row, with how its version was written (its audit row's via).
SELECT s.value, s.version, s.updated_at, s.updated_by,
       coalesce((SELECT a.via FROM guild_settings_audit a
                 WHERE a.guild_id = s.guild_id AND a.grp = s.grp AND a.version = s.version), '')::text AS via
FROM guild_settings s
WHERE s.guild_id = sqlc.arg(guild_id) AND s.grp = sqlc.arg(grp);

-- name: LockSettings :one
-- The row a write patches, locked until the transaction ends, with how its version was written.
SELECT s.value, s.version, s.updated_at, s.updated_by,
       coalesce((SELECT a.via FROM guild_settings_audit a
                 WHERE a.guild_id = s.guild_id AND a.grp = s.grp AND a.version = s.version), '')::text AS via
FROM guild_settings s
WHERE s.guild_id = sqlc.arg(guild_id) AND s.grp = sqlc.arg(grp)
FOR UPDATE OF s;

-- name: SeedSettings :one
-- Version 1 of a group, unless another process seeded it first (no row).
INSERT INTO guild_settings (guild_id, grp, value, version)
VALUES (sqlc.arg(guild_id), sqlc.arg(grp), sqlc.arg(value)::jsonb, 1)
ON CONFLICT (guild_id, grp) DO NOTHING
RETURNING value, version, updated_at, updated_by;

-- name: UpdateSettings :one
-- The next version, only on top of base_version (no row otherwise).
UPDATE guild_settings
SET value = sqlc.arg(value)::jsonb, version = version + 1, updated_at = now(), updated_by = sqlc.narg(updated_by)::bigint
WHERE guild_id = sqlc.arg(guild_id) AND grp = sqlc.arg(grp) AND version = sqlc.arg(base_version)
RETURNING value, version, updated_at, updated_by;

-- name: InsertAudit :exec
INSERT INTO guild_settings_audit (guild_id, grp, version, value, actor_id, via, at)
VALUES (sqlc.arg(guild_id), sqlc.arg(grp), sqlc.arg(version), sqlc.arg(value)::jsonb, sqlc.narg(actor_id)::bigint,
        sqlc.arg(via)::text, sqlc.arg(at)::timestamptz);

-- name: ListAudit :many
-- A group's versions, newest first, each with the document it replaced (NULL for the seed);
-- only those below before_version when that is set.
SELECT version, value, before, actor_id, via, at FROM (
    SELECT version, value, (lag(value) OVER (ORDER BY version))::jsonb AS before, actor_id, via, at
    FROM guild_settings_audit
    WHERE guild_id = sqlc.arg(guild_id) AND grp = sqlc.arg(grp)
) history
WHERE sqlc.narg(before_version)::bigint IS NULL OR version < sqlc.narg(before_version)::bigint
ORDER BY version DESC
LIMIT sqlc.arg(max_rows);

-- name: ListRevisions :many
-- Every group's versions but those of the groups in left_out, newest first, each with the document
-- it replaced (NULL for a group's first); every filter is optional, and before_at with before_grp
-- and before_version continue below that row. The page's rows are picked before their predecessors
-- are looked up.
SELECT page.grp, page.version, page.value, prev.value AS before, page.actor_id, page.via, page.at
FROM (
    SELECT a.grp, a.version, a.value, a.actor_id, a.via, a.at
    FROM guild_settings_audit a
    WHERE a.guild_id = sqlc.arg(guild_id)
      AND a.grp <> ALL (sqlc.arg(left_out)::text[])
      AND (sqlc.narg(grp)::text IS NULL OR a.grp = sqlc.narg(grp)::text)
      AND (sqlc.narg(actor_id)::bigint IS NULL OR a.actor_id = sqlc.narg(actor_id)::bigint)
      AND (sqlc.narg(from_at)::timestamptz IS NULL OR a.at >= sqlc.narg(from_at)::timestamptz)
      AND (sqlc.narg(to_at)::timestamptz IS NULL OR a.at < sqlc.narg(to_at)::timestamptz)
      AND (sqlc.narg(before_at)::timestamptz IS NULL
           OR (a.at, a.grp COLLATE "C", a.version)
              < (sqlc.narg(before_at)::timestamptz, sqlc.arg(before_grp)::text COLLATE "C", sqlc.arg(before_version)::bigint))
    ORDER BY a.at DESC, a.grp COLLATE "C" DESC, a.version DESC
    LIMIT sqlc.arg(max_rows)
) page
LEFT JOIN LATERAL (
    SELECT p.value
    FROM guild_settings_audit p
    WHERE p.guild_id = sqlc.arg(guild_id) AND p.grp = page.grp AND p.version < page.version
    ORDER BY p.version DESC
    LIMIT 1
) prev ON true
ORDER BY page.at DESC, page.grp COLLATE "C" DESC, page.version DESC;

-- name: SettingSince :many
-- When a setting took the value it has: the first version after the last with another value, or
-- without one. No row for a group without history.
SELECT a.at
FROM guild_settings_audit a
WHERE a.guild_id = sqlc.arg(guild_id) AND a.grp = sqlc.arg(grp) AND a.version > coalesce((
    SELECT max(b.version)
    FROM guild_settings_audit b
    JOIN guild_settings s ON s.guild_id = b.guild_id AND s.grp = b.grp
    WHERE b.guild_id = sqlc.arg(guild_id) AND b.grp = sqlc.arg(grp)
      AND b.value -> sqlc.arg(key)::text IS DISTINCT FROM s.value -> sqlc.arg(key)::text), 0)
ORDER BY a.version
LIMIT 1;

-- name: ListGuilds :many
-- The servers with settings, bound or not.
SELECT DISTINCT guild_id FROM guild_settings ORDER BY guild_id;
