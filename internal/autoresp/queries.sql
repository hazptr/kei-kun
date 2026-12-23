-- name: AllRules :many
-- Every rule of the server, oldest first: the compiled rules and the caps.
SELECT id, name, match_type, pattern, case_insensitive, allow_channel_ids, deny_channel_ids, ignored_role_ids,
       response_text, response_tag_id, reply, delete_trigger, cooldown_seconds, enabled, image_channel_ids,
       show_extension, uses, created_by, created_at, updated_at, updated_by
FROM autoresponses
WHERE guild_id = $1
ORDER BY id;

-- name: GetRule :one
SELECT id, name, match_type, pattern, case_insensitive, allow_channel_ids, deny_channel_ids, ignored_role_ids,
       response_text, response_tag_id, reply, delete_trigger, cooldown_seconds, enabled, image_channel_ids,
       show_extension, uses, created_by, created_at, updated_at, updated_by
FROM autoresponses
WHERE guild_id = $1 AND id = $2;

-- name: InsertRule :one
INSERT INTO autoresponses (guild_id, name, match_type, pattern, case_insensitive, allow_channel_ids, deny_channel_ids,
                           ignored_role_ids, response_text, reply, delete_trigger, cooldown_seconds, enabled, created_by,
                           image_channel_ids, show_extension, response_tag_id)
VALUES ($1, $2, $3, $4, $5, sqlc.arg(allow_channel_ids)::bigint[], sqlc.arg(deny_channel_ids)::bigint[],
        sqlc.arg(ignored_role_ids)::bigint[], $6, $7, $8, $9, $10, sqlc.arg(created_by)::bigint,
        sqlc.arg(image_channel_ids)::bigint[], sqlc.arg(show_extension), sqlc.narg(response_tag_id))
RETURNING id;

-- name: UpdateRule :execrows
UPDATE autoresponses
SET name = $3, match_type = $4, pattern = $5, case_insensitive = $6,
    allow_channel_ids = sqlc.arg(allow_channel_ids)::bigint[], deny_channel_ids = sqlc.arg(deny_channel_ids)::bigint[],
    ignored_role_ids = sqlc.arg(ignored_role_ids)::bigint[], response_text = $7, reply = $8, delete_trigger = $9, cooldown_seconds = $10, enabled = $11,
    image_channel_ids = sqlc.arg(image_channel_ids)::bigint[], show_extension = sqlc.arg(show_extension),
    response_tag_id = sqlc.narg(response_tag_id),
    updated_by = sqlc.arg(updated_by)::bigint, updated_at = now()
WHERE guild_id = $1 AND id = $2;

-- name: DeleteRule :execrows
DELETE FROM autoresponses WHERE guild_id = $1 AND id = $2;

-- name: AddUse :exec
UPDATE autoresponses SET uses = uses + 1 WHERE guild_id = $1 AND id = $2;

-- name: ListRules :many
-- The dashboard's list in match order: by match type (types is that order), then oldest first,
-- from (after_type, after_id) exclusive (0, 0 from the start); q matches a part of the name, the
-- pattern or the response without case ("" any), tag_ids the tags whose name does. At most 200 rules a server, so the scan is small.
SELECT id, name, match_type, pattern, coalesce(left(response_text, 400), '')::text AS response, response_tag_id, ignored_role_ids, uses, enabled, updated_at,
       (cardinality(image_channel_ids) > 0)::boolean AS reads_images,
       array_position(sqlc.arg(types)::text[], match_type)::int AS type_order
FROM autoresponses
WHERE guild_id = $1
  AND (array_position(sqlc.arg(types)::text[], match_type)::bigint, id) > (sqlc.arg(after_type)::bigint, sqlc.arg(after_id)::bigint)
  AND (sqlc.arg(q)::text = ''
       OR strpos(lower(name), lower(sqlc.arg(q)::text)) > 0
       OR strpos(lower(pattern), lower(sqlc.arg(q)::text)) > 0
       OR strpos(lower(response_text), lower(sqlc.arg(q)::text)) > 0
       OR response_tag_id = ANY(sqlc.arg(tag_ids)::bigint[]))
ORDER BY type_order, id
LIMIT sqlc.arg(lim);
