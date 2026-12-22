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
