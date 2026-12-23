-- owner: mod

-- +goose Up

-- The channels the bot locked (ADR 0025 §7): what it changed, so that unlocking puts back exactly
-- that. At most one lock that hasn't ended per channel; ended ones are kept.
CREATE TABLE mod_channel_locks (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id     BIGINT      NOT NULL,
    channel_id   BIGINT      NOT NULL,
    state        TEXT        NOT NULL CHECK (state IN ('applying', 'active', 'lifting', 'ended')),
    plan         JSONB,      -- NULL until read from Discord; made anew when locked again
    action_id    BIGINT      NOT NULL REFERENCES mod_channel_actions (id), -- what asked for the current work
    lockdown_id  BIGINT      REFERENCES mod_channel_actions (id),
    ends_at      TIMESTAMPTZ, -- NULL: until it is unlocked, or in a lockdown, which has its own
    attempts     INTEGER     NOT NULL DEFAULT 0,
    last_error   TEXT,       -- why the last attempt failed
    next_try_at  TIMESTAMPTZ NOT NULL,
    -- A change sent to Discord without a clear answer may still be carried out until then: the
    -- channel is read again after it before the lock counts as active or ended.
    unsure_until TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX mod_channel_locks_one_idx ON mod_channel_locks (guild_id, channel_id) WHERE state <> 'ended';

-- +goose Down
DROP TABLE mod_channel_locks;
