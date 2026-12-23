-- owner: extindex

-- +goose Up

-- What a change set spans (ADR 0027 §1): current_at is when a check last found the stored packages
-- current or made them so, since the current_at before the set. Both are on the database's clock,
-- as created_at is. A set without since spans an unknown time.
ALTER TABLE extindex_feeds ADD COLUMN current_at TIMESTAMPTZ;
ALTER TABLE extindex_changes ADD COLUMN since TIMESTAMPTZ;

-- The highest version code a package was ever listed with: an index restored after a rollback, or a
-- package listed again as it was, brings back no new version (ADR 0027 §1).
ALTER TABLE extindex_packages ADD COLUMN top_code BIGINT;
UPDATE extindex_packages SET top_code = code;
ALTER TABLE extindex_packages ALTER COLUMN top_code SET NOT NULL;

-- +goose Down
ALTER TABLE extindex_packages DROP COLUMN top_code;
ALTER TABLE extindex_changes DROP COLUMN since;
ALTER TABLE extindex_feeds DROP COLUMN current_at;
