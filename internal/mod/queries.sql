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

-- name: CountUnbans :one
SELECT count(*)::bigint AS pending, (count(*) FILTER (WHERE attempts >= sqlc.arg(failing)::integer))::bigint AS failing
FROM scheduled_actions
WHERE guild_id = sqlc.arg(guild_id) AND action = 'unban' AND state = 'pending';
-- What staff did to channels (channelactions.go).

-- name: InsertChannelAction :one
-- A channel action about to start: running.
INSERT INTO mod_channel_actions (guild_id, channel_id, action, moderator_id, source, state, details, created_at)
VALUES (sqlc.arg(guild_id), sqlc.arg(channel_id)::bigint, sqlc.arg(action), sqlc.arg(moderator_id), sqlc.arg(source),
        'running', sqlc.arg(details), sqlc.arg(created_at))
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
