-- owner: mod

-- +goose Up

-- Written and never read; its CHECK (a row that isn't pending has it) goes with it.
ALTER TABLE scheduled_actions DROP COLUMN finished_at;

-- +goose Down

ALTER TABLE scheduled_actions ADD COLUMN finished_at TIMESTAMPTZ;
UPDATE scheduled_actions SET finished_at = run_at WHERE state <> 'pending';
ALTER TABLE scheduled_actions ADD CHECK ((state = 'pending') = (finished_at IS NULL));
