-- owner: modlog

-- +goose Up

-- Every install's purge job has written the names of the rows from before 00023, so the job no longer
-- looks for them. A row it hasn't, on a database that skipped those versions, is found by its names as
-- they are.
UPDATE member_events SET names_folded = lower(concat_ws(' ', username, global_name, nick)) WHERE names_folded IS NULL;
ALTER TABLE member_events ALTER COLUMN names_folded SET NOT NULL;
DROP INDEX member_events_unfolded_idx;

-- +goose Down

ALTER TABLE member_events ALTER COLUMN names_folded DROP NOT NULL;
CREATE INDEX member_events_unfolded_idx ON member_events (id) WHERE names_folded IS NULL;
