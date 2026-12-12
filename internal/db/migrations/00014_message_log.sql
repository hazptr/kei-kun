-- owner: modlog

-- +goose Up

-- One row per edit or delete that passes the recording rule (ADR 0013 §6), kept for
-- message_log_ttl. Written in the same statement as the message_cache change it records.
CREATE TABLE message_log (
    id                BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id          BIGINT      NOT NULL,
    kind              TEXT        NOT NULL CHECK (kind IN ('deleted', 'edited')),
    message_id        BIGINT      NOT NULL,
    channel_id        BIGINT      NOT NULL,
    parent_id         BIGINT,               -- the thread's or forum post's parent channel; NULL otherwise
    author_id         BIGINT,               -- NULL: a delete of a message not cached
    author_name       TEXT        NOT NULL DEFAULT '',
    author_avatar     TEXT,                 -- CDN path of the avatar at the time; NULL: the default
    cached            BOOLEAN     NOT NULL, -- false: the old text is unknown
    bulk              BOOLEAN     NOT NULL DEFAULT false,
    content           TEXT        NOT NULL DEFAULT '', -- deleted: the last text; edited: before
    after             TEXT,                 -- edited: after; NULL for deleted
    attachments       JSONB       NOT NULL DEFAULT '[]'::jsonb, -- as content
    after_attachments JSONB,                -- edited only
    sent_at           TIMESTAMPTZ NOT NULL, -- from the message ID
    at                TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((kind = 'edited') = (after IS NOT NULL)),
    CHECK ((kind = 'edited') = (after_attachments IS NOT NULL))
);
CREATE INDEX message_log_guild_idx   ON message_log (guild_id, id DESC);
CREATE INDEX message_log_author_idx  ON message_log (guild_id, author_id, id DESC);
CREATE INDEX message_log_channel_idx ON message_log (guild_id, (coalesce(parent_id, channel_id)), id DESC);
CREATE INDEX message_log_at_idx      ON message_log (at);
CREATE INDEX message_log_message_idx ON message_log (message_id);

-- What a delete needs to name the author as the server showed them, and the thread's parent
-- (from the channel cache when the message was written).
ALTER TABLE message_cache
    ADD COLUMN author_name   TEXT NOT NULL DEFAULT '',
    ADD COLUMN author_avatar TEXT,
    ADD COLUMN parent_id     BIGINT;

-- The purge now deletes by message_id (a snowflake carries its creation time), so nothing reads
-- created_at through an index.
DROP INDEX message_cache_created_idx;

-- +goose Down
CREATE INDEX message_cache_created_idx ON message_cache (created_at);
ALTER TABLE message_cache
    DROP COLUMN parent_id,
    DROP COLUMN author_avatar,
    DROP COLUMN author_name;
DROP TABLE message_log;
