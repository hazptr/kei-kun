-- owner: extindex

-- +goose Up

-- What a change set spans (ADR 0027 §1): current_at is when a check last found the stored packages
-- current or made them so, since the current_at before the set. Both are on the database's clock,
-- as created_at is. A set without since spans an unknown time.
ALTER TABLE extindex_feeds ADD COLUMN current_at TIMESTAMPTZ;
ALTER TABLE extindex_changes ADD COLUMN since TIMESTAMPTZ;

-- +goose Down
ALTER TABLE extindex_changes DROP COLUMN since;
ALTER TABLE extindex_feeds DROP COLUMN current_at;
