-- owner: extannounce

-- +goose Up

-- The announcement outbox (ADR 0017 §5): one row per change set handed off from extindex's
-- change log, sent from here (ADR 0010 §7). No foreign key to the feeds: extannounce knows
-- extindex through its calls only, and a removed repository's rows are deleted at send.
CREATE TABLE extannounce_posts (
    id           BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id     BIGINT      NOT NULL,
    change_id    BIGINT      NOT NULL,  -- the change log row it came from
    url          TEXT        NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,  -- the change's, the database's clock
    diff         JSONB       NOT NULL,  -- '{}' once sent
    attempts     INT         NOT NULL DEFAULT 0,
    last_error   TEXT        NOT NULL DEFAULT '',
    next_at      TIMESTAMPTZ NOT NULL,
    sent_at      TIMESTAMPTZ,
    message_id   BIGINT,
    -- The channel the last failed attempt went to: its wait is that channel's, so a row whose
    -- repository now posts elsewhere is tried again at once.
    wait_channel BIGINT,
    -- A change set is handed off once per guild.
    UNIQUE (guild_id, change_id)
);
CREATE INDEX extannounce_posts_unsent ON extannounce_posts (guild_id, id) WHERE sent_at IS NULL;

-- The last change log row handed off to the outbox, per guild; no row reads as 0.
CREATE TABLE extannounce_cursor (
    guild_id    BIGINT PRIMARY KEY,
    last_change BIGINT NOT NULL
);

-- +goose Down
DROP TABLE extannounce_cursor;
DROP TABLE extannounce_posts;
