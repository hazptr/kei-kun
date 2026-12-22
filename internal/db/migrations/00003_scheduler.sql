-- owner: mod

-- +goose Up

-- What the bot has to do later: the end of a temporary ban. Timeouts aren't here: Discord ends them
-- itself. A row is pending until it ends as done or cancelled, with finished_at; a target has at
-- most one pending row per action. How a row is written, looked at and ended: ADR 0025 §2 and §3
-- (00045 adds what they need).
CREATE TABLE scheduled_actions (
    id          BIGSERIAL PRIMARY KEY,
    guild_id    BIGINT      NOT NULL,
    case_id     BIGINT      REFERENCES cases (id) ON DELETE SET NULL,
    action      TEXT        NOT NULL CHECK (action IN ('unban', 'unlock')),
    -- the member for unban, the channel for unlock
    target_id   BIGINT      NOT NULL,
    payload     JSONB       NOT NULL DEFAULT '{}'::jsonb,
    run_at      TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    state       TEXT        NOT NULL DEFAULT 'pending'
                            CHECK (state IN ('pending', 'done', 'failed', 'cancelled')),
    finished_at TIMESTAMPTZ,
    attempts    INTEGER     NOT NULL DEFAULT 0,
    last_error  TEXT,
    CHECK ((state = 'pending') = (finished_at IS NULL))
);
CREATE UNIQUE INDEX scheduled_actions_pending_idx ON scheduled_actions (guild_id, target_id, action)
    WHERE state = 'pending';
CREATE INDEX scheduled_actions_due_idx ON scheduled_actions (run_at) WHERE state = 'pending';

-- +goose Down
DROP TABLE scheduled_actions;
