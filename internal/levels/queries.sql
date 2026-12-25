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
-- One batch's rows, sorted by user_id: each member's XP, capped at max_xp, and messages added
-- to their row. XP in the row's week adds to that week's, XP of a newer one starts it over, and XP of
-- an older one (a batch that waited) leaves the week alone, as does a row without XP. Returns each
-- member's new XP, from which the flush finds the level-ups.
INSERT INTO xp AS x (guild_id, user_id, xp, messages, week_start, week_xp)
SELECT sqlc.arg(guild_id)::bigint, u.user_id, LEAST((sqlc.arg(xps)::bigint[])[u.n], sqlc.arg(max_xp)::bigint),
       (sqlc.arg(msgs)::bigint[])[u.n],
       CASE WHEN (sqlc.arg(xps)::bigint[])[u.n] > 0 THEN (sqlc.arg(weeks)::date[])[u.n] END,
       LEAST((sqlc.arg(xps)::bigint[])[u.n], sqlc.arg(max_xp)::bigint)
FROM unnest(sqlc.arg(user_ids)::bigint[]) WITH ORDINALITY AS u (user_id, n)
ON CONFLICT (guild_id, user_id) DO UPDATE
SET xp         = LEAST(x.xp + EXCLUDED.xp, sqlc.arg(max_xp)::bigint),
    messages   = x.messages + EXCLUDED.messages,
    week_xp    = CASE WHEN EXCLUDED.week_start IS NULL OR EXCLUDED.week_start < x.week_start THEN x.week_xp
                      WHEN EXCLUDED.week_start = x.week_start THEN LEAST(x.week_xp + EXCLUDED.week_xp, sqlc.arg(max_xp)::bigint)
                      ELSE EXCLUDED.week_xp END,
    week_start = GREATEST(x.week_start, EXCLUDED.week_start) -- the one there is when the other is NULL
RETURNING x.user_id, x.xp;

-- name: QueueLevelUps :execrows
-- A batch's level-ups, sorted by user_id: each member who went from from_level to to_level gets a
-- level-up sync when a rewarded level lies in (from_level, to_level], merged into a row already
-- there (ADR 0015 §6: the lower from_level, NULL winning; due now; gen bumped).
INSERT INTO level_role_syncs AS s (guild_id, user_id, from_level, next_at, attempts)
SELECT sqlc.arg(guild_id)::bigint, u.user_id, (sqlc.arg(from_levels)::integer[])[u.n], now(), 0
FROM unnest(sqlc.arg(user_ids)::bigint[]) WITH ORDINALITY AS u (user_id, n)
WHERE EXISTS (SELECT 1 FROM level_roles r
              WHERE r.guild_id = sqlc.arg(guild_id)::bigint AND r.level > (sqlc.arg(from_levels)::integer[])[u.n]
                AND r.level <= (sqlc.arg(to_levels)::integer[])[u.n])
ORDER BY u.user_id
ON CONFLICT (guild_id, user_id) DO UPDATE
SET from_level = CASE WHEN s.from_level IS NULL OR EXCLUDED.from_level IS NULL THEN NULL
                      ELSE LEAST(s.from_level, EXCLUDED.from_level) END,
    next_at    = now(),
    attempts   = 0,
    gen        = s.gen + 1;

-- name: MarkLeft :execrows
-- The members' rows read as left, from now; rows already left, and members without a row, are
-- untouched (ADR 0015 §6).
UPDATE xp SET left_at = now()
WHERE guild_id = $1 AND user_id = ANY(sqlc.arg(user_ids)::bigint[]) AND left_at IS NULL;

-- name: MarkBack :one
-- The members' rows read as in the server; rows already in it, and members without a row, are
-- untouched. Each row cleared whose XP reaches the lowest rewarded level gets a full sync, merged
-- into a row already there (ADR 0015 §6). Returns the rows cleared and the syncs queued.
WITH back AS (
    UPDATE xp SET left_at = NULL
    WHERE guild_id = sqlc.arg(guild_id)::bigint AND user_id = ANY(sqlc.arg(user_ids)::bigint[]) AND left_at IS NOT NULL
    RETURNING user_id, xp
), queued AS (
    INSERT INTO level_role_syncs AS s (guild_id, user_id, from_level, next_at, attempts)
    SELECT sqlc.arg(guild_id)::bigint, b.user_id, NULL, now(), 0
    FROM back b
    WHERE b.xp >= (SELECT levels_cum(min(r.level)) FROM level_roles r WHERE r.guild_id = sqlc.arg(guild_id)::bigint)
    ORDER BY b.user_id
    ON CONFLICT (guild_id, user_id) DO UPDATE
    SET from_level = NULL, next_at = now(), attempts = 0, gen = s.gen + 1
    RETURNING s.user_id
)
SELECT (SELECT count(*) FROM back)::bigint AS cleared, (SELECT count(*) FROM queued)::bigint AS queued;

-- name: Rejoin :one
-- A member joined: their row reads as in the server, and if their XP reaches the lowest rewarded
-- level they get a full sync, merged into a row already there, whether or not the row read as
-- left (a rejoining member holds no roles). A member without a row is untouched. Returns whether
-- a sync was queued.
WITH back AS (
    UPDATE xp SET left_at = NULL
    WHERE guild_id = sqlc.arg(guild_id)::bigint AND user_id = sqlc.arg(user_id)::bigint AND left_at IS NOT NULL
), queued AS (
    INSERT INTO level_role_syncs AS s (guild_id, user_id, from_level, next_at, attempts)
    SELECT x.guild_id, x.user_id, NULL, now(), 0
    FROM xp x
    WHERE x.guild_id = sqlc.arg(guild_id)::bigint AND x.user_id = sqlc.arg(user_id)::bigint
      AND x.xp >= (SELECT levels_cum(min(r.level)) FROM level_roles r WHERE r.guild_id = sqlc.arg(guild_id)::bigint)
    ON CONFLICT (guild_id, user_id) DO UPDATE
    SET from_level = NULL, next_at = now(), attempts = 0, gen = s.gen + 1
    RETURNING s.user_id
)
SELECT (SELECT count(*) FROM queued)::bigint AS queued;

-- name: LeftPage :many
-- Up to page_size rows after user_id after, in primary key order, each with whether it reads as
-- left.
SELECT user_id, (left_at IS NOT NULL)::boolean AS left_server
FROM xp
WHERE guild_id = $1 AND user_id > sqlc.arg(after)::bigint
ORDER BY user_id
LIMIT sqlc.arg(page_size)::integer;

-- name: DueSyncs :many
-- Up to row_limit syncs due now, the longest due first, leaving out the members whose sync is
-- queued in memory.
SELECT user_id, from_level, attempts, gen
FROM level_role_syncs
WHERE guild_id = $1 AND next_at <= now() AND NOT (user_id = ANY(sqlc.arg(queued)::bigint[]))
ORDER BY next_at, user_id
LIMIT sqlc.arg(row_limit)::integer;

-- name: SyncState :many
-- What a sync needs: every reward, each with the member's stored XP (0 without a row).
SELECT r.role_id, r.level,
       COALESCE((SELECT x.xp FROM xp x WHERE x.guild_id = $1 AND x.user_id = sqlc.arg(user_id)::bigint), 0)::bigint AS xp
FROM level_roles r
WHERE r.guild_id = $1
ORDER BY r.level, r.role_id;

-- name: Rewards :many
-- The guild's rewards by level.
SELECT role_id, level FROM level_roles WHERE guild_id = $1 ORDER BY level, role_id;

-- name: DeleteSync :execrows
-- The member's sync is done, unless a merge changed it since it was read (gen).
DELETE FROM level_role_syncs WHERE guild_id = $1 AND user_id = $2 AND gen = sqlc.arg(gen)::bigint;

-- name: ClearSyncs :execrows
-- reward_roles is off: every sync of the guild, due or backed off, but those queued in memory, whose
-- items finish their own rows. Deleting one here would let a later sync of that member start again
-- at gen 0, which the item then takes for its own.
DELETE FROM level_role_syncs WHERE guild_id = $1 AND NOT (user_id = ANY(sqlc.arg(queued)::bigint[]));

-- name: BackOffSync :execrows
-- The member's sync failed: one more attempt, due again after delay_ms, unless a merge changed it
-- since it was read (gen).
UPDATE level_role_syncs
SET attempts = attempts + 1, next_at = now() + make_interval(secs => sqlc.arg(delay_ms)::bigint / 1000.0)
WHERE guild_id = $1 AND user_id = $2 AND gen = sqlc.arg(gen)::bigint;

-- name: ResyncCandidates :many
-- A resync's members (`levels resync`, the dashboard's resync and its count): up to page_size
-- members in the server after user_id after, in user order, whose XP reaches the lowest rewarded
-- level.
SELECT x.user_id
FROM xp x
WHERE x.guild_id = sqlc.arg(guild_id)::bigint AND x.user_id > sqlc.arg(after)::bigint AND x.left_at IS NULL
  AND x.xp >= (SELECT levels_cum(min(r.level)) FROM level_roles r WHERE r.guild_id = sqlc.arg(guild_id)::bigint)
ORDER BY x.user_id
LIMIT sqlc.arg(page_size)::integer;

-- name: QueueFullSyncs :execrows
-- A resync's page: each member gets a full sync merged into a row already there, in user order.
INSERT INTO level_role_syncs AS s (guild_id, user_id, from_level, next_at, attempts)
SELECT sqlc.arg(guild_id)::bigint, u.user_id, NULL, now(), 0
FROM unnest(sqlc.arg(user_ids)::bigint[]) AS u(user_id) ORDER BY u.user_id
ON CONFLICT (guild_id, user_id) DO UPDATE
SET from_level = NULL, next_at = now(), attempts = 0, gen = s.gen + 1;

-- name: ResyncMember :exec
-- `levels resync --member`: the member gets a full sync, merged into a row already there, whatever
-- their XP (below the lowest reward it removes reward roles).
INSERT INTO level_role_syncs AS s (guild_id, user_id, from_level, next_at, attempts)
VALUES ($1, $2, NULL, now(), 0)
ON CONFLICT (guild_id, user_id) DO UPDATE
SET from_level = NULL, next_at = now(), attempts = 0, gen = s.gen + 1;

-- name: MemberRank :one
-- `/rank`: the member's stored XP and messages, whether they are in the server, and their rank:
-- one plus the members in the server with more XP (equal XP, equal rank), 0 for a member who left
-- or has no XP. The count repeats xp_rank_idx's predicate, so a generic plan uses the index.
-- imported is whether an import set their XP, read through xp_changes_member_idx; week_xp their XP of
-- the week given; background and color the look they picked for their card, '' for the server's.
SELECT x.xp, x.messages, (x.left_at IS NULL)::boolean AS in_server,
       COALESCE(x.background, '')::text AS background, COALESCE(x.color, '')::text AS color,
       (CASE WHEN x.week_start = sqlc.arg(week)::date THEN x.week_xp ELSE 0 END)::bigint AS week_xp,
       EXISTS (SELECT 1 FROM xp_changes c
               WHERE c.guild_id = $1 AND c.user_id = $2 AND c.via = 'import')::boolean AS imported,
       (CASE WHEN x.left_at IS NULL AND x.xp > 0
             THEN (SELECT count(*) FROM xp r
                   WHERE r.guild_id = $1 AND r.left_at IS NULL AND r.xp > 0 AND r.xp > x.xp) + 1
             ELSE 0 END)::bigint AS rank
FROM xp x
WHERE x.guild_id = $1 AND x.user_id = $2;

-- name: PickBackground :one
-- The background of the member's own card, '' for the server's, and their look after it. A member whose
-- first XP isn't saved yet gets their row, without XP, which the next save adds to.
INSERT INTO xp AS x (guild_id, user_id, background)
VALUES (sqlc.arg(guild_id), sqlc.arg(user_id), NULLIF(sqlc.arg(background)::text, ''))
ON CONFLICT (guild_id, user_id) DO UPDATE SET background = EXCLUDED.background
RETURNING COALESCE(x.background, '')::text AS background, COALESCE(x.color, '')::text AS color;

-- name: PickColor :one
-- The color, as PickBackground.
INSERT INTO xp AS x (guild_id, user_id, color)
VALUES (sqlc.arg(guild_id), sqlc.arg(user_id), NULLIF(sqlc.arg(color)::text, ''))
ON CONFLICT (guild_id, user_id) DO UPDATE SET color = EXCLUDED.color
RETURNING COALESCE(x.background, '')::text AS background, COALESCE(x.color, '')::text AS color;

-- name: LeaderboardTop :many
-- The leaderboard's first n rows (ADR 0015 §9). The leaderboard is the members in the server with
-- XP, in the order (xp DESC, user_id), read through xp_rank_idx: each of its statements repeats the
-- index's predicate, so a generic plan uses it, and a keyset is two branches joined by UNION ALL
-- (the tie, then past it), not an OR, so the tie stays in the Index Cond.
SELECT user_id, xp FROM xp
WHERE guild_id = sqlc.arg(guild_id) AND left_at IS NULL AND xp > 0
ORDER BY xp DESC, user_id
LIMIT sqlc.arg(n);

-- name: LeaderboardAfter :many
-- The n rows after (xp, user_id), in order.
SELECT p.user_id, p.xp FROM (
  (SELECT t.user_id, t.xp FROM xp t
   WHERE t.guild_id = sqlc.arg(guild_id) AND t.left_at IS NULL AND t.xp > 0
     AND t.xp = sqlc.arg(xp) AND t.user_id > sqlc.arg(user_id)
   ORDER BY t.xp DESC, t.user_id LIMIT sqlc.arg(n))
  UNION ALL
  (SELECT b.user_id, b.xp FROM xp b
   WHERE b.guild_id = sqlc.arg(guild_id) AND b.left_at IS NULL AND b.xp > 0 AND b.xp < sqlc.arg(xp)
   ORDER BY b.xp DESC, b.user_id LIMIT sqlc.arg(n))
) p
ORDER BY p.xp DESC, p.user_id
LIMIT sqlc.arg(n);

-- name: LeaderboardBefore :many
-- The n rows before (xp, user_id), nearest first (the reverse of the leaderboard's order).
SELECT p.user_id, p.xp FROM (
  (SELECT t.user_id, t.xp FROM xp t
   WHERE t.guild_id = sqlc.arg(guild_id) AND t.left_at IS NULL AND t.xp > 0
     AND t.xp = sqlc.arg(xp) AND t.user_id < sqlc.arg(user_id)
   ORDER BY t.xp, t.user_id DESC LIMIT sqlc.arg(n))
  UNION ALL
  (SELECT a.user_id, a.xp FROM xp a
   WHERE a.guild_id = sqlc.arg(guild_id) AND a.left_at IS NULL AND a.xp > 0 AND a.xp > sqlc.arg(xp)
   ORDER BY a.xp, a.user_id DESC LIMIT sqlc.arg(n))
) p
ORDER BY p.xp, p.user_id DESC
LIMIT sqlc.arg(n);

-- name: LeaderboardBottom :many
-- The last n rows, last first.
SELECT user_id, xp FROM xp
WHERE guild_id = sqlc.arg(guild_id) AND left_at IS NULL AND xp > 0
ORDER BY xp, user_id DESC
LIMIT sqlc.arg(n);

-- name: LeaderboardPosition :one
-- Where (xp, user_id) stands: the members with more XP, and those with equal XP and a lower ID.
SELECT (SELECT count(*) FROM xp a
        WHERE a.guild_id = sqlc.arg(guild_id) AND a.left_at IS NULL AND a.xp > 0
          AND a.xp > sqlc.arg(xp)::bigint)::bigint AS above,
       (SELECT count(*) FROM xp t
        WHERE t.guild_id = sqlc.arg(guild_id) AND t.left_at IS NULL AND t.xp > 0
          AND t.xp = sqlc.arg(xp)::bigint AND t.user_id < sqlc.arg(user_id)::bigint)::bigint AS tied_before;

-- name: WeekTop :many
-- The weekly leaderboard's first n rows: the members in the server with XP in week, in the order
-- (week_xp DESC, user_id), read through xp_week_idx. Its statements are the leaderboard's, with the
-- week in front; xp is all the member's, for their level.
SELECT user_id, week_xp, xp FROM xp
WHERE guild_id = sqlc.arg(guild_id) AND week_start = sqlc.arg(week)::date AND left_at IS NULL AND week_xp > 0
ORDER BY week_xp DESC, user_id
LIMIT sqlc.arg(n);

-- name: WeekAfter :many
-- The n rows after (week_xp, user_id), in order.
SELECT p.user_id, p.week_xp, p.xp FROM (
  (SELECT t.user_id, t.week_xp, t.xp FROM xp t
   WHERE t.guild_id = sqlc.arg(guild_id) AND t.week_start = sqlc.arg(week)::date AND t.left_at IS NULL AND t.week_xp > 0
     AND t.week_xp = sqlc.arg(week_xp) AND t.user_id > sqlc.arg(user_id)
   ORDER BY t.week_xp DESC, t.user_id LIMIT sqlc.arg(n))
  UNION ALL
  (SELECT b.user_id, b.week_xp, b.xp FROM xp b
   WHERE b.guild_id = sqlc.arg(guild_id) AND b.week_start = sqlc.arg(week)::date AND b.left_at IS NULL AND b.week_xp > 0
     AND b.week_xp < sqlc.arg(week_xp)
   ORDER BY b.week_xp DESC, b.user_id LIMIT sqlc.arg(n))
) p
ORDER BY p.week_xp DESC, p.user_id
LIMIT sqlc.arg(n);

-- name: WeekBefore :many
-- The n rows before (week_xp, user_id), nearest first.
SELECT p.user_id, p.week_xp, p.xp FROM (
  (SELECT t.user_id, t.week_xp, t.xp FROM xp t
   WHERE t.guild_id = sqlc.arg(guild_id) AND t.week_start = sqlc.arg(week)::date AND t.left_at IS NULL AND t.week_xp > 0
     AND t.week_xp = sqlc.arg(week_xp) AND t.user_id < sqlc.arg(user_id)
   ORDER BY t.week_xp, t.user_id DESC LIMIT sqlc.arg(n))
  UNION ALL
  (SELECT a.user_id, a.week_xp, a.xp FROM xp a
   WHERE a.guild_id = sqlc.arg(guild_id) AND a.week_start = sqlc.arg(week)::date AND a.left_at IS NULL AND a.week_xp > 0
     AND a.week_xp > sqlc.arg(week_xp)
   ORDER BY a.week_xp, a.user_id DESC LIMIT sqlc.arg(n))
) p
ORDER BY p.week_xp, p.user_id DESC
LIMIT sqlc.arg(n);

-- name: WeekBottom :many
-- The last n rows, last first.
SELECT user_id, week_xp, xp FROM xp
WHERE guild_id = sqlc.arg(guild_id) AND week_start = sqlc.arg(week)::date AND left_at IS NULL AND week_xp > 0
ORDER BY week_xp, user_id DESC
LIMIT sqlc.arg(n);

-- name: WeekPosition :one
-- Where (week_xp, user_id) stands: the members with more XP in week, and those with equal and a lower ID.
SELECT (SELECT count(*) FROM xp a
        WHERE a.guild_id = sqlc.arg(guild_id) AND a.week_start = sqlc.arg(week)::date AND a.left_at IS NULL AND a.week_xp > 0
          AND a.week_xp > sqlc.arg(week_xp)::bigint)::bigint AS above,
       (SELECT count(*) FROM xp t
        WHERE t.guild_id = sqlc.arg(guild_id) AND t.week_start = sqlc.arg(week)::date AND t.left_at IS NULL AND t.week_xp > 0
          AND t.week_xp = sqlc.arg(week_xp)::bigint AND t.user_id < sqlc.arg(user_id)::bigint)::bigint AS tied_before;

-- name: LockRewards :exec
-- Takes the guild's rewards lock until the transaction ends, so additions run one at a time and
-- the cap holds.
SELECT pg_advisory_xact_lock(hashtextextended('level_roles', sqlc.arg(guild_id)::bigint));

-- name: RewardSlot :one
-- Before an addition: the guild's rewards and the level role_id is already the reward of (0 for
-- none).
SELECT count(*)::bigint AS n,
       COALESCE(max(level) FILTER (WHERE role_id = sqlc.arg(role_id)::bigint), 0)::integer AS existing
FROM level_roles
WHERE guild_id = sqlc.arg(guild_id)::bigint;

-- name: InsertReward :exec
-- role_id is given at level.
INSERT INTO level_roles (guild_id, role_id, level) VALUES ($1, $2, $3);

-- name: DeleteReward :execrows
-- role_id is no longer a reward.
DELETE FROM level_roles WHERE guild_id = $1 AND role_id = $2;

-- name: SyncOutbox :one
-- The guild's role syncs waiting: due now, and backed off after a failure.
SELECT count(*) FILTER (WHERE next_at <= now())::bigint AS due,
       count(*) FILTER (WHERE next_at > now())::bigint AS retrying
FROM level_role_syncs
WHERE guild_id = $1;

-- name: TryImportLock :one
-- The Amari import's lock, held until the transaction ends: false when another import holds it.
SELECT pg_try_advisory_xact_lock(hashtextextended('levels_import', sqlc.arg(guild_id)::bigint))::boolean AS locked;

-- name: ImportedCount :one
-- How many XP changes earlier Amari imports wrote for the guild.
SELECT count(*)::bigint FROM xp_changes WHERE guild_id = $1 AND via = 'import';

-- name: ImportCurrent :many
-- The stored XP of the members among user_ids who have a row (the import's dry run).
SELECT user_id, xp FROM xp WHERE guild_id = $1 AND user_id = ANY(sqlc.arg(user_ids)::bigint[]);

-- name: LockXP :many
-- The stored XP of the members among user_ids who have a row and whether it reads as in the server,
-- the rows locked in user_id order (the order the flush writes in) until the transaction ends.
SELECT user_id, xp, (left_at IS NULL)::boolean AS in_server FROM xp WHERE guild_id = $1 AND user_id = ANY(sqlc.arg(user_ids)::bigint[])
ORDER BY user_id
FOR UPDATE;

-- name: WriteImportedXP :execrows
-- The import's rows, sorted by user_id: each member's XP set, a new row in the server with no
-- messages (reconcile corrects left_at); messages, week and left_at of a held row untouched.
INSERT INTO xp AS x (guild_id, user_id, xp)
SELECT sqlc.arg(guild_id)::bigint, u.user_id, (sqlc.arg(xps)::bigint[])[u.n]
FROM unnest(sqlc.arg(user_ids)::bigint[]) WITH ORDINALITY AS u (user_id, n)
ORDER BY u.user_id
ON CONFLICT (guild_id, user_id) DO UPDATE SET xp = EXCLUDED.xp;

-- name: InsertImportChanges :execrows
-- One xp_changes row per member the import changed, via 'import'.
INSERT INTO xp_changes (guild_id, user_id, actor_id, via, old_xp, new_xp, reason)
SELECT sqlc.arg(guild_id)::bigint, u.user_id, sqlc.narg(actor_id)::bigint, 'import',
       (sqlc.arg(old_xps)::bigint[])[u.n], (sqlc.arg(new_xps)::bigint[])[u.n], sqlc.arg(reason)::text
FROM unnest(sqlc.arg(user_ids)::bigint[]) WITH ORDINALITY AS u (user_id, n);

-- name: RecordImport :exec
-- The guild's last import, in its transaction: nothing followed it yet.
INSERT INTO levels_imports (guild_id, inserted, changed) VALUES ($1, $2, $3)
ON CONFLICT (guild_id) DO UPDATE
SET imported_at = EXCLUDED.imported_at, inserted = EXCLUDED.inserted, changed = EXCLUDED.changed, marked_at = NULL, synced_at = NULL;

-- name: LastImport :one
SELECT imported_at, inserted, changed, marked_at, synced_at FROM levels_imports WHERE guild_id = $1;

-- name: MarkImport :exec
-- The members who left are marked for the import of imported_at; a later one waits for its own run.
UPDATE levels_imports SET marked_at = now() WHERE guild_id = $1 AND imported_at = $2 AND marked_at IS NULL;

-- name: SyncedImport :exec
-- Every member's roles were queued since the import of imported_at; a later one waits for its own.
UPDATE levels_imports SET synced_at = now() WHERE guild_id = $1 AND imported_at = $2;

-- name: ChangeByRequest :one
-- The change an actor's request already made.
SELECT user_id, old_xp, new_xp, reason FROM xp_changes
WHERE guild_id = sqlc.arg(guild_id)::bigint AND actor_id = sqlc.arg(actor_id)::bigint AND request = sqlc.arg(request)::text;

-- name: LatestChange :one
-- The ID of the member's newest XP change, 0 without one.
SELECT COALESCE(max(id), 0)::bigint AS id FROM xp_changes WHERE guild_id = $1 AND user_id = $2;

-- name: SetXP :exec
-- The member's XP set, their messages, last award and left_at kept; a new row reads as left when the
-- member isn't in the server. What it takes is taken from the XP of week too, down to 0; what it gives
-- isn't earned this week.
INSERT INTO xp AS x (guild_id, user_id, xp, left_at)
VALUES (sqlc.arg(guild_id), sqlc.arg(user_id), sqlc.arg(xp), CASE WHEN sqlc.arg(in_server)::boolean THEN NULL ELSE now() END)
ON CONFLICT (guild_id, user_id) DO UPDATE
SET xp      = EXCLUDED.xp,
    week_xp = CASE WHEN x.week_start = sqlc.arg(week)::date AND EXCLUDED.xp < x.xp THEN GREATEST(x.week_xp - (x.xp - EXCLUDED.xp), 0)
                   ELSE x.week_xp END;

-- name: InsertChange :exec
-- One member's XP change by staff.
INSERT INTO xp_changes (guild_id, user_id, actor_id, via, old_xp, new_xp, reason, request)
VALUES (sqlc.arg(guild_id), sqlc.arg(user_id), sqlc.arg(actor_id)::bigint, sqlc.arg(via), sqlc.arg(old_xp), sqlc.arg(new_xp),
        sqlc.arg(reason)::text, sqlc.arg(request)::text);

-- name: MemberChanges :many
-- The member's newest XP changes, newest first.
SELECT id, actor_id, via, old_xp, new_xp, reason, at FROM xp_changes
WHERE guild_id = $1 AND user_id = $2
ORDER BY id DESC
LIMIT sqlc.arg(n);

-- name: BoardExtras :many
-- The messages of a page's members, and whether an import set their XP (then the count, only since,
-- isn't shown).
SELECT x.user_id, x.messages,
       EXISTS (SELECT 1 FROM xp_changes c
               WHERE c.guild_id = x.guild_id AND c.user_id = x.user_id AND c.via = 'import')::boolean AS imported
FROM xp x
WHERE x.guild_id = $1 AND x.user_id = ANY(sqlc.arg(user_ids)::bigint[]);

-- name: LeaderboardOf :many
-- The leaderboard's rows of the members user_ids after (xp, user_id), n at most, each at its place on
-- the whole leaderboard: the window walks xp_rank_idx in its order and stops at the nth match.
SELECT p.user_id, p.xp, p.rank, p.ordinal FROM (
  SELECT b.user_id, b.xp,
         rank() OVER (ORDER BY b.xp DESC) AS rank,
         row_number() OVER (ORDER BY b.xp DESC, b.user_id) AS ordinal
  FROM xp b
  WHERE b.guild_id = sqlc.arg(guild_id) AND b.left_at IS NULL AND b.xp > 0
) p
WHERE p.user_id = ANY(sqlc.arg(user_ids)::bigint[])
  AND (p.xp < sqlc.arg(xp)::bigint OR (p.xp = sqlc.arg(xp)::bigint AND p.user_id > sqlc.arg(after)::bigint))
ORDER BY p.xp DESC, p.user_id
LIMIT sqlc.arg(n);

-- name: CardLook :one
-- The cards' look, without the image.
SELECT accent, background, (image IS NOT NULL)::boolean AS has_image, image_rev, version
FROM level_cards WHERE guild_id = $1;

-- name: CardImage :one
-- The cards' uploaded background; no row without one.
SELECT image FROM level_cards WHERE guild_id = $1 AND image IS NOT NULL;

-- name: SaveCardLook :execrows
-- The cards' accent and a built-in background; an uploaded image stays. 0 rows when the look isn't
-- at version base any more.
INSERT INTO level_cards AS c (guild_id, accent, background, version)
VALUES (sqlc.arg(guild_id), sqlc.arg(accent), sqlc.arg(background), 1)
ON CONFLICT (guild_id) DO UPDATE
SET accent = EXCLUDED.accent, background = EXCLUDED.background, version = c.version + 1
WHERE c.version = sqlc.arg(base)::bigint;

-- name: SaveCustomCardLook :execrows
-- The cards' accent on the uploaded image: 0 rows without one, or when the look isn't at version
-- base any more.
UPDATE level_cards SET accent = sqlc.arg(accent), background = 'custom', version = version + 1
WHERE guild_id = sqlc.arg(guild_id) AND image IS NOT NULL AND version = sqlc.arg(base)::bigint;

-- name: SaveCardImage :exec
-- The uploaded background, in place of an earlier one; accent and background are a new row's.
INSERT INTO level_cards AS c (guild_id, accent, background, image, image_rev) VALUES ($1, $2, $3, $4, 1)
ON CONFLICT (guild_id) DO UPDATE
SET image = EXCLUDED.image, image_rev = c.image_rev + 1;

-- name: RemoveCardImage :execrows
-- Drops the uploaded background, cards using it going to builtin; 0 rows without one.
UPDATE level_cards
SET image = NULL, image_rev = image_rev + 1,
    background = CASE WHEN background = 'custom' THEN sqlc.arg(builtin)::text ELSE background END
WHERE guild_id = $1 AND image IS NOT NULL;

-- name: DeleteMemberXP :exec
DELETE FROM xp WHERE user_id = sqlc.arg(user_id);

-- name: DeleteMemberSyncs :exec
DELETE FROM level_role_syncs WHERE user_id = sqlc.arg(user_id);

-- name: DeleteMemberChanges :exec
DELETE FROM xp_changes WHERE user_id = sqlc.arg(user_id);
