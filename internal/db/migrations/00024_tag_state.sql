-- owner: tags

-- +goose Up

-- ADR 0016. Who last changed a tag's body (NULL until someone edits it after creating it), and
-- whether an imported body uses template syntax the bot doesn't run (cleared by an edit).
ALTER TABLE tags
    ADD COLUMN updated_by BIGINT,
    ADD COLUMN review     BOOLEAN NOT NULL DEFAULT false;

-- Bumped in every transaction that changes a server's tags or names (uses aside), so a process
-- keeping them in memory sees another's writes (the import CLI) with one small read.
CREATE TABLE tag_state (
    guild_id BIGINT PRIMARY KEY,
    version  BIGINT NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE tag_state;
ALTER TABLE tags DROP COLUMN review, DROP COLUMN updated_by;
