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
-- cached edit is recorded when the text changed or a file was taken off (by ID: its signed URL
-- changes from event to event); an uncached one when fresh says the edit is new.
-- copied is DeleteMessage's.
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
    WHERE sqlc.arg(record)::boolean AND (old.content <> sqlc.arg(content) OR EXISTS (
        SELECT 1 FROM jsonb_array_elements(old.attachments) AS o
        WHERE NOT coalesce((o ->> 'forwarded')::boolean, false)
          AND NOT sqlc.arg(attachments)::jsonb @> jsonb_build_array(jsonb_build_object('id', o ->> 'id'))))
    UNION ALL
    SELECT sqlc.arg(guild_id), 'edited', sqlc.arg(message_id), sqlc.arg(channel_id), sqlc.narg(parent_id),
           sqlc.arg(author_id), sqlc.arg(author_name), sqlc.narg(author_avatar), false, '', '[]'::jsonb,
           sqlc.arg(content), sqlc.arg(attachments), sqlc.arg(created_at)
    WHERE sqlc.arg(record)::boolean AND sqlc.arg(fresh)::boolean AND NOT EXISTS (SELECT 1 FROM old)
)
SELECT message_id, guild_id, channel_id, parent_id, author_id, author_tag, author_name, author_avatar,
       author_bot, content, attachments, created_at, edited_at,
       EXISTS (SELECT 1 FROM attachment_copies AS a WHERE a.message_id = old.message_id AND a.state = 'stored') AS copied
FROM old;

-- name: DeleteMessage :one
-- Takes the message from the cache and records the delete in one statement (ADR 0013 §6). A cached
-- message by a bot, a webhook or this bot gets no row; an uncached one gets a row without text.
-- The parent is the event's when known (a thread cached after its message was), else the cache's;
-- a row cached before author_name existed is named by its username. copied: a file of it has a stored
-- copy.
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
       author_bot, content, attachments, created_at, edited_at,
       EXISTS (SELECT 1 FROM attachment_copies AS a WHERE a.message_id = gone.message_id AND a.state = 'stored') AS copied
FROM gone;

-- name: DeleteMessages :many
-- A bulk delete as one statement: the cached messages taken, oldest first, and every message
-- recorded by the rules of DeleteMessage, marked bulk. Its post links no copies, so copied isn't read. sent holds each ID's send time, by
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
       author_bot, content, attachments, created_at, edited_at, false::boolean AS copied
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
                           moderator_id, audit_entry_id, reason, before, event_at, names_folded)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
ON CONFLICT (audit_entry_id) WHERE audit_entry_id IS NOT NULL DO NOTHING;

-- name: SearchDeparted :many
-- People found by a recorded name (names_folded LIKE pattern, on the trigram index), one per
-- person: those whose matching rows are newest first, at most lim, each with their newest names
-- (on the person index). Rows without a username (an audit entry whose target nobody knew)
-- name no one.
SELECT h.user_id, n.username, n.global_name, n.nick, n.avatar
FROM (
    SELECT m.user_id, m.event_at, m.id
    FROM (
        SELECT DISTINCT ON (e.user_id) e.user_id, e.event_at, e.id
        FROM member_events AS e
        WHERE e.guild_id = sqlc.arg(guild_id) AND e.username <> '' AND e.names_folded LIKE sqlc.arg(pattern)
        ORDER BY e.user_id, e.event_at DESC, e.id DESC
    ) AS m
    ORDER BY m.event_at DESC, m.id DESC
    LIMIT sqlc.arg(lim)
) AS h
CROSS JOIN LATERAL (
    SELECT l.username, l.global_name, l.nick, l.avatar
    FROM member_events AS l
    WHERE l.guild_id = sqlc.arg(guild_id) AND l.user_id = h.user_id AND l.username <> ''
    ORDER BY l.event_at DESC, l.id DESC
    LIMIT 1
) AS n
ORDER BY h.event_at DESC, h.id DESC;

-- name: LastNames :many
-- A person's newest recorded names, on the person index; none without a row naming them.
SELECT e.username, e.global_name, e.nick, e.avatar
FROM member_events AS e
WHERE e.guild_id = sqlc.arg(guild_id) AND e.user_id = sqlc.arg(user_id) AND e.username <> ''
ORDER BY e.event_at DESC, e.id DESC
LIMIT 1;

-- name: MemberTimeline :many
-- A page of a person's member_events, newest first by (event_at, id), below the cursor when
-- after_at is given. A leave and the kick or ban that caused it are one event (ADR 0013 §7): the
-- kick or ban is returned as itself, and a left row isn't returned when it is the leave nearest
-- to a kick or ban of the person within 60 s (each kick or ban hides at most one leave). Decided
-- per row, so a page boundary can't split a pair, and every row keeps its own event_at for the
-- order, the cursor and the time shown.
SELECT e.id, e.kind, e.username, e.global_name, e.nick, e.flags, e.pending, e.moderator_id, e.reason,
       e.before, e.event_at
FROM member_events AS e
WHERE e.guild_id = sqlc.arg(guild_id) AND e.user_id = sqlc.arg(user_id)
  AND (sqlc.narg(after_at)::timestamptz IS NULL OR (e.event_at, e.id) < (sqlc.narg(after_at)::timestamptz, sqlc.arg(after_id)::bigint))
  AND NOT (e.kind = 'left' AND EXISTS (
      SELECT 1 FROM member_events AS k
      WHERE k.guild_id = e.guild_id AND k.user_id = e.user_id AND k.kind IN ('kicked', 'banned')
        AND k.event_at >= e.event_at - interval '60 seconds' AND k.event_at <= e.event_at + interval '60 seconds'
        AND e.id = (
            SELECT l.id FROM member_events AS l
            WHERE l.guild_id = k.guild_id AND l.user_id = k.user_id AND l.kind = 'left'
              AND l.event_at >= k.event_at - interval '60 seconds' AND l.event_at <= k.event_at + interval '60 seconds'
            ORDER BY abs(extract(epoch FROM l.event_at - k.event_at)), l.id
            LIMIT 1)))
ORDER BY e.event_at DESC, e.id DESC
LIMIT sqlc.arg(max_rows);

-- name: WasMember :one
-- Whether member_events records the person in the server once: any row but a ban or an unban,
-- which Discord also records for people who never joined.
SELECT EXISTS (
    SELECT 1 FROM member_events
    WHERE guild_id = sqlc.arg(guild_id) AND user_id = sqlc.arg(user_id) AND kind NOT IN ('banned', 'unbanned'));

-- name: UnfoldedMemberEvents :many
-- Rows recorded before migration 00023, whose names_folded the purge job still has to write, at
-- most lim, on their partial index.
SELECT id, username, global_name, nick
FROM member_events
WHERE names_folded IS NULL
ORDER BY id
LIMIT sqlc.arg(lim);

-- name: SetNamesFolded :exec
-- names_folded given as a JSON array of objects (id, folded), written only where still unwritten.
UPDATE member_events AS e
SET names_folded = s.folded
FROM jsonb_to_recordset(sqlc.arg(rows)::jsonb) AS s (id bigint, folded text)
WHERE e.id = s.id AND e.names_folded IS NULL;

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

-- name: LockFiles :exec
-- Held to the end of the transaction by whoever stores a file or deletes those without a row, so neither
-- misses what the other is about to commit. A statement of its own: the next one sees what was committed before.
SELECT pg_advisory_xact_lock(hashtextextended('attachment_files', 0));

-- name: StoreCopy :many
-- A copied attachment's row, before its file; removed for a file someone removed. No row: the attachment has
-- one. Under LockFiles.
INSERT INTO attachment_copies (attachment_id, guild_id, message_id, author_id, filename, sha256, size, content_type, state)
VALUES (sqlc.arg(attachment_id), sqlc.arg(guild_id), sqlc.arg(message_id), sqlc.arg(author_id), sqlc.arg(filename),
        sqlc.arg(sha256), sqlc.arg(size), sqlc.arg(content_type),
        CASE WHEN EXISTS (SELECT 1 FROM attachment_removed AS r WHERE r.sha256 = sqlc.arg(sha256)) THEN 'removed' ELSE 'stored' END)
ON CONFLICT (attachment_id) DO NOTHING
RETURNING state;

-- name: StoreFile :exec
-- A stored row's file, unless it is there already. The content is the first parameter: pgx's connection keeps
-- the last statement's until another with as many runs on it. Under LockFiles.
INSERT INTO attachment_files (content, sha256) VALUES ($1, $2) ON CONFLICT (sha256) DO NOTHING;

-- name: InsertAttachmentCopy :exec
-- The row of an attachment that wasn't stored; one that has a row keeps it.
INSERT INTO attachment_copies (attachment_id, guild_id, message_id, author_id, filename, state, size)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (attachment_id) DO NOTHING;

-- name: DeleteStoredAttachments :exec
-- Every stored row of these files.
DELETE FROM attachment_copies WHERE sha256 = ANY(sqlc.arg(sums)::bytea[]) AND state = 'stored';

-- name: DeleteAttachmentCopies :exec
DELETE FROM attachment_copies WHERE attachment_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: DeleteUnnamedFiles :execrows
-- The files no stored row names, at most lim, without one all. Under LockFiles.
DELETE FROM attachment_files
WHERE sha256 = ANY(ARRAY(
    SELECT f.sha256 FROM attachment_files AS f
    WHERE NOT EXISTS (SELECT 1 FROM attachment_copies AS a WHERE a.sha256 = f.sha256 AND a.state = 'stored')
    LIMIT sqlc.narg(lim)::bigint));

-- name: FailMissingFiles :execrows
-- The stored rows whose file isn't there: a dump without the contents was restored, or the file was in the
-- directory older versions kept them in.
UPDATE attachment_copies AS a SET state = 'failed', sha256 = NULL
WHERE a.state = 'stored' AND NOT EXISTS (SELECT 1 FROM attachment_files AS f WHERE f.sha256 = a.sha256);

-- name: FilesSize :one
-- The files and their bytes; octet_length reads no content.
SELECT count(*) AS files, coalesce(sum(octet_length(content)), 0)::bigint AS bytes FROM attachment_files;

-- name: FilePart :many
-- A part of a file: only the pages it is on are read. No row: the file is gone.
SELECT substring(content FROM sqlc.arg(start)::int FOR sqlc.arg(n)::int)::bytea AS part FROM attachment_files WHERE sha256 = sqlc.arg(sha256);

-- name: CopiesPage :many
-- The next copies by ID, each with whether it is still kept: while its message's cache row or one of
-- its message_log rows lists the file.
SELECT p.attachment_id,
       (EXISTS (SELECT 1 FROM message_cache AS c WHERE c.message_id = p.message_id
            AND c.attachments @> jsonb_build_array(jsonb_build_object('id', p.attachment_id::text)))
        OR EXISTS (SELECT 1 FROM message_log AS l WHERE l.message_id = p.message_id
            AND (l.attachments @> jsonb_build_array(jsonb_build_object('id', p.attachment_id::text))
                 OR l.after_attachments @> jsonb_build_array(jsonb_build_object('id', p.attachment_id::text))))
       )::boolean AS kept
FROM (
    SELECT a.attachment_id, a.message_id FROM attachment_copies AS a
    WHERE a.attachment_id > sqlc.arg(after) ORDER BY a.attachment_id LIMIT sqlc.arg(lim)
) AS p
ORDER BY p.attachment_id;

-- name: EvictionOrder :many
-- The files the budget drops next: those no logged message has first, then by their newest attachment.
SELECT a.sha256::bytea AS sum, coalesce(max(a.size), 0)::bigint AS size
FROM attachment_copies AS a
WHERE a.state = 'stored' AND a.sha256 IS NOT NULL
GROUP BY a.sha256
ORDER BY bool_or(EXISTS (SELECT 1 FROM message_log AS l WHERE l.message_id = a.message_id)), max(a.attachment_id)
LIMIT sqlc.arg(lim);

-- name: UncopiedMessages :many
-- Cached messages of people with files, sent from from_id up to (not including) before, newest first,
-- for the start's second try; CopiesOf says which files have a row.
SELECT m.message_id, m.guild_id, m.channel_id, m.author_id, m.attachments
FROM message_cache AS m
WHERE m.message_id >= sqlc.arg(from_id) AND m.message_id < sqlc.arg(before)
  AND NOT m.author_bot AND m.author_id <> sqlc.arg(self_id) AND m.attachments <> '[]'::jsonb
ORDER BY m.message_id DESC
LIMIT sqlc.arg(lim);

-- name: CopiesOf :many
-- The rows of these attachments.
SELECT attachment_id, message_id, state, size, content_type, filename, sha256
FROM attachment_copies
WHERE attachment_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: ListMessageLog :many
-- A page of the message log, newest first: ids in [from_id, before), the optional filters checked
-- on each row. Every list leaves out the rows of hidden channels (ignored and log channels, as
-- they are now), by the channel and by the thread's parent; hidden is never NULL (<> ALL(NULL)
-- is NULL, which would hide every row). Both bounds are on id, so the scan stays in the date range whatever the filters
-- match (ADR 0013 §6): the primary key or the guild's index, backward, both in id order. The guild
-- is matched with = and the order is id alone: with = ANY and the guild in the order, a generic
-- plan expects few rows between two bounds and sorts the whole range.
SELECT id, kind, message_id, channel_id, parent_id, author_id, author_name, author_avatar, cached, bulk,
       content, after, attachments, after_attachments, sent_at, at
FROM message_log
WHERE guild_id = sqlc.arg(guild_id) AND id < sqlc.arg(before) AND id >= sqlc.arg(from_id)
  AND channel_id <> ALL(sqlc.arg(hidden)::bigint[]) AND coalesce(parent_id, channel_id) <> ALL(sqlc.arg(hidden)::bigint[])
  AND (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind))
  AND (sqlc.narg(pattern)::text IS NULL OR content ILIKE sqlc.narg(pattern) OR after ILIKE sqlc.narg(pattern))
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);

-- name: ListMessageLogByAuthor :many
-- ListMessageLog for some authors: each author's newest rows on the author index, at most a page
-- each, then the newest page of those, so a page reads at most a page per author. channels, when
-- set, is checked on each row.
SELECT m.id, m.kind, m.message_id, m.channel_id, m.parent_id, m.author_id, m.author_name, m.author_avatar,
       m.cached, m.bulk, m.content, m.after, m.attachments, m.after_attachments, m.sent_at, m.at
FROM unnest(sqlc.arg(authors)::bigint[]) AS a (id)
CROSS JOIN LATERAL (
    SELECT l.id, l.kind, l.message_id, l.channel_id, l.parent_id, l.author_id, l.author_name, l.author_avatar,
           l.cached, l.bulk, l.content, l.after, l.attachments, l.after_attachments, l.sent_at, l.at
    FROM message_log AS l
    WHERE l.guild_id = sqlc.arg(guild_id) AND l.author_id = a.id
      AND l.id < sqlc.arg(before) AND l.id >= sqlc.arg(from_id)
      AND l.channel_id <> ALL(sqlc.arg(hidden)::bigint[])
      AND coalesce(l.parent_id, l.channel_id) <> ALL(sqlc.arg(hidden)::bigint[])
      AND (sqlc.narg(kind)::text IS NULL OR l.kind = sqlc.narg(kind))
      AND (sqlc.narg(pattern)::text IS NULL OR l.content ILIKE sqlc.narg(pattern) OR l.after ILIKE sqlc.narg(pattern))
      AND (sqlc.narg(channels)::bigint[] IS NULL OR coalesce(l.parent_id, l.channel_id) = ANY(sqlc.narg(channels)::bigint[]))
    ORDER BY l.id DESC
    LIMIT sqlc.arg(max_rows)
) AS m
ORDER BY m.id DESC
LIMIT sqlc.arg(max_rows);

-- name: ListMessageLogByChannel :many
-- ListMessageLog for some channels, each with its threads and forum posts
-- (coalesce(parent_id, channel_id)): each channel's newest rows on the channel index, at most a
-- page each, then the newest page of those.
SELECT m.id, m.kind, m.message_id, m.channel_id, m.parent_id, m.author_id, m.author_name, m.author_avatar,
       m.cached, m.bulk, m.content, m.after, m.attachments, m.after_attachments, m.sent_at, m.at
FROM unnest(sqlc.arg(channels)::bigint[]) AS c (id)
CROSS JOIN LATERAL (
    SELECT l.id, l.kind, l.message_id, l.channel_id, l.parent_id, l.author_id, l.author_name, l.author_avatar,
           l.cached, l.bulk, l.content, l.after, l.attachments, l.after_attachments, l.sent_at, l.at
    FROM message_log AS l
    WHERE l.guild_id = sqlc.arg(guild_id) AND coalesce(l.parent_id, l.channel_id) = c.id
      AND l.id < sqlc.arg(before) AND l.id >= sqlc.arg(from_id)
      AND l.channel_id <> ALL(sqlc.arg(hidden)::bigint[])
      AND coalesce(l.parent_id, l.channel_id) <> ALL(sqlc.arg(hidden)::bigint[])
      AND (sqlc.narg(kind)::text IS NULL OR l.kind = sqlc.narg(kind))
      AND (sqlc.narg(pattern)::text IS NULL OR l.content ILIKE sqlc.narg(pattern) OR l.after ILIKE sqlc.narg(pattern))
    ORDER BY l.id DESC
    LIMIT sqlc.arg(max_rows)
) AS m
ORDER BY m.id DESC
LIMIT sqlc.arg(max_rows);

-- name: ListMessageLogByMessage :many
-- One message's rows (its edit history and its delete), newest first, on the message index; the
-- other filters checked on each row.
SELECT id, kind, message_id, channel_id, parent_id, author_id, author_name, author_avatar, cached, bulk,
       content, after, attachments, after_attachments, sent_at, at
FROM message_log
WHERE message_id = sqlc.arg(message_id) AND guild_id = sqlc.arg(guild_id)
  AND id < sqlc.arg(before) AND id >= sqlc.arg(from_id)
  AND channel_id <> ALL(sqlc.arg(hidden)::bigint[]) AND coalesce(parent_id, channel_id) <> ALL(sqlc.arg(hidden)::bigint[])
  AND (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind))
  AND (sqlc.narg(pattern)::text IS NULL OR content ILIKE sqlc.narg(pattern) OR after ILIKE sqlc.narg(pattern))
  AND (sqlc.narg(authors)::bigint[] IS NULL OR author_id = ANY(sqlc.narg(authors)::bigint[]))
  AND (sqlc.narg(channels)::bigint[] IS NULL OR coalesce(parent_id, channel_id) = ANY(sqlc.narg(channels)::bigint[]))
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);

-- name: RemoveAttachment :execrows
-- Remove file: the hash refused from now on and its stored rows removed, together.
WITH refused AS (
    INSERT INTO attachment_removed AS r (sha256, guild_id, removed_by)
    VALUES (sqlc.arg(sha256), sqlc.arg(guild_id), sqlc.arg(removed_by))
    ON CONFLICT (sha256) DO NOTHING
)
UPDATE attachment_copies AS a SET state = 'removed' WHERE a.sha256 = sqlc.arg(sha256) AND a.state = 'stored';

-- name: ShownCopy :many
-- The copy a viewer may open, at most one row: its message was deleted or edited, and an entry the
-- message log shows (within the retention, in no hidden channel) lists the file.
SELECT a.sha256, a.state, a.filename, a.content_type, coalesce(a.size, 0)::bigint AS size
FROM attachment_copies AS a
WHERE a.attachment_id = sqlc.arg(attachment_id) AND a.guild_id = sqlc.arg(guild_id)
  AND EXISTS (
    SELECT 1 FROM message_log AS l
    WHERE l.message_id = a.message_id AND l.guild_id = a.guild_id AND l.at >= sqlc.arg(since)
      AND l.channel_id <> ALL(sqlc.arg(hidden)::bigint[]) AND coalesce(l.parent_id, l.channel_id) <> ALL(sqlc.arg(hidden)::bigint[])
      AND (l.attachments @> jsonb_build_array(jsonb_build_object('id', a.attachment_id::text))
           OR l.after_attachments @> jsonb_build_array(jsonb_build_object('id', a.attachment_id::text))));

-- name: DeleteMemberCached :exec
DELETE FROM message_cache WHERE author_id = sqlc.arg(user_id);

-- name: DeleteMemberLogged :exec
DELETE FROM message_log WHERE author_id = sqlc.arg(user_id)::bigint;

-- name: DeleteMemberCopies :exec
DELETE FROM attachment_copies WHERE author_id = sqlc.arg(user_id);

-- name: DeleteMemberEvents :exec
-- Without moderation the kicks, bans and unbans stay, for BlankMemberEvents.
DELETE FROM member_events
WHERE user_id = sqlc.arg(user_id) AND (sqlc.arg(moderation)::boolean OR kind NOT IN ('kicked', 'banned', 'unbanned'));

-- name: BlankMemberEvents :exec
-- names_folded is '' and not NULL, which the purge job would fill.
UPDATE member_events
SET username = '', global_name = NULL, nick = NULL, avatar = NULL, before = NULL, names_folded = ''
WHERE user_id = sqlc.arg(user_id);
