-- name: ListFeeds :many
SELECT url, etag, last_modified, body_hash, state, seeded_at, checked_at, changed_at, next_at, failures,
       last_error, last_status, retry_after, repo_name, downgrade_hash, bad_entries
FROM extrepo_feeds
WHERE guild_id = $1;

-- name: AddFeeds :exec
-- A new repository has no next_at: it is due at once.
INSERT INTO extrepo_feeds (guild_id, url)
SELECT $1, unnest(sqlc.arg(urls)::text[])
ON CONFLICT DO NOTHING;

-- name: DeleteFeedsExcept :many
-- Deleting a feed deletes its packages and posts (ON DELETE CASCADE).
DELETE FROM extrepo_feeds
WHERE guild_id = $1 AND NOT (url = ANY(sqlc.arg(keep)::text[]))
RETURNING url;

-- name: UpdateFeed :execrows
-- Only while body_hash is still the one read (old_hash): no row updated means the feed moved on.
UPDATE extrepo_feeds
SET etag = $3, last_modified = $4, body_hash = $5, state = $6, seeded_at = $7, checked_at = $8,
    changed_at = $9, next_at = $10, failures = $11, last_error = $12, last_status = $13, retry_after = $14,
    repo_name = $15, downgrade_hash = $16, bad_entries = $17
WHERE guild_id = $1 AND url = $2 AND body_hash IS NOT DISTINCT FROM sqlc.narg(old_hash)::bytea;

-- name: ListPackages :many
-- Listed packages and tombstones, for the diff.
SELECT pkg, name, code, version, langs, content, apk, icon, lib, sources, (removed_at IS NOT NULL)::boolean AS removed
FROM extrepo_packages
WHERE guild_id = $1 AND url = $2;

-- name: StorePackages :exec
-- Packages stored as listed, given as a JSON array of objects. version_at is the poll time of a
-- changed code or a re-add and stays otherwise; a new row takes the given one (NULL on the seed).
INSERT INTO extrepo_packages (guild_id, url, pkg, name, code, version, langs, content, apk, icon, lib, sources,
                              source_ids, updated_at, version_at)
SELECT sqlc.arg(guild_id), sqlc.arg(url), p.pkg, p.name, p.code, p.version, p.langs, p.content, p.apk, p.icon,
       p.lib, p.sources, p.source_ids, sqlc.arg(at)::timestamptz, sqlc.narg(version_at)::timestamptz
FROM jsonb_to_recordset(sqlc.arg(packages)::jsonb)
    AS p (pkg text, name text, code bigint, version text, langs text[], content text, apk text, icon text,
          lib text, sources jsonb, source_ids bigint[])
ON CONFLICT (guild_id, url, pkg) DO UPDATE SET
    name = EXCLUDED.name,
    code = EXCLUDED.code,
    version = EXCLUDED.version,
    langs = EXCLUDED.langs,
    content = EXCLUDED.content,
    apk = EXCLUDED.apk,
    icon = EXCLUDED.icon,
    lib = EXCLUDED.lib,
    sources = EXCLUDED.sources,
    source_ids = EXCLUDED.source_ids,
    updated_at = EXCLUDED.updated_at,
    version_at = CASE
        WHEN extrepo_packages.code <> EXCLUDED.code OR extrepo_packages.removed_at IS NOT NULL
        THEN EXCLUDED.updated_at
        ELSE extrepo_packages.version_at
    END,
    removed_at = NULL;

-- name: MarkRemoved :exec
UPDATE extrepo_packages
SET removed_at = sqlc.arg(at)::timestamptz, updated_at = sqlc.arg(at)::timestamptz
WHERE guild_id = $1 AND url = $2 AND pkg = ANY(sqlc.arg(pkgs)::text[]) AND removed_at IS NULL;

-- name: CountListed :many
SELECT url, count(*) AS packages
FROM extrepo_packages
WHERE guild_id = $1 AND removed_at IS NULL
GROUP BY url;

-- name: PurgeTombstones :execrows
DELETE FROM extrepo_packages
WHERE guild_id = $1 AND removed_at < sqlc.arg(cutoff)::timestamptz;

-- name: InsertPost :exec
INSERT INTO extrepo_posts (guild_id, url, created_at, diff, next_at)
VALUES ($1, $2, sqlc.arg(at), $3, sqlc.arg(at));

-- name: DeleteSentPosts :execrows
DELETE FROM extrepo_posts
WHERE guild_id = $1 AND sent_at < sqlc.arg(cutoff)::timestamptz;

-- name: DropUnsentPosts :many
-- Unsent rows created before the cutoff, with each one's number of changes, for the log.
DELETE FROM extrepo_posts
WHERE guild_id = $1 AND sent_at IS NULL AND created_at < sqlc.arg(cutoff)::timestamptz
RETURNING url, (jsonb_array_length(diff -> 'changes')
    + coalesce((SELECT sum(value::int) FROM jsonb_each_text(diff -> 'omitted')), 0))::int AS changes;

-- name: UnsentHeads :many
-- Each repository's oldest unsent row, with its number of unsent rows: a channel's next post is
-- the lowest id among the heads of the repositories posting to it.
SELECT DISTINCT ON (url) id, url, next_at, attempts, last_error, wait_channel,
       count(*) OVER (PARTITION BY url)::int AS pending
FROM extrepo_posts
WHERE guild_id = $1 AND sent_at IS NULL
ORDER BY url, id;

-- name: PostDiff :one
SELECT diff FROM extrepo_posts WHERE guild_id = $1 AND id = $2;

-- name: MarkPostSent :exec
UPDATE extrepo_posts
SET sent_at = sqlc.arg(at)::timestamptz, message_id = sqlc.arg(message_id)::bigint, last_error = '', wait_channel = NULL
WHERE guild_id = $1 AND id = $2 AND sent_at IS NULL;

-- name: DelayPost :exec
UPDATE extrepo_posts
SET attempts = $3, last_error = $4, next_at = $5, wait_channel = $6
WHERE guild_id = $1 AND id = $2;

-- name: DeletePost :exec
DELETE FROM extrepo_posts WHERE guild_id = $1 AND id = $2;

-- name: CatalogPage :many
-- A page of the listed packages of every repository, tombstones left out, after (after_url,
-- after_pkg) in primary-key order, with their sources' names, each spelling once: the catalog
-- reads them a page at a time, so it can stop at its bounds (ADR 0011 §8).
SELECT url, pkg, name,
       ARRAY(SELECT DISTINCT s ->> 'name' FROM jsonb_array_elements(sources) AS s
             WHERE s ->> 'name' IS NOT NULL ORDER BY 1)::text[] AS source_names
FROM extrepo_packages
WHERE guild_id = $1 AND removed_at IS NULL
  AND (url, pkg) > (sqlc.arg(after_url)::text, sqlc.arg(after_pkg)::text)
ORDER BY url, pkg
LIMIT sqlc.arg(max_rows);
