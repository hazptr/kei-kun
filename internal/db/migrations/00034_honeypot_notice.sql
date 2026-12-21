-- owner: antispam

-- +goose Up

-- ADR 0021: the honeypot notice the bot posted (or adopted) in the honeypot channel, one per
-- server. No content: the message itself is read at start.
CREATE TABLE honeypot_notice (
    guild_id   BIGINT      PRIMARY KEY,
    channel_id BIGINT      NOT NULL,
    message_id BIGINT      NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE honeypot_notice;
