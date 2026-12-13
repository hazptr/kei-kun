-- owner: levels

-- +goose Up

-- The flush's commit marker (ADR 0015 §5): a flush advances seq from N - 1 to N in the transaction
-- that writes its batch N, so batch N has landed exactly when the row reads seq = N. One row per
-- guild, created with seq = 0 by the process's first flush.
CREATE TABLE levels_flush (
    guild_id BIGINT PRIMARY KEY,
    seq      BIGINT NOT NULL CHECK (seq >= 0)
);

-- +goose Down
DROP TABLE levels_flush;
