-- name: UpsertMessage :exec
INSERT INTO message_cache (message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name,
                           author_avatar, author_bot, content, attachments, created_at, edited_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (message_id) DO UPDATE SET
    content = EXCLUDED.content,
    attachments = EXCLUDED.attachments,
    edited_at = EXCLUDED.edited_at,
    author_tag = EXCLUDED.author_tag,
    author_name = EXCLUDED.author_name,
    author_avatar = EXCLUDED.author_avatar,
    parent_id = coalesce(EXCLUDED.parent_id, message_cache.parent_id);

-- name: EditMessage :one
-- Refreshes the cache and records the edit in one statement (ADR 0013 §6), returning the row as it
-- was before: every part of a statement sees the snapshot taken before any of its writes. A
-- cached edit is recorded when the text changed; an uncached one when fresh says the edit is new.
WITH old AS (
    SELECT message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name, author_avatar,
           author_bot, content, attachments, created_at, edited_at
    FROM message_cache
    WHERE message_cache.message_id = sqlc.arg(message_id)
), up AS (
    INSERT INTO message_cache (message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name,
                               author_avatar, author_bot, content, attachments, created_at, edited_at)
    VALUES (sqlc.arg(message_id), sqlc.arg(guild_id), sqlc.arg(channel_id), sqlc.narg(parent_id),
            sqlc.arg(author_id), sqlc.arg(author_tag), sqlc.arg(author_name), sqlc.narg(author_avatar),
            sqlc.arg(author_bot), sqlc.arg(content), sqlc.arg(attachments), sqlc.arg(created_at),
            sqlc.narg(edited_at))
    ON CONFLICT (message_id) DO UPDATE SET
        content = EXCLUDED.content,
        attachments = EXCLUDED.attachments,
        edited_at = EXCLUDED.edited_at,
        author_tag = EXCLUDED.author_tag,
        author_name = EXCLUDED.author_name,
        author_avatar = EXCLUDED.author_avatar,
        parent_id = coalesce(EXCLUDED.parent_id, message_cache.parent_id)
), logged AS (
    INSERT INTO message_log (guild_id, kind, message_id, channel_id, parent_id, author_id, author_name,
                             author_avatar, cached, content, attachments, after, after_attachments, sent_at)
    SELECT sqlc.arg(guild_id), 'edited', sqlc.arg(message_id), sqlc.arg(channel_id), sqlc.narg(parent_id),
           sqlc.arg(author_id), sqlc.arg(author_name), sqlc.narg(author_avatar), true, old.content,
           old.attachments, sqlc.arg(content), sqlc.arg(attachments), sqlc.arg(created_at)
    FROM old
    WHERE sqlc.arg(record)::boolean AND old.content <> sqlc.arg(content)
    UNION ALL
    SELECT sqlc.arg(guild_id), 'edited', sqlc.arg(message_id), sqlc.arg(channel_id), sqlc.narg(parent_id),
           sqlc.arg(author_id), sqlc.arg(author_name), sqlc.narg(author_avatar), false, '', '[]'::jsonb,
           sqlc.arg(content), sqlc.arg(attachments), sqlc.arg(created_at)
    WHERE sqlc.arg(record)::boolean AND sqlc.arg(fresh)::boolean AND NOT EXISTS (SELECT 1 FROM old)
)
SELECT message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name, author_avatar,
       author_bot, content, attachments, created_at, edited_at
FROM old;

-- name: DeleteMessage :one
-- Takes the message from the cache and records the delete in one statement (ADR 0013 §6). A cached
-- message by a bot, a webhook or this bot gets no row; an uncached one gets a row without text.
-- The parent is the event's when known (a thread cached after its message was), else the cache's;
-- a row cached before author_name existed is named by its username.
WITH gone AS (
    DELETE FROM message_cache
    WHERE message_cache.message_id = sqlc.arg(message_id)
    RETURNING message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name, author_avatar,
              author_bot, content, attachments, created_at, edited_at
), logged AS (
    INSERT INTO message_log (guild_id, kind, message_id, channel_id, parent_id, author_id, author_name,
                             author_avatar, cached, content, attachments, sent_at)
    SELECT gone.guild_id, 'deleted', gone.message_id, gone.channel_id,
           coalesce(sqlc.narg(parent_id)::bigint, gone.parent_id), gone.author_id,
           coalesce(nullif(gone.author_name, ''), gone.author_tag), gone.author_avatar, true, gone.content,
           gone.attachments, gone.created_at
    FROM gone
    WHERE sqlc.arg(record)::boolean AND NOT gone.author_bot AND gone.author_id <> sqlc.arg(self_id)::bigint
    UNION ALL
    SELECT sqlc.arg(guild_id)::bigint, 'deleted', sqlc.arg(message_id)::bigint, sqlc.arg(channel_id)::bigint,
           sqlc.narg(parent_id)::bigint, NULL::bigint, '', NULL::text, false, '', '[]'::jsonb,
           sqlc.arg(sent_at)::timestamptz
    WHERE sqlc.arg(record)::boolean AND NOT EXISTS (SELECT 1 FROM gone)
)
SELECT message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name, author_avatar,
       author_bot, content, attachments, created_at, edited_at
FROM gone;

-- name: DeleteMessages :many
-- A bulk delete as one statement: the cached messages taken, oldest first, and every message
-- recorded by the rules of DeleteMessage, marked bulk. sent holds each ID's send time, by
-- position.
WITH gone AS (
    DELETE FROM message_cache
    WHERE message_cache.message_id = ANY(sqlc.arg(ids)::bigint[])
    RETURNING message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name, author_avatar,
              author_bot, content, attachments, created_at, edited_at
), logged AS (
    INSERT INTO message_log (guild_id, kind, message_id, channel_id, parent_id, author_id, author_name,
                             author_avatar, cached, bulk, content, attachments, sent_at)
    SELECT gone.guild_id, 'deleted', gone.message_id, gone.channel_id,
           coalesce(sqlc.narg(parent_id)::bigint, gone.parent_id), gone.author_id,
           coalesce(nullif(gone.author_name, ''), gone.author_tag), gone.author_avatar, true, true, gone.content,
           gone.attachments, gone.created_at
    FROM gone
    WHERE sqlc.arg(record)::boolean AND NOT gone.author_bot AND gone.author_id <> sqlc.arg(self_id)::bigint
    UNION ALL
    SELECT sqlc.arg(guild_id)::bigint, 'deleted', u.id, sqlc.arg(channel_id)::bigint,
           sqlc.narg(parent_id)::bigint, NULL::bigint, '', NULL::text, false, true, '', '[]'::jsonb,
           (sqlc.arg(sent)::timestamptz[])[u.n]
    FROM unnest(sqlc.arg(ids)::bigint[]) WITH ORDINALITY AS u (id, n)
    WHERE sqlc.arg(record)::boolean AND u.id NOT IN (SELECT gone.message_id FROM gone)
)
SELECT message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name, author_avatar,
       author_bot, content, attachments, created_at, edited_at
FROM gone
ORDER BY message_id;

-- name: PurgeMessagesBatch :execrows
-- One batch of the purge: the oldest cached messages with an ID below below (a snowflake of the
-- cutoff time), at most lim.
-- = ANY(ARRAY(...)) rather than IN (...): IN plans as a hash semi join over a scan of the whole
-- table once many rows are past the cutoff; an array keeps it to primary key lookups.
DELETE FROM message_cache
WHERE message_id = ANY(ARRAY(
    SELECT c.message_id FROM message_cache AS c WHERE c.message_id < sqlc.arg(below) ORDER BY c.message_id
    LIMIT sqlc.arg(lim)));

-- name: MessageLogCutoff :one
-- The first id to keep: the oldest row recorded at or after cutoff, found on the at index; past
-- every row when none is that new; 0 on an empty table.
SELECT coalesce(
    (SELECT k.id FROM message_log AS k WHERE k.at >= sqlc.arg(cutoff) ORDER BY k.at, k.id LIMIT 1),
    (SELECT max(l.id) + 1 FROM message_log AS l),
    0)::bigint;

-- name: PurgeMessageLogBatch :execrows
-- One batch of the purge: the oldest rows below below, at most lim, by primary key.
-- = ANY(ARRAY(...)) for the reason PurgeMessagesBatch gives.
DELETE FROM message_log
WHERE id = ANY(ARRAY(SELECT l.id FROM message_log AS l WHERE l.id < sqlc.arg(below) ORDER BY l.id LIMIT sqlc.arg(lim)));

-- name: EstimateMessages :one
-- The planner's row estimate; -1 until the table was first analysed.
SELECT reltuples FROM pg_catalog.pg_class WHERE oid = to_regclass('message_cache');

-- name: InsertMemberEvent :exec
-- A replayed audit entry is a no-op (the partial unique index on audit_entry_id).
INSERT INTO member_events (guild_id, user_id, kind, username, global_name, nick, avatar, flags, pending,
                           moderator_id, audit_entry_id, reason, before, event_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT (audit_entry_id) WHERE audit_entry_id IS NOT NULL DO NOTHING;

-- name: MemberEventsCutoff :one
-- The purge's bound: the id of the earliest row recorded at or after cutoff, found on the at
-- index; past every row when none is that new; 0 on an empty table.
SELECT coalesce(
    (SELECT k.id FROM member_events AS k WHERE k.at >= sqlc.arg(cutoff) ORDER BY k.at, k.id LIMIT 1),
    (SELECT max(e.id) + 1 FROM member_events AS e),
    0)::bigint;

-- name: PurgeMemberEventsBatch :execrows
-- One batch of the purge: the oldest rows below below, at most lim, by primary key.
-- = ANY(ARRAY(...)) for the reason PurgeMessagesBatch gives.
DELETE FROM member_events
WHERE id = ANY(ARRAY(SELECT e.id FROM member_events AS e WHERE e.id < sqlc.arg(below) ORDER BY e.id LIMIT sqlc.arg(lim)));

-- name: AttachmentRemoved :one
-- Whether an Admin removed the file with this hash (ADR 0013 §16): it is never stored again.
SELECT EXISTS (SELECT 1 FROM attachment_removed WHERE sha256 = sqlc.arg(sha256));

-- name: InsertAttachmentCopy :execrows
-- An attachment's row; a second row for one attachment (a re-enqueued download) is a no-op.
INSERT INTO attachment_copies (attachment_id, guild_id, message_id, author_id, filename, state, sha256,
                               size, content_type)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (attachment_id) DO NOTHING;

-- name: DeleteStoredAttachments :execrows
-- Every stored row of the file with this hash, before the file is unlinked.
DELETE FROM attachment_copies WHERE sha256 = sqlc.arg(sha256) AND state = 'stored';
