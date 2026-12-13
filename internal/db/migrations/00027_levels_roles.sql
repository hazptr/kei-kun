-- owner: levels

-- +goose Up

-- The role rewards' outbox (ADR 0015 §7): a member due a role sync, written in the transaction
-- that made it due (a flush's level-up, a rejoin, reconcile, `levels resync`) and deleted by the
-- sync that ran it. from_level is the level a level-up started from, NULL for a full sync. At most
-- one row per member: a merge keeps the lower from_level (NULL winning), makes the row due now and
-- bumps gen, so a sync that read the row before the merge deletes or backs off nothing.
CREATE TABLE level_role_syncs (
    guild_id   BIGINT      NOT NULL,
    user_id    BIGINT      NOT NULL,
    from_level INTEGER     CHECK (from_level >= 0),
    next_at    TIMESTAMPTZ NOT NULL,
    attempts   INTEGER     NOT NULL CHECK (attempts >= 0),
    gen        BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (guild_id, user_id)
);
CREATE INDEX level_role_syncs_due_idx ON level_role_syncs (guild_id, next_at);

-- The curve's total XP for a level (ADR 0015 §3, levels.Cum): the statements that queue a full sync
-- for members whose XP reaches the lowest rewarded level compare against it. NULL for NULL (no
-- reward), so nothing is queued then.
-- +goose StatementBegin
CREATE FUNCTION levels_cum(level INTEGER) RETURNS BIGINT
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT 5 * (level::bigint - 1) * level * (2 * level::bigint - 1) / 6 + 25 * level::bigint * (level - 1)
           + 100 * level::bigint
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION levels_cum(INTEGER);
DROP TABLE level_role_syncs;
