-- owner: mod

-- +goose Up

-- Lockdowns (ADR 0025 §8). A lock with a lockdown_id is part of one: made by it when that is its
-- action_id too, else a lock that was there already, which doesn't end while the lockdown lasts.
ALTER TABLE mod_channel_locks
    ADD COLUMN failure  TEXT, -- why its lockdown couldn't lock the channel, or left it open
    ADD COLUMN relocked BOOLEAN NOT NULL DEFAULT false; -- there already, but its channel was open: the lockdown locks it again
CREATE INDEX mod_channel_locks_lockdown_idx ON mod_channel_locks (lockdown_id) WHERE lockdown_id IS NOT NULL;
CREATE INDEX mod_channel_actions_running_idx ON mod_channel_actions (guild_id, id) WHERE state = 'running';

-- +goose Down
DROP INDEX mod_channel_actions_running_idx;
DROP INDEX mod_channel_locks_lockdown_idx;
ALTER TABLE mod_channel_locks DROP COLUMN relocked, DROP COLUMN failure;
