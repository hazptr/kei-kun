-- name: CreateFlushRow :exec
-- The guild's flush marker, with seq 0, unless it exists (ADR 0015 §5).
INSERT INTO levels_flush (guild_id, seq) VALUES ($1, 0)
ON CONFLICT DO NOTHING;

-- name: LockFlushSeq :one
-- The guild's stored seq, the row locked until the transaction ends, so flushes serialise.
SELECT seq FROM levels_flush WHERE guild_id = $1 FOR UPDATE;

-- name: AdvanceFlushSeq :execrows
-- Batch seq lands with the transaction: the row moves from seq - 1 to seq, and matches nothing
-- (0 rows) when it reads anything else.
UPDATE levels_flush SET seq = sqlc.arg(seq)::bigint
WHERE guild_id = $1 AND seq = sqlc.arg(seq)::bigint - 1;

-- name: AddXP :many
-- One batch's rows, sorted by user_id: each member's XP, capped at max_xp, messages and last award
-- (unix milliseconds, 0: none in memory) added to their row. Returns each member's new XP, from
-- which the flush finds the level-ups.
INSERT INTO xp AS x (guild_id, user_id, xp, messages, last_award_at)
SELECT sqlc.arg(guild_id)::bigint, u.user_id, LEAST((sqlc.arg(xps)::bigint[])[u.n], sqlc.arg(max_xp)::bigint),
       (sqlc.arg(msgs)::bigint[])[u.n],
       CASE WHEN (sqlc.arg(last_ms)::bigint[])[u.n] = 0 THEN NULL
            ELSE to_timestamp((sqlc.arg(last_ms)::bigint[])[u.n] / 1000.0) END
FROM unnest(sqlc.arg(user_ids)::bigint[]) WITH ORDINALITY AS u (user_id, n)
ON CONFLICT (guild_id, user_id) DO UPDATE
SET xp            = LEAST(x.xp + EXCLUDED.xp, sqlc.arg(max_xp)::bigint),
    messages      = x.messages + EXCLUDED.messages,
    last_award_at = GREATEST(x.last_award_at, EXCLUDED.last_award_at)
RETURNING x.user_id, x.xp;

-- name: MarkLeft :execrows
-- The members' rows read as left, from now; rows already left, and members without a row, are
-- untouched (ADR 0015 §6).
UPDATE xp SET left_at = now()
WHERE guild_id = $1 AND user_id = ANY(sqlc.arg(user_ids)::bigint[]) AND left_at IS NULL;

-- name: MarkBack :execrows
-- The members' rows read as in the server; rows already in it, and members without a row, are
-- untouched.
UPDATE xp SET left_at = NULL
WHERE guild_id = $1 AND user_id = ANY(sqlc.arg(user_ids)::bigint[]) AND left_at IS NOT NULL;

-- name: LeftPage :many
-- Up to page_size rows after user_id after, in primary key order, each with whether it reads as
-- left.
SELECT user_id, (left_at IS NOT NULL)::boolean AS left_server
FROM xp
WHERE guild_id = $1 AND user_id > sqlc.arg(after)::bigint
ORDER BY user_id
LIMIT sqlc.arg(page_size)::integer;
