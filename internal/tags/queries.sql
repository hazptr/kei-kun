-- name: Version :one
-- The server's tag version (0 before its first write).
SELECT COALESCE((SELECT version FROM tag_state WHERE guild_id = $1), 0)::bigint AS version;

-- name: BumpVersion :exec
-- In every transaction that changes the server's tags or names, uses aside.
INSERT INTO tag_state (guild_id, version) VALUES ($1, 1)
ON CONFLICT (guild_id) DO UPDATE SET version = tag_state.version + 1;

-- name: LockState :exec
-- First in every transaction that changes the server's tags or names: it takes the server's
-- tag_state row lock (creating the row at version 0), so such writes run one at a time and a
-- cap counted after it holds until commit. The version moves only with BumpVersion.
INSERT INTO tag_state (guild_id, version) VALUES ($1, 0)
ON CONFLICT (guild_id) DO UPDATE SET version = tag_state.version;

-- name: AllNames :many
-- Every name of the server's tags with its tag, primary names first per tag: the index, the
-- export and the import's comparison.
SELECT t.id, n.name, lower(n.name)::text AS fold, n.is_primary, t.content, t.embed, t.owner_id, t.uses, t.created_at,
       t.updated_at, t.review, t.review_notes, t.allowed_roles, t.delete_call
FROM tags t
JOIN tag_names n ON n.tag_id = t.id AND n.guild_id = t.guild_id
WHERE t.guild_id = $1
ORDER BY t.id, n.is_primary DESC, n.name;

-- name: CountTags :one
SELECT count(*) FROM tags WHERE guild_id = $1;

-- name: FindName :one
SELECT tag_id, name, is_primary FROM tag_names WHERE guild_id = $1 AND lower(name) = lower(sqlc.arg(name)::text);

-- name: GetTag :one
SELECT id, content, embed, owner_id, uses, created_at, updated_at, updated_by, review, review_notes, allowed_roles,
       delete_call
FROM tags
WHERE guild_id = $1 AND id = $2;

-- name: TagNames :many
SELECT name, is_primary FROM tag_names WHERE guild_id = $1 AND tag_id = $2 ORDER BY is_primary DESC, name;

-- name: CountAliases :one
SELECT count(*) FROM tag_names WHERE guild_id = $1 AND tag_id = $2 AND NOT is_primary;

-- name: InsertTag :one
-- created_at, when given, is an imported tag's; uses and review_notes likewise.
INSERT INTO tags (guild_id, content, embed, owner_id, uses, review, review_notes, allowed_roles, delete_call, created_at,
                  updated_at)
VALUES ($1, $2, sqlc.narg(embed)::jsonb, $3, $4, $5, sqlc.arg(review_notes)::text[], sqlc.arg(allowed_roles)::bigint[],
        sqlc.arg(delete_call), COALESCE(sqlc.narg(created_at)::timestamptz, now()),
        COALESCE(sqlc.narg(created_at)::timestamptz, now()))
RETURNING id;

-- name: InsertName :exec
INSERT INTO tag_names (guild_id, name, tag_id, is_primary, created_by) VALUES ($1, $2, $3, $4, $5);

-- name: UpdateTag :execrows
-- The body, its embed and the options. An edit clears the review flag and its notes: the body is
-- someone's now.
UPDATE tags SET content = $3, embed = sqlc.narg(embed)::jsonb, updated_by = $4, review = sqlc.arg(review),
                review_notes = sqlc.arg(review_notes)::text[],
                allowed_roles = sqlc.arg(allowed_roles)::bigint[], delete_call = sqlc.arg(delete_call), updated_at = now()
WHERE guild_id = $1 AND id = $2;

-- name: DeleteTag :execrows
-- Its names go with it (ON DELETE CASCADE).
DELETE FROM tags WHERE guild_id = $1 AND id = $2;

-- name: DeleteAlias :execrows
-- Never the primary name: a tag's names all go only with the tag.
DELETE FROM tag_names
WHERE guild_id = $1 AND tag_id = $2 AND lower(name) = lower(sqlc.arg(name)::text) AND NOT is_primary;

-- name: AddUse :exec
UPDATE tags SET uses = uses + 1 WHERE guild_id = $1 AND id = $2;

-- name: ListTags :many
-- The dashboard's list: by primary name from after (exclusive), q matching a name (primary or
-- alias), the body or a text of the embed, already escaped for ILIKE, and only the tags the viewer
-- may use: a tag without allowed roles, one of roles among them, or every tag for a manager. At most
-- 1000 tags a server, so the q scan is small. An embed-only tag's preview is its embed's title and
-- description.
SELECT t.id, p.name,
       left(CASE WHEN t.content = '' THEN concat_ws(' ', t.embed->>'title', t.embed->>'description') ELSE t.content END,
            400)::text AS content,
       (t.embed IS NOT NULL)::boolean AS has_embed, t.owner_id, t.uses, t.updated_at, t.review,
       t.allowed_roles, t.delete_call,
       COALESCE((SELECT array_agg(a.name ORDER BY a.name) FROM tag_names a
                 WHERE a.guild_id = t.guild_id AND a.tag_id = t.id AND NOT a.is_primary), '{}')::text[] AS aliases
FROM tags t
JOIN tag_names p ON p.tag_id = t.id AND p.guild_id = t.guild_id AND p.is_primary
WHERE t.guild_id = $1
  AND (cardinality(t.allowed_roles) = 0 OR sqlc.arg(manager)::boolean OR t.allowed_roles && sqlc.arg(roles)::bigint[])
  AND (sqlc.narg(after)::text IS NULL OR p.name > sqlc.narg(after)::text)
  AND (sqlc.narg(q)::text IS NULL
       OR t.content ILIKE '%' || sqlc.narg(q)::text || '%'
       OR EXISTS (SELECT 1 FROM jsonb_path_query(t.embed, '$.** ? (@.type() == "string")') v
                  WHERE v #>> '{}' ILIKE '%' || sqlc.narg(q)::text || '%')
       OR EXISTS (SELECT 1 FROM tag_names n
                  WHERE n.guild_id = t.guild_id AND n.tag_id = t.id AND n.name ILIKE '%' || sqlc.narg(q)::text || '%'))
ORDER BY p.name
LIMIT sqlc.arg(lim);

-- name: Folds :many
-- SQL's lower() of each name, in order: how the import compares a file's names with the stored.
SELECT lower(n)::text AS fold
FROM unnest(sqlc.arg(names)::text[]) WITH ORDINALITY AS t(n, i)
ORDER BY i;
