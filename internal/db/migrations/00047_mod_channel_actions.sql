-- owner: mod

-- +goose Up

-- What staff did to a channel (ADR 0025 §4): one row per purge and slowmode, and later per lock,
-- unlock and lockdown, kept. A row is running from before anything changes on Discord until its
-- result is known, and is finished once.
CREATE TABLE mod_channel_actions (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id     BIGINT      NOT NULL,
    channel_id   BIGINT,     -- NULL for a lockdown
    action       TEXT        NOT NULL CHECK (action IN ('purge', 'slowmode', 'lock', 'unlock', 'lockdown', 'lockdown_end')),
    moderator_id BIGINT      NOT NULL, -- the bot for a timed end
    source       TEXT        NOT NULL CHECK (source IN ('bot', 'dashboard', 'expiry')),
    reason       TEXT,
    state        TEXT        NOT NULL CHECK (state IN ('running', 'done', 'partial', 'failed', 'interrupted')),
    ends_at      TIMESTAMPTZ, -- a timed lockdown's end
    details      JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at  TIMESTAMPTZ,
    CHECK ((state = 'running') = (finished_at IS NULL))
);
CREATE INDEX mod_channel_actions_guild_idx   ON mod_channel_actions (guild_id, id DESC);
CREATE INDEX mod_channel_actions_channel_idx ON mod_channel_actions (guild_id, channel_id, id DESC);
CREATE UNIQUE INDEX mod_channel_actions_lockdown_idx ON mod_channel_actions (guild_id)
    WHERE action = 'lockdown' AND state = 'running';

-- +goose Down
DROP TABLE mod_channel_actions;
