-- owner: levels

-- +goose Up

-- The last import of each guild (ADR 0032 §1): when, what it changed, and whether what follows it was
-- done, so the Import page says it after leaving it. No row: none since this table exists.
CREATE TABLE levels_imports (
    guild_id    BIGINT      PRIMARY KEY,
    imported_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    inserted    INT         NOT NULL,  -- members who got a row
    changed     INT         NOT NULL,  -- members whose XP changed
    marked_at   TIMESTAMPTZ,           -- the check that marks members who left ran through since; NULL: not yet
    synced_at   TIMESTAMPTZ            -- the reward roles of every member were queued since; NULL: not yet
);

-- +goose Down
DROP TABLE IF EXISTS levels_imports; -- may run again by hand (docs/operations.md)
