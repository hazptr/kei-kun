-- name: CreateCase :one
-- Numbering and insert are one statement, so a rejected case uses up no number. The counter
-- row's lock serialises concurrent cases of one guild until their transactions end.
WITH next AS (
    INSERT INTO case_counters (guild_id, last_number) VALUES (sqlc.arg(guild_id), 1)
    ON CONFLICT (guild_id) DO UPDATE SET last_number = case_counters.last_number + 1
    RETURNING last_number
)
INSERT INTO cases (guild_id, number, action, target_id, moderator_id, reason, source, expires_at, dm, extra)
SELECT sqlc.arg(guild_id), next.last_number, sqlc.arg(action)::text, sqlc.arg(target_id)::bigint,
       sqlc.arg(moderator_id)::bigint, sqlc.narg(reason)::text, sqlc.arg(source)::text,
       sqlc.narg(expires_at)::timestamptz, sqlc.narg(dm)::text, sqlc.arg(extra)::jsonb
FROM next
RETURNING *;

-- name: CreateAuditCase :one
-- CreateCase for an audit log entry. One recorded already takes no number and gives no row. One that
-- another transaction is recording fails on cases_audit_entry_idx once that commits.
WITH next AS (
    INSERT INTO case_counters (guild_id, last_number)
    SELECT sqlc.arg(guild_id)::bigint, 1
    WHERE NOT EXISTS (SELECT 1 FROM cases WHERE audit_entry_id = sqlc.arg(audit_entry_id)::bigint)
    ON CONFLICT (guild_id) DO UPDATE SET last_number = case_counters.last_number + 1
    RETURNING last_number
)
INSERT INTO cases (guild_id, number, action, target_id, moderator_id, reason, source, expires_at, audit_entry_id, extra)
SELECT sqlc.arg(guild_id)::bigint, next.last_number, sqlc.arg(action)::text, sqlc.arg(target_id)::bigint,
       sqlc.arg(moderator_id)::bigint, sqlc.narg(reason)::text, 'audit', sqlc.narg(expires_at)::timestamptz,
       sqlc.arg(audit_entry_id)::bigint, '{}'::jsonb
FROM next
RETURNING *;

-- name: GetCase :one
SELECT * FROM cases WHERE guild_id = sqlc.arg(guild_id) AND number = sqlc.arg(number);

-- name: GetCaseByID :one
SELECT * FROM cases WHERE id = sqlc.arg(id);

-- name: ListCasesByID :many
SELECT * FROM cases WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- name: ListTimeoutsEnding :many
-- Each member's newest timeout ending within a second of the end beside them, read through
-- cases_target_idx.
SELECT c.* FROM generate_subscripts(sqlc.arg(targets)::bigint[], 1) AS t (i)
CROSS JOIN LATERAL (
    SELECT * FROM cases
    WHERE guild_id = sqlc.arg(guild_id) AND target_id = (sqlc.arg(targets)::bigint[])[t.i] AND action = 'timeout'
      AND expires_at BETWEEN (sqlc.arg(ends)::timestamptz[])[t.i] - interval '1 second'
                         AND (sqlc.arg(ends)::timestamptz[])[t.i] + interval '1 second'
    ORDER BY number DESC
    LIMIT 1
) c;

-- name: ListTargetCases :many
-- A page of a member's cases, newest first.
SELECT * FROM cases
WHERE guild_id = sqlc.arg(guild_id) AND target_id = sqlc.arg(target_id)
ORDER BY number DESC
LIMIT sqlc.arg(page_size) OFFSET sqlc.arg(page_offset);

-- name: CountTargetCases :one
SELECT count(*)::bigint FROM cases WHERE guild_id = sqlc.arg(guild_id) AND target_id = sqlc.arg(target_id);

-- name: UpdateCaseReason :one
-- With a base, no row unless the reason is still base, or is the new one already.
UPDATE cases
SET reason = sqlc.narg(reason)::text, reason_edited_by = sqlc.arg(edited_by)::bigint,
    reason_edited_at = sqlc.arg(edited_at)::timestamptz
WHERE guild_id = sqlc.arg(guild_id) AND number = sqlc.arg(number)
  AND (sqlc.narg(base)::text IS NULL
    OR coalesce(reason, '') IN (sqlc.narg(base)::text, coalesce(sqlc.narg(reason)::text, '')))
RETURNING *;

-- name: SetLogMessage :one
-- Returns the case as it is now, which a reason edit may have changed since the post was built.
UPDATE cases
SET log_channel_id = sqlc.arg(log_channel_id)::bigint, log_message_id = sqlc.arg(log_message_id)::bigint,
    log_extra = sqlc.arg(log_extra)::jsonb
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: ClearLogMessage :execrows
-- Forgets a post that is gone from Discord, unless the case has since recorded another.
UPDATE cases SET log_channel_id = NULL, log_message_id = NULL, log_extra = '[]'::jsonb
WHERE id = sqlc.arg(id) AND log_message_id = sqlc.arg(log_message_id)::bigint;

-- name: SetCaseDM :execrows
UPDATE cases SET dm = sqlc.narg(dm)::text WHERE id = sqlc.arg(id);

-- name: CloseCase :one
-- Only an open temporary ban: a case ends once.
UPDATE cases SET active = false, extra = extra || sqlc.arg(ended)::jsonb
WHERE id = sqlc.arg(id) AND action = 'tempban' AND active
RETURNING *;

-- name: FirstBanSince :one
-- The first ban of a user the bot itself recorded after a time. Not a softban: it leaves no ban.
SELECT * FROM cases
WHERE guild_id = sqlc.arg(guild_id) AND target_id = sqlc.arg(target_id) AND action = 'ban'
  AND source <> 'audit' AND created_at > sqlc.arg(since)
ORDER BY number
LIMIT 1;

-- name: CountRecentCases :one
-- A member's cases of one source whose end (expires_at, else created_at) is within the window
-- before now(): the database's clock, the one created_at was written with.
SELECT count(*)::bigint FROM cases
WHERE guild_id = sqlc.arg(guild_id) AND target_id = sqlc.arg(target_id) AND source = sqlc.arg(source)
  AND coalesce(expires_at, created_at) > now() - sqlc.arg(window_micros)::bigint * interval '1 microsecond';

-- name: LastCaseWithin :one
-- When a member's newest case of one action was opened, within the window before now(): the
-- database's clock, the one created_at was written with.
SELECT created_at FROM cases
WHERE guild_id = sqlc.arg(guild_id) AND target_id = sqlc.arg(target_id) AND action = sqlc.arg(action)
  AND created_at > now() - sqlc.arg(window_micros)::bigint * interval '1 microsecond'
ORDER BY created_at DESC
LIMIT 1;

-- The dashboard's case search (ADR 0013 §5). Each query walks one index in number order, newest
-- first, between the bounds (after inclusive, before exclusive), and checks the other filters on
-- each row, the date range's times among them (the bounds only narrow the walk); Search picks the
-- query. A filter set (targets, moderators, actions) is walked one
-- value at a time, each walk stopping at a page, and the walks merged: one index scan per value,
-- however many cases the others have.

-- name: SearchCases :many
-- No member, moderator, action or long text: the guild's cases by number.
SELECT * FROM cases
WHERE guild_id = sqlc.arg(guild_id) AND number < sqlc.arg(before) AND number >= sqlc.arg(after)
  AND (sqlc.narg(moderators)::bigint[] IS NULL OR moderator_id = ANY(sqlc.narg(moderators)::bigint[]))
  AND (sqlc.narg(actions)::text[] IS NULL OR action = ANY(sqlc.narg(actions)::text[]))
  AND (sqlc.narg(sources)::text[] IS NULL OR source = ANY(sqlc.narg(sources)::text[]))
  AND (NOT sqlc.arg(active)::boolean OR expires_at > now())
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR created_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR created_at < sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(pattern)::text IS NULL OR reason ILIKE sqlc.narg(pattern)::text)
ORDER BY number DESC
LIMIT sqlc.arg(max_rows);

-- name: SearchCasesByTarget :many
-- Members' cases, each member's through cases_target_idx.
SELECT c.* FROM unnest(sqlc.arg(targets)::bigint[]) AS t (id)
CROSS JOIN LATERAL (
    SELECT * FROM cases
    WHERE guild_id = sqlc.arg(guild_id) AND target_id = t.id
      AND number < sqlc.arg(before) AND number >= sqlc.arg(after)
      AND (sqlc.narg(moderators)::bigint[] IS NULL OR moderator_id = ANY(sqlc.narg(moderators)::bigint[]))
      AND (sqlc.narg(actions)::text[] IS NULL OR action = ANY(sqlc.narg(actions)::text[]))
      AND (sqlc.narg(sources)::text[] IS NULL OR source = ANY(sqlc.narg(sources)::text[]))
      AND (NOT sqlc.arg(active)::boolean OR expires_at > now())
      AND (sqlc.narg(from_at)::timestamptz IS NULL OR created_at >= sqlc.narg(from_at)::timestamptz)
      AND (sqlc.narg(to_at)::timestamptz IS NULL OR created_at < sqlc.narg(to_at)::timestamptz)
      AND (sqlc.narg(pattern)::text IS NULL OR reason ILIKE sqlc.narg(pattern)::text)
    ORDER BY number DESC
    LIMIT sqlc.arg(max_rows)
) c
ORDER BY c.number DESC
LIMIT sqlc.arg(max_rows);

-- name: SearchCasesByModerator :many
-- Moderators' cases, each moderator's through cases_moderator_idx.
SELECT c.* FROM unnest(sqlc.arg(moderators)::bigint[]) AS m (id)
CROSS JOIN LATERAL (
    SELECT * FROM cases
    WHERE guild_id = sqlc.arg(guild_id) AND moderator_id = m.id
      AND number < sqlc.arg(before) AND number >= sqlc.arg(after)
      AND (sqlc.narg(actions)::text[] IS NULL OR action = ANY(sqlc.narg(actions)::text[]))
      AND (sqlc.narg(sources)::text[] IS NULL OR source = ANY(sqlc.narg(sources)::text[]))
      AND (NOT sqlc.arg(active)::boolean OR expires_at > now())
      AND (sqlc.narg(from_at)::timestamptz IS NULL OR created_at >= sqlc.narg(from_at)::timestamptz)
      AND (sqlc.narg(to_at)::timestamptz IS NULL OR created_at < sqlc.narg(to_at)::timestamptz)
      AND (sqlc.narg(pattern)::text IS NULL OR reason ILIKE sqlc.narg(pattern)::text)
    ORDER BY number DESC
    LIMIT sqlc.arg(max_rows)
) c
ORDER BY c.number DESC
LIMIT sqlc.arg(max_rows);

-- name: SearchCasesByAction :many
-- Cases of some actions, each action's through cases_action_idx.
SELECT c.* FROM unnest(sqlc.arg(actions)::text[]) AS a (action)
CROSS JOIN LATERAL (
    SELECT * FROM cases
    WHERE guild_id = sqlc.arg(guild_id) AND cases.action = a.action
      AND number < sqlc.arg(before) AND number >= sqlc.arg(after)
      AND (sqlc.narg(sources)::text[] IS NULL OR source = ANY(sqlc.narg(sources)::text[]))
      AND (NOT sqlc.arg(active)::boolean OR expires_at > now())
      AND (sqlc.narg(from_at)::timestamptz IS NULL OR created_at >= sqlc.narg(from_at)::timestamptz)
      AND (sqlc.narg(to_at)::timestamptz IS NULL OR created_at < sqlc.narg(to_at)::timestamptz)
      AND (sqlc.narg(pattern)::text IS NULL OR reason ILIKE sqlc.narg(pattern)::text)
    ORDER BY number DESC
    LIMIT sqlc.arg(max_rows)
) c
ORDER BY c.number DESC
LIMIT sqlc.arg(max_rows);

-- name: SearchCasesByText :many
-- Cases whose reason matches a pattern of three or more characters, through the trigram index.
SELECT * FROM cases
WHERE guild_id = sqlc.arg(guild_id) AND reason ILIKE sqlc.arg(pattern)::text
  AND number < sqlc.arg(before) AND number >= sqlc.arg(after)
  AND (sqlc.narg(moderators)::bigint[] IS NULL OR moderator_id = ANY(sqlc.narg(moderators)::bigint[]))
  AND (sqlc.narg(actions)::text[] IS NULL OR action = ANY(sqlc.narg(actions)::text[]))
  AND (sqlc.narg(sources)::text[] IS NULL OR source = ANY(sqlc.narg(sources)::text[]))
  AND (NOT sqlc.arg(active)::boolean OR expires_at > now())
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR created_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR created_at < sqlc.narg(to_at)::timestamptz)
ORDER BY number DESC
LIMIT sqlc.arg(max_rows);

-- name: CaseFirstNumberFrom :one
-- The number of the earliest case opened at or after from_at: a date range's lower bound.
SELECT number FROM cases
WHERE guild_id = sqlc.arg(guild_id) AND created_at >= sqlc.arg(from_at)
ORDER BY created_at, number
LIMIT 1;

-- name: CaseLastNumberBefore :one
-- The number of the latest case opened before to_at: a date range's upper bound.
SELECT number FROM cases
WHERE guild_id = sqlc.arg(guild_id) AND created_at < sqlc.arg(to_at)
ORDER BY created_at DESC, number DESC
LIMIT 1;

-- name: CaseFirstNumberSince :one
-- The number of the earliest case opened within the window before now() (the database's clock,
-- the one created_at is written with): the running timeouts' lower bound.
SELECT number FROM cases
WHERE guild_id = sqlc.arg(guild_id)
  AND created_at >= now() - sqlc.arg(window_micros)::bigint * interval '1 microsecond'
ORDER BY created_at, number
LIMIT 1;

-- name: DeleteMember :exec
-- A temporary ban still in force keeps its case, which its end closes, and the member's bans, one of
-- which may have made it permanent (FirstBanSince).
DELETE FROM cases AS c WHERE c.target_id = sqlc.arg(target_id) AND NOT (c.action = 'tempban' AND c.active)
  AND NOT (c.action = 'ban' AND EXISTS (
      SELECT 1 FROM cases AS t
      WHERE t.guild_id = c.guild_id AND t.target_id = c.target_id AND t.action = 'tempban' AND t.active));
