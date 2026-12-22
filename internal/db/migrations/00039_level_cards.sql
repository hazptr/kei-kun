-- owner: levels

-- +goose Up

-- How the server's rank and leaderboard cards look (ADR 0015, amendment of 2026-12-22), one row
-- once changed from the defaults: the accent colour (0xRRGGBB), the background (a built-in's name,
-- or custom: the uploaded image) and that image, a JPEG the bot wrote itself, kept until removed
-- even while a built-in is in use. image_rev counts its changes, telling a drawn background from
-- an outdated one. version counts the saves of accent and background, so a save on an outdated look
-- is refused.
CREATE TABLE level_cards (
    guild_id   BIGINT      PRIMARY KEY,
    accent     INTEGER     NOT NULL CHECK (accent BETWEEN 0 AND 16777215),
    background TEXT        NOT NULL CHECK (background IN ('plain', 'glow', 'aurora', 'waves', 'rings', 'custom')),
    image      BYTEA       CHECK (octet_length(image) <= 2097152),
    image_rev  BIGINT      NOT NULL DEFAULT 0,
    version    BIGINT      NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (background <> 'custom' OR image IS NOT NULL)
);

-- +goose Down
DROP TABLE level_cards;
