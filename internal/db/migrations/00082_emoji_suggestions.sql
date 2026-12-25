-- owner: emoji

-- +goose Up

-- The emoji members suggested, until staff decide (ADR 0022 §13): one per member, and an image once.
-- A new suggestion of a member is a new row, so that a decline of the last one doesn't take it.
CREATE TABLE emoji_suggestions (
    id         BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id   BIGINT      NOT NULL,
    user_id    BIGINT      NOT NULL,
    name       TEXT        NOT NULL CHECK (name ~ '^[A-Za-z0-9_]{2,32}$'),
    animated   BOOLEAN     NOT NULL,
    image      BYTEA       NOT NULL CHECK (octet_length(image) <= 262144),
    sha256     BYTEA       NOT NULL CHECK (octet_length(sha256) = 32),
    created_at TIMESTAMPTZ NOT NULL
);
CREATE UNIQUE INDEX emoji_suggestions_user_idx ON emoji_suggestions (guild_id, user_id);
CREATE UNIQUE INDEX emoji_suggestions_image_idx ON emoji_suggestions (guild_id, sha256);

-- +goose Down
DROP TABLE emoji_suggestions;
