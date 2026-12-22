-- owner: mod

-- +goose Up

-- The end of a temporary ban (ADR 0025 §2, §3). A row is written before the ban and settled by
-- looking at the ban: wake_at is when the bot looks next (soon after the ban, at run_at, again
-- after a failed look), started_at when it began lifting the ban, NULL until then. created_at is
-- compared with the opening times of later ban cases, both the database's clock; every other time
-- is the bot's. Timed locks get a table of their own, so unban is the only action.
ALTER TABLE scheduled_actions
    ADD COLUMN wake_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN started_at TIMESTAMPTZ,
    DROP CONSTRAINT scheduled_actions_action_check,
    ADD CONSTRAINT scheduled_actions_action_check CHECK (action IN ('unban'));
ALTER TABLE scheduled_actions ALTER COLUMN wake_at DROP DEFAULT;
DROP INDEX scheduled_actions_due_idx;
CREATE INDEX scheduled_actions_due_idx ON scheduled_actions (guild_id, wake_at) WHERE state = 'pending';

-- +goose Down
DROP INDEX scheduled_actions_due_idx;
CREATE INDEX scheduled_actions_due_idx ON scheduled_actions (run_at) WHERE state = 'pending';
ALTER TABLE scheduled_actions
    DROP CONSTRAINT scheduled_actions_action_check,
    ADD CONSTRAINT scheduled_actions_action_check CHECK (action IN ('unban', 'unlock')),
    DROP COLUMN started_at,
    DROP COLUMN wake_at;
