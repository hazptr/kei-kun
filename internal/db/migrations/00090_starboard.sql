-- owner: starboard

-- +goose Up

-- The messages on the starboard (ADR 0042), and those taken off it until they are too old to be posted.
CREATE TABLE starboard_posts (
    guild_id        BIGINT      NOT NULL,
    message_id      BIGINT      PRIMARY KEY,            -- the original
    channel_id      BIGINT      NOT NULL,               -- its channel or thread
    parent_id       BIGINT,                             -- a thread's channel
    author_id       BIGINT,                             -- NULL: their data was deleted
    post_channel_id BIGINT      NOT NULL,
    post_id         BIGINT,                             -- NULL: being sent, or taken off
    stars           INT         NOT NULL,               -- as shown
    needed          SMALLINT    NOT NULL,               -- when it was posted
    posted_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    nonce           TEXT        NOT NULL,               -- of the posting
    removing        BOOLEAN     NOT NULL DEFAULT false, -- its post is to be deleted
    blocked         BOOLEAN     NOT NULL DEFAULT false  -- never again
);

-- +goose Down
DROP TABLE starboard_posts;
