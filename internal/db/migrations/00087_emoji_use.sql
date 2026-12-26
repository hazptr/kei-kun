-- owner: emoji

-- +goose Up

-- How often each of the server's emoji was used, by day in UTC, for 30 days (ADR 0022 §15). Who used them
-- isn't kept. Emoji 0 with no uses marks a day that was counted.
CREATE TABLE emoji_use (
    guild_id BIGINT  NOT NULL,
    day      DATE    NOT NULL,
    emoji_id BIGINT  NOT NULL,
    uses     INTEGER NOT NULL,
    PRIMARY KEY (guild_id, day, emoji_id)
);

-- +goose Down
DROP TABLE emoji_use;
