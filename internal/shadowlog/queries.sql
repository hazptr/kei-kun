-- name: InsertEntries :exec
-- Entries in the order given, as a JSON array of objects.
INSERT INTO shadow_log (guild_id, module, kind, at, channel_id, place_id, private_thread, message_id, user_ids, content, detail)
SELECT sqlc.arg(guild_id), e.module, e.kind, e.at, e.channel_id, e.place_id, e.private_thread, e.message_id, e.user_ids,
       e.content, e.detail
FROM jsonb_to_recordset(sqlc.arg(entries)::jsonb)
    AS e (n int, module text, kind text, at timestamptz, channel_id bigint, place_id bigint, private_thread boolean,
          message_id bigint, user_ids bigint[], content text, detail jsonb)
ORDER BY e.n;

-- name: BlankMessages :exec
-- The messages were deleted in Discord: their entries lose the texts, and say so.
UPDATE shadow_log SET content = '', detail = (detail - 'text') || '{"deleted": true}'
WHERE message_id = ANY(sqlc.arg(messages)::bigint[]) AND NOT detail @> '{"deleted": true}';

-- name: BlankChannels :exec
-- The threads or channels were deleted in Discord, and with them the messages in them.
UPDATE shadow_log SET content = '', detail = (detail - 'text') || '{"deleted": true}'
WHERE channel_id = ANY(sqlc.arg(channels)::bigint[]) AND message_id IS NOT NULL AND NOT detail @> '{"deleted": true}';

-- name: DeleteOlder :execrows
-- Of every server: one the bot was bound to before counts too.
DELETE FROM shadow_log WHERE at < sqlc.arg(cutoff);

-- name: DeleteBeyond :execrows
-- A module's entries past its newest sqlc.arg(keep).
DELETE FROM shadow_log AS s
WHERE s.guild_id = sqlc.arg(guild_id) AND s.module = sqlc.arg(module) AND s.id <= (
    SELECT k.id FROM shadow_log AS k
    WHERE k.guild_id = sqlc.arg(guild_id) AND k.module = sqlc.arg(module)
    ORDER BY k.id DESC OFFSET sqlc.arg(keep) LIMIT 1);

-- name: Modules :many
SELECT DISTINCT module FROM shadow_log WHERE guild_id = sqlc.arg(guild_id) ORDER BY module;

-- name: Entries :many
-- The dashboard's list, newest first. Without sqlc.arg(sees_all), an entry of a channel only when its
-- place is in visible, and of a private thread in managed.
SELECT id, module, kind, at, channel_id, message_id, user_ids, content, detail
FROM shadow_log
WHERE guild_id = sqlc.arg(guild_id) AND id < sqlc.arg(before)
  AND (sqlc.arg(sees_all)::boolean OR channel_id IS NULL
       OR place_id = ANY(sqlc.arg(managed)::bigint[])
       OR (NOT private_thread AND place_id = ANY(sqlc.arg(visible)::bigint[])))
  AND (sqlc.narg(module)::text IS NULL OR module = sqlc.narg(module)::text)
  AND (sqlc.narg(user_id)::bigint IS NULL OR sqlc.narg(user_id)::bigint = ANY(user_ids))
  AND at >= sqlc.arg(from_at)::timestamptz
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR at < sqlc.narg(to_at)::timestamptz)
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);

-- name: DeleteMember :exec
-- The entries about a member, and those whose detail names them.
DELETE FROM shadow_log WHERE user_ids @> ARRAY[sqlc.arg(user_id)::bigint] OR detail::text ~ ('\m' || sqlc.arg(user_id)::bigint || '\M');
