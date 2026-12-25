-- owner: quotes

-- +goose Up

-- Messages quoted as pictures (ADR 0040), for a year. No text, name or picture is kept.
CREATE TABLE quotes (
    id         BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id   BIGINT      NOT NULL,
    message_id BIGINT      NOT NULL, -- the original
    channel_id BIGINT      NOT NULL, -- of the original and of the quote
    author_id  BIGINT      NOT NULL, -- 0 once their data was deleted
    quoted_by  BIGINT      NOT NULL, -- the same
    quote_id   BIGINT      UNIQUE,   -- the bot's message; NULL before it is posted and once it is gone
    -- making:   being drawn, or given up in a crash: the job deletes it at look_at
    -- up:       posted
    -- removing: the job deletes the quote; the message can't be quoted again
    -- erasing:  the job deletes the quote and the row
    -- gone:     deleted; the message can't be quoted again
    state      TEXT        NOT NULL CHECK (state IN ('making', 'up', 'removing', 'erasing', 'gone')),
    look_at    TIMESTAMPTZ,          -- when the job looks at the row; NULL: never
    since      TIMESTAMPTZ NOT NULL, -- in this state
    created_at TIMESTAMPTZ NOT NULL
);
-- One quote a message. One being erased is as good as none.
CREATE UNIQUE INDEX quotes_message ON quotes (message_id) WHERE state <> 'erasing';
CREATE INDEX quotes_author ON quotes (author_id);
CREATE INDEX quotes_look ON quotes (look_at) WHERE look_at IS NOT NULL;

-- Members others may not quote.
CREATE TABLE quote_optouts (
    guild_id BIGINT      NOT NULL,
    user_id  BIGINT      NOT NULL,
    since    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (guild_id, user_id)
);

-- +goose Down
DROP TABLE quote_optouts;
DROP TABLE quotes;
