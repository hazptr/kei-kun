-- owner: extindex

-- +goose Up

-- When top_code was first listed, and the feed's current_at before that: the version came out
-- between the two (ADR 0027 §1). version_at also moves on a rollback, its undoing and a re-add. Both
-- are on the database's clock. NULL top_at: listed since the seed; NULL top_since: unknown.
ALTER TABLE extindex_packages ADD COLUMN top_at TIMESTAMPTZ;
ALTER TABLE extindex_packages ADD COLUMN top_since TIMESTAMPTZ;
-- version_at is the poll's time, its change set logged once the index was fetched and read.
UPDATE extindex_packages p
SET top_at = p.version_at,
    top_since = (SELECT c.since FROM extindex_changes c
                 WHERE c.guild_id = p.guild_id AND c.url = p.url
                   AND c.created_at >= p.version_at AND c.created_at < p.version_at + interval '2 minutes'
                 ORDER BY c.id LIMIT 1)
WHERE p.version_at IS NOT NULL AND p.code = p.top_code;

-- +goose Down
ALTER TABLE extindex_packages DROP COLUMN top_since;
ALTER TABLE extindex_packages DROP COLUMN top_at;
