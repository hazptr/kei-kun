-- owner: shadowlog

-- +goose Up

-- What features would have done while in Shadow or a trial (ADR 0031), trimmed by age and per module.
CREATE TABLE shadow_log (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id       BIGINT      NOT NULL,
    module         TEXT        NOT NULL,
    kind           TEXT        NOT NULL,
    at             TIMESTAMPTZ NOT NULL,
    channel_id     BIGINT,                         -- NULL: about no channel
    place_id       BIGINT,                         -- the channel whose permissions apply: a thread's parent
    private_thread BOOLEAN     NOT NULL,
    message_id     BIGINT,                         -- the message that led to it; NULL: none
    user_ids       BIGINT[]    NOT NULL,           -- its author, or whom the action is about
    content        TEXT        NOT NULL,           -- the start of that message
    detail         JSONB       NOT NULL            -- what would have been sent or done
);
CREATE INDEX shadow_log_guild_idx ON shadow_log (guild_id, id DESC);
CREATE INDEX shadow_log_module_idx ON shadow_log (guild_id, module, id DESC);
CREATE INDEX shadow_log_message_idx ON shadow_log (message_id) WHERE message_id IS NOT NULL;
CREATE INDEX shadow_log_channel_idx ON shadow_log (channel_id) WHERE message_id IS NOT NULL;

-- +goose Down
DROP TABLE shadow_log;
