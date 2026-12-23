-- owner: levels

-- +goose Up

-- What asked for an XP change (ADR 0015, amendment levels-xp): the command's interaction or the
-- dashboard dialog's random ID. A change sent again under the same one, after its answer or its
-- commit was lost, finds the row and changes nothing more. NULL for the import and the CLI.
ALTER TABLE xp_changes ADD COLUMN request TEXT;
CREATE UNIQUE INDEX xp_changes_request_idx ON xp_changes (guild_id, actor_id, request) WHERE request IS NOT NULL;

-- +goose Down
DROP INDEX xp_changes_request_idx;
ALTER TABLE xp_changes DROP COLUMN request;
