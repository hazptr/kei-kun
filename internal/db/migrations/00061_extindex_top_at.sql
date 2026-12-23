-- owner: extindex

-- +goose Up

-- When top_code was first listed, and the feed's current_at before that: the version came out
-- between the two (ADR 0027 §1). version_at also moves on a rollback, its undoing and a re-add.
-- first_at is since when the package itself is known to be listed: an issue closed before that may have
-- asked for it, so it was no fix. All on the database's clock. NULL top_at: listed since the seed; NULL
-- top_since: unknown.
ALTER TABLE extindex_packages ADD COLUMN top_at TIMESTAMPTZ;
ALTER TABLE extindex_packages ADD COLUMN top_since TIMESTAMPTZ;
ALTER TABLE extindex_packages ADD COLUMN first_at TIMESTAMPTZ NOT NULL DEFAULT now();
-- version_at is the poll's time, its change set logged once the index was fetched and read. A set that
-- listed the version again, seen before, doesn't say when it came out.
WITH seen AS MATERIALIZED (
    SELECT c.guild_id, c.url, c.created_at, d #>> '{new,pkg}' AS pkg
    FROM extindex_changes c, jsonb_path_query(c.diff, '$.changes[*] ? (@.seen == true)') AS d
)
UPDATE extindex_packages p
SET top_at = p.version_at,
    top_since = (SELECT c.since FROM extindex_changes c
                 WHERE c.guild_id = p.guild_id AND c.url = p.url
                   AND c.created_at >= p.version_at AND c.created_at < p.version_at + interval '2 minutes'
                 ORDER BY c.id LIMIT 1)
WHERE p.version_at IS NOT NULL AND p.code = p.top_code
  AND NOT EXISTS (SELECT 1 FROM seen s
                  WHERE s.guild_id = p.guild_id AND s.url = p.url AND s.pkg = p.pkg
                    AND s.created_at >= p.version_at AND s.created_at < p.version_at + interval '2 minutes');
-- The log goes back 7 days: a package it doesn't add was there before that, or since the seed.
UPDATE extindex_packages p
SET first_at = greatest(f.seeded_at, now() - interval '7 days')
FROM extindex_feeds f
WHERE f.guild_id = p.guild_id AND f.url = p.url;
UPDATE extindex_packages p
SET first_at = a.at
FROM (SELECT c.guild_id, c.url, d #>> '{new,pkg}' AS pkg, min(c.created_at) AS at
      FROM extindex_changes c,
           jsonb_path_query(c.diff, '$.changes[*] ? ((@.kind == "added" || @.kind == "renamed") && !(@.seen == true))') AS d
      GROUP BY 1, 2, 3) a
WHERE a.guild_id = p.guild_id AND a.url = p.url AND a.pkg = p.pkg;

-- +goose Down
ALTER TABLE extindex_packages DROP COLUMN first_at;
ALTER TABLE extindex_packages DROP COLUMN top_since;
ALTER TABLE extindex_packages DROP COLUMN top_at;
