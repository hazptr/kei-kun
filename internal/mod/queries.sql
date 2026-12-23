-- The ends of temporary bans (ADR 0025 §2, §3). Every change names the pending row and, where the
-- end matters, the end it was decided on (run_at): no row back means someone else was first.

-- name: InsertUnban :one
-- The marker names the row, so its ID is drawn first.
WITH next AS (SELECT nextval('scheduled_actions_id_seq'::regclass)::bigint AS id)
INSERT INTO scheduled_actions (id, guild_id, action, target_id, payload, run_at, wake_at)
SELECT next.id, sqlc.arg(guild_id)::bigint, 'unban', sqlc.arg(target_id)::bigint,
       sqlc.arg(payload)::jsonb || jsonb_build_object('marker', sqlc.arg(marker)::text || ' ' || next.id::text),
       sqlc.arg(run_at)::timestamptz, sqlc.arg(wake_at)::timestamptz
FROM next
RETURNING *;

-- name: GetPendingUnban :one
SELECT * FROM scheduled_actions
WHERE guild_id = sqlc.arg(guild_id) AND target_id = sqlc.arg(target_id) AND action = 'unban' AND state = 'pending';

-- name: NextUnban :one
-- The row to look at now: one whose end has come first, then the one waiting longest.
SELECT * FROM scheduled_actions
WHERE guild_id = sqlc.arg(guild_id) AND action = 'unban' AND state = 'pending' AND wake_at <= sqlc.arg(now)::timestamptz
ORDER BY run_at > sqlc.arg(now)::timestamptz, wake_at, id
LIMIT 1;

-- name: NextUnbanWake :one
SELECT wake_at FROM scheduled_actions
WHERE guild_id = sqlc.arg(guild_id) AND action = 'unban' AND state = 'pending'
ORDER BY wake_at
LIMIT 1;

-- name: SetUnbanCase :one
-- The case of a ban that stands, opened once. The next look is at its end, unless something asked
-- for one since wake_at was read (looked), as in every change below that moves it.
UPDATE scheduled_actions
SET case_id = sqlc.arg(case_id)::bigint, wake_at = CASE WHEN wake_at = sqlc.arg(looked) THEN run_at ELSE wake_at END
WHERE id = sqlc.arg(id) AND state = 'pending' AND case_id IS NULL
RETURNING *;

-- name: SetUnbanDM :execrows
UPDATE scheduled_actions SET payload = payload || jsonb_build_object('dm', sqlc.arg(dm)::text)
WHERE id = sqlc.arg(id) AND state = 'pending' AND case_id IS NULL;

-- name: MoveUnban :execrows
-- Another end, and the case that says so: a start or a failure of the old end no longer counts.
UPDATE scheduled_actions
SET case_id = sqlc.arg(case_id)::bigint, run_at = sqlc.arg(new_run_at)::timestamptz,
    wake_at = CASE WHEN wake_at = sqlc.arg(looked) THEN sqlc.arg(new_run_at)::timestamptz ELSE wake_at END,
    started_at = NULL, attempts = 0, last_error = NULL
WHERE id = sqlc.arg(id) AND state = 'pending' AND run_at = sqlc.arg(run_at);

-- name: EndUnban :execrows
UPDATE scheduled_actions SET state = sqlc.arg(state), finished_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND state = 'pending' AND run_at = sqlc.arg(run_at);

-- name: StartUnban :execrows
-- The bot is about to lift the ban, whose case is open.
UPDATE scheduled_actions SET started_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND state = 'pending' AND run_at = sqlc.arg(run_at) AND run_at <= sqlc.arg(now)::timestamptz
  AND case_id IS NOT NULL;

-- name: StopUnban :execrows
-- Discord refused to lift it, so a later unban isn't the bot's.
UPDATE scheduled_actions SET started_at = NULL WHERE id = sqlc.arg(id) AND state = 'pending';

-- name: SetUnbanLooked :execrows
-- A look that found the ban as it should be.
UPDATE scheduled_actions
SET attempts = 0, last_error = NULL, wake_at = CASE WHEN wake_at = sqlc.arg(looked) THEN run_at ELSE wake_at END
WHERE id = sqlc.arg(id) AND state = 'pending';

-- name: SetUnbanFailed :one
-- A look or a lift that failed; an earlier look asked for meanwhile stays.
UPDATE scheduled_actions
SET attempts = attempts + 1, last_error = sqlc.arg(last_error)::text,
    wake_at = CASE WHEN wake_at = sqlc.arg(looked) THEN sqlc.arg(retry_at)::timestamptz ELSE wake_at END
WHERE id = sqlc.arg(id) AND state = 'pending'
RETURNING attempts;

-- name: DelayUnban :execrows
UPDATE scheduled_actions SET wake_at = sqlc.arg(wake_at)
WHERE id = sqlc.arg(id) AND state = 'pending' AND wake_at = sqlc.arg(looked);

-- name: WakeUnban :execrows
-- A look at once. wake_at always changes, and only ever goes back, so a look under way that
-- started from the old value can't take this one for done.
UPDATE scheduled_actions SET wake_at = least(sqlc.arg(now)::timestamptz, wake_at - interval '1 microsecond')
WHERE guild_id = sqlc.arg(guild_id) AND target_id = sqlc.arg(target_id) AND action = 'unban' AND state = 'pending';

-- name: ListUnbans :many
-- The temporary bans that haven't ended, the first to end first, after a row of that order.
SELECT * FROM scheduled_actions
WHERE guild_id = sqlc.arg(guild_id) AND action = 'unban' AND state = 'pending'
  AND (sqlc.narg(target_id)::bigint IS NULL OR target_id = sqlc.narg(target_id)::bigint)
  AND (run_at, id) > (sqlc.arg(after_run_at)::timestamptz, sqlc.arg(after_id)::bigint)
ORDER BY run_at, id
LIMIT sqlc.arg(max_rows);

-- name: CountUnbans :one
SELECT count(*)::bigint AS pending, (count(*) FILTER (WHERE attempts >= sqlc.arg(failing)::integer))::bigint AS failing
FROM scheduled_actions
WHERE guild_id = sqlc.arg(guild_id) AND action = 'unban' AND state = 'pending';
-- What staff did to channels (channelactions.go).

-- name: InsertChannelAction :one
-- A channel action about to start: running.
INSERT INTO mod_channel_actions (guild_id, channel_id, action, moderator_id, source, reason, state, ends_at, details, created_at)
VALUES (sqlc.arg(guild_id), sqlc.arg(channel_id)::bigint, sqlc.arg(action), sqlc.arg(moderator_id), sqlc.arg(source),
        nullif(sqlc.arg(reason)::text, ''), 'running', sqlc.narg(ends_at)::timestamptz, sqlc.arg(details), sqlc.arg(created_at))
RETURNING id;

-- name: FinishChannelAction :execrows
-- Its result, once: no row when it isn't running any more.
UPDATE mod_channel_actions
SET state = sqlc.arg(state), details = sqlc.arg(details), finished_at = sqlc.arg(finished_at)::timestamptz
WHERE id = sqlc.arg(id) AND state = 'running';

-- name: InterruptChannelActions :many
-- The purges and slowmodes an earlier run left running: it stopped before it knew the result.
UPDATE mod_channel_actions
SET state = 'interrupted', finished_at = sqlc.arg(finished_at)::timestamptz
WHERE guild_id = sqlc.arg(guild_id) AND state = 'running' AND action IN ('purge', 'slowmode')
  AND created_at < sqlc.arg(started)::timestamptz
RETURNING *;

-- name: GetChannelAction :one
SELECT * FROM mod_channel_actions WHERE guild_id = sqlc.arg(guild_id) AND id = sqlc.arg(id);

-- name: ListChannelActions :many
-- The dashboard's history, newest first. Unless every channel is visible, a row is shown by its
-- channel, a thread's by its parent, a private thread's by the parents whose private threads are
-- visible; a lockdown has no channel.
SELECT * FROM mod_channel_actions
WHERE guild_id = sqlc.arg(guild_id) AND id < sqlc.arg(before)
  AND (sqlc.narg(channels)::bigint[] IS NULL OR channel_id = ANY(sqlc.narg(channels)::bigint[]))
  AND (sqlc.narg(moderators)::bigint[] IS NULL OR moderator_id = ANY(sqlc.narg(moderators)::bigint[]))
  AND (sqlc.narg(actions)::text[] IS NULL OR action = ANY(sqlc.narg(actions)::text[]))
  AND (sqlc.arg(sees_all)::boolean OR channel_id IS NULL
    OR CASE WHEN details ? 'private' THEN (details->>'parent')::bigint = ANY(sqlc.arg(sees_private)::bigint[])
       ELSE coalesce((details->>'parent')::bigint, channel_id) = ANY(sqlc.arg(sees)::bigint[]) END)
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);

-- name: InterruptChannelAction :one
-- A lock or unlock another one takes the place of before it was done; no row when it was.
UPDATE mod_channel_actions
SET state = 'interrupted', finished_at = sqlc.arg(finished_at)::timestamptz,
    details = details || jsonb_build_object('cause', sqlc.arg(cause)::text)
WHERE id = sqlc.arg(id) AND state = 'running' AND action IN ('lock', 'unlock')
RETURNING *;

-- The channels' locks (ADR 0025 §7, lockqueries.go). Every change of a state names the one it leaves:
-- no row back means someone else was first. It clears the attempts and makes the lock due.

-- name: InsertChannelLock :execrows
-- A new lock; no row when the channel has one that hasn't ended.
INSERT INTO mod_channel_locks (guild_id, channel_id, state, action_id, ends_at, next_try_at, created_at)
VALUES (sqlc.arg(guild_id), sqlc.arg(channel_id), 'applying', sqlc.arg(action_id), sqlc.narg(ends_at)::timestamptz,
        sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (guild_id, channel_id) WHERE state <> 'ended' DO NOTHING;

-- name: GetChannelLock :one
-- The channel's lock that hasn't ended, with what asked for its current work.
SELECT sqlc.embed(l), sqlc.embed(a)
FROM mod_channel_locks l JOIN mod_channel_actions a ON a.id = l.action_id
WHERE l.guild_id = sqlc.arg(guild_id) AND l.channel_id = sqlc.arg(channel_id) AND l.state <> 'ended';

-- name: MoveLockEnd :execrows
UPDATE mod_channel_locks SET ends_at = sqlc.narg(ends_at)::timestamptz
WHERE id = sqlc.arg(id) AND state IN ('applying', 'active') AND lockdown_id IS NULL;

-- name: SetChannelActionCause :exec
-- Why the last attempt of a lock or unlock still running failed; its end sets its own.
UPDATE mod_channel_actions SET details = details || jsonb_build_object('cause', sqlc.arg(cause)::text)
WHERE id = sqlc.arg(id) AND state = 'running' AND action IN ('lock', 'unlock');

-- name: RelockChannel :execrows
-- A lock that is active or being taken back is made again, alone, with its plan.
UPDATE mod_channel_locks
SET state = 'applying', action_id = sqlc.arg(action_id), lockdown_id = NULL, ends_at = sqlc.narg(ends_at)::timestamptz,
    attempts = 0, last_error = NULL, next_try_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND state IN ('active', 'lifting') AND action_id = sqlc.arg(replaced);

-- name: UnlockChannel :execrows
UPDATE mod_channel_locks
SET state = 'lifting', action_id = sqlc.arg(action_id), lockdown_id = NULL, ends_at = NULL,
    attempts = 0, last_error = NULL, next_try_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND state IN ('applying', 'active') AND action_id = sqlc.arg(replaced);

-- name: RetryUnlock :execrows
-- An unlock under way is tried again at once.
UPDATE mod_channel_locks SET next_try_at = sqlc.arg(now)::timestamptz WHERE id = sqlc.arg(id) AND state = 'lifting';

-- name: EndDueLocks :many
-- The locks whose end has come are taken back, made or not, each with an unlock of the bot's. Gives
-- the locks' own actions that weren't over, which the unlock takes the place of.
WITH due AS (
    SELECT l.id, l.guild_id, l.channel_id, l.action_id, a.details
    FROM mod_channel_locks l JOIN mod_channel_actions a ON a.id = l.action_id
    WHERE l.guild_id = sqlc.arg(guild_id) AND l.state <> 'ended' AND l.state IN ('applying', 'active') AND l.ends_at <= sqlc.arg(now)::timestamptz
    FOR UPDATE OF l
), unlocks AS (
    INSERT INTO mod_channel_actions (guild_id, channel_id, action, moderator_id, source, state, details, created_at)
    SELECT due.guild_id, due.channel_id, 'unlock', sqlc.arg(bot), 'expiry', 'running',
           jsonb_strip_nulls(jsonb_build_object('name', due.details->'name', 'parent', due.details->'parent',
                                                'private', due.details->'private')), sqlc.arg(now)::timestamptz
    FROM due
    RETURNING id, channel_id
), turned AS (
    UPDATE mod_channel_locks l
    SET state = 'lifting', action_id = unlocks.id, ends_at = NULL, attempts = 0, last_error = NULL, next_try_at = sqlc.arg(now)::timestamptz
    FROM due JOIN unlocks ON unlocks.channel_id = due.channel_id
    WHERE l.id = due.id
)
UPDATE mod_channel_actions a
SET state = 'interrupted', finished_at = sqlc.arg(now)::timestamptz, details = a.details || jsonb_build_object('cause', sqlc.arg(cause)::text)
FROM due
WHERE a.id = due.action_id AND a.state = 'running' AND a.action IN ('lock', 'unlock')
RETURNING a.*;

-- name: DueLocks :many
-- The channels to work on now, but for those at work already: a single lock before a lockdown's.
SELECT channel_id FROM mod_channel_locks
WHERE guild_id = sqlc.arg(guild_id) AND state <> 'ended' AND state IN ('applying', 'lifting')
  AND next_try_at <= sqlc.arg(now)::timestamptz AND NOT channel_id = ANY(sqlc.arg(busy)::bigint[])
ORDER BY lockdown_id IS NOT NULL, next_try_at, id
LIMIT sqlc.arg(max_rows);

-- name: SetLockPlan :execrows
UPDATE mod_channel_locks SET plan = sqlc.arg(plan)::jsonb
WHERE id = sqlc.arg(id) AND state = 'applying' AND action_id = sqlc.arg(action_id);

-- name: SetLockState :one
-- Work on Discord is over: from applying to active, ended or lifting, or from lifting to ended.
UPDATE mod_channel_locks
SET state = sqlc.arg(state), attempts = 0, last_error = NULL, next_try_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND state = sqlc.arg(leaves)
RETURNING action_id, ends_at;

-- name: DelayLock :execrows
-- Nothing is left to do, but an earlier change without an answer may still be carried out.
UPDATE mod_channel_locks SET next_try_at = unsure_until WHERE id = sqlc.arg(id) AND state = sqlc.arg(works);

-- name: SetLockFailed :one
-- An attempt that failed. What its last change may still do counts whatever the state is by now; the
-- attempt itself only while it is the one it worked on, and when to try again only if nobody asked
-- for that meanwhile.
UPDATE mod_channel_locks
SET unsure_until = greatest(unsure_until, sqlc.narg(unsure_until)::timestamptz),
    attempts = CASE WHEN state = sqlc.arg(works)::text THEN attempts + 1 ELSE attempts END,
    last_error = CASE WHEN state = sqlc.arg(works)::text THEN sqlc.arg(last_error)::text ELSE last_error END,
    next_try_at = CASE WHEN state = sqlc.arg(works)::text AND next_try_at = sqlc.arg(was_due)::timestamptz
                       THEN sqlc.arg(retry_at)::timestamptz ELSE next_try_at END
WHERE id = sqlc.arg(id) AND state <> 'ended'
RETURNING state, action_id, attempts;

-- name: DoubtLocks :execrows
-- The bot starts: it may have been killed right after sending a change. Without a plan none was sent.
UPDATE mod_channel_locks SET unsure_until = greatest(unsure_until, sqlc.arg(unsure_until)::timestamptz)
WHERE guild_id = sqlc.arg(guild_id) AND state IN ('applying', 'lifting') AND plan IS NOT NULL;

-- name: ListChannelLocks :many
-- The locks that haven't ended, the newest first, each with what asked for its current work.
SELECT sqlc.embed(l), sqlc.embed(a)
FROM mod_channel_locks l JOIN mod_channel_actions a ON a.id = l.action_id
WHERE l.guild_id = sqlc.arg(guild_id) AND l.state <> 'ended'
ORDER BY l.id DESC
LIMIT sqlc.arg(max_rows);

-- name: CountLocks :many
-- How many locks haven't ended, those that keep failing apart by what fails and why.
SELECT CASE WHEN attempts >= sqlc.arg(failing)::integer THEN state ELSE '' END::text AS failing,
       CASE WHEN attempts >= sqlc.arg(failing)::integer THEN coalesce(last_error, '') ELSE '' END::text AS cause,
       count(*)::bigint AS locks
FROM mod_channel_locks
WHERE guild_id = sqlc.arg(guild_id) AND state <> 'ended'
GROUP BY 1, 2
ORDER BY 1, 2;

-- How far the audit log was read (native.go).

-- name: ListAuditCursors :many
SELECT * FROM mod_audit_cursors WHERE guild_id = sqlc.arg(guild_id);

-- name: SetAuditCursors :exec
INSERT INTO mod_audit_cursors (guild_id, action_type, last_id)
SELECT sqlc.arg(guild_id)::bigint, t, sqlc.arg(last_id)::bigint FROM unnest(sqlc.arg(action_types)::integer[]) AS t
ON CONFLICT (guild_id, action_type) DO UPDATE SET last_id = excluded.last_id;
