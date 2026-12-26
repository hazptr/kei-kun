-- owner: botmsg

-- +goose Up

-- Messages staff sent through the bot (ADR 0041), until they are deleted.
CREATE TABLE bot_messages (
    id         UUID        PRIMARY KEY, -- made by the form: the same press twice is one row
    guild_id   BIGINT      NOT NULL,
    channel_id BIGINT      NOT NULL,
    message_id BIGINT      UNIQUE,      -- NULL: not confirmed
    content    TEXT        NOT NULL DEFAULT '',
    embed      JSONB,
    created_by BIGINT      NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by BIGINT,                  -- who edited it last; NULL: nobody
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), -- of the last edit or attempt to send: the editor's version
    CHECK (content <> '' OR embed IS NOT NULL)
);
CREATE INDEX bot_messages_list ON bot_messages (guild_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE bot_messages;
