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
                              source_ids, updated_at, version_at, name_key, keys, search)
SELECT sqlc.arg(guild_id), sqlc.arg(url), p.pkg, p.name, p.code, p.version, p.langs, p.content, p.apk, p.icon,
       p.lib, p.sources, p.source_ids, sqlc.arg(at)::timestamptz, sqlc.narg(version_at)::timestamptz,
       p.name_key, p.keys, p.search
FROM jsonb_to_recordset(sqlc.arg(packages)::jsonb)
    AS p (pkg text, name text, code bigint, version text, langs text[], content text, apk text, icon text,
          lib text, sources jsonb, source_ids bigint[], name_key text, keys text[], search text)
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
    name_key = EXCLUDED.name_key,
    keys = EXCLUDED.keys,
    search = EXCLUDED.search,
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

-- name: UnsearchedPackages :many
-- Packages whose search columns aren't written yet (stored before migration 00022), tombstones
-- included, with their sources' names in index order: the poll job writes them a batch per run.
SELECT url, pkg, name,
       ARRAY(SELECT e.s ->> 'name' FROM jsonb_array_elements(sources) WITH ORDINALITY AS e (s, n)
             WHERE e.s ->> 'name' IS NOT NULL ORDER BY e.n)::text[] AS source_names
FROM extrepo_packages
WHERE guild_id = $1 AND search IS NULL
LIMIT sqlc.arg(max_rows);

-- name: SetSearch :exec
-- Search columns given as a JSON array of objects (url, pkg, name_key, keys, search), written
-- only where still unwritten.
UPDATE extrepo_packages AS p
SET name_key = s.name_key, keys = s.keys, search = s.search
FROM jsonb_to_recordset(sqlc.arg(packages)::jsonb) AS s (url text, pkg text, name_key text, keys text[], search text)
WHERE p.guild_id = sqlc.arg(guild_id) AND p.url = s.url AND p.pkg = s.pkg AND p.search IS NULL;

-- name: SearchPackages :many
-- /ext autocomplete: listed packages of the given repositories passing the display filters
-- (any_content, else content in contents; no langs, a package without languages, or one sharing
-- a language with langs, which carries "all") that match: search has every pattern ('% word%': a
-- word starting with each typed word) and longest (the longest of 3 letters or more again, for
-- the trigram index; '%' when none), or search has joined (the typed words joined, NULL for fewer
-- than two), or the lower-cased pkg is like pkg_prefix (the typed text, escaped, then '%'; NULL
-- when empty). Best first: rank 0 a name key (keys but the last, the pkg) equal to one of exact,
-- 1 a name key like one of key_prefixes ('%|<typed words>%': starting with them, or joined), 2
-- the name's words matching, 3 the pkg starting with
-- the text, 4 the rest (source names, the pkg's last segment); then by name_key.
SELECT p.id, p.url, p.pkg, p.name, p.version, p.code, p.langs, f.repo_name,
       (CASE
            WHEN p.keys[1:cardinality(p.keys) - 1] && sqlc.arg(exact)::text[] THEN 0
            WHEN sqlc.arg(prefix)::text <> ''
                AND ('|' || array_to_string(p.keys[1:cardinality(p.keys) - 1], '|')) LIKE ANY (sqlc.arg(key_prefixes)::text[]) THEN 1
            WHEN split_part(p.search, '|', 1) LIKE ALL (sqlc.arg(patterns)::text[])
                OR split_part(p.search, '|', 1) LIKE sqlc.narg(joined)::text THEN 2
            WHEN lower(p.pkg) LIKE sqlc.narg(pkg_prefix)::text THEN 3
            ELSE 4
        END)::int AS rank
FROM extrepo_packages AS p
JOIN extrepo_feeds AS f ON f.guild_id = p.guild_id AND f.url = p.url
WHERE p.guild_id = sqlc.arg(guild_id) AND p.url = ANY(sqlc.arg(urls)::text[]) AND p.removed_at IS NULL
  AND ((p.search LIKE sqlc.arg(longest)::text AND p.search LIKE ALL (sqlc.arg(patterns)::text[]))
       OR p.search LIKE sqlc.narg(joined)::text
       OR lower(p.pkg) LIKE sqlc.narg(pkg_prefix)::text)
  AND (sqlc.arg(any_content)::boolean OR p.content = ANY(sqlc.arg(contents)::text[]))
  AND (cardinality(sqlc.arg(langs)::text[]) = 0 OR cardinality(p.langs) = 0 OR p.langs && sqlc.arg(langs)::text[])
ORDER BY rank, p.name_key, p.url, p.pkg
LIMIT sqlc.arg(max_rows);

-- name: ExactPackages :many
-- /ext free text: packages of the given repositories passing the display filters (as
-- SearchPackages) with a key equal to one of exact; listed ones first by name_key, then
-- tombstones newest removed first. matches counts the rows on the same side (listed or not).
SELECT p.id, p.url, p.pkg, p.name, p.version, p.code, p.langs, p.removed_at, f.repo_name,
       (count(*) OVER (PARTITION BY p.removed_at IS NULL))::int AS matches
FROM extrepo_packages AS p
JOIN extrepo_feeds AS f ON f.guild_id = p.guild_id AND f.url = p.url
WHERE p.guild_id = sqlc.arg(guild_id) AND p.url = ANY(sqlc.arg(urls)::text[]) AND p.keys && sqlc.arg(exact)::text[]
  AND (sqlc.arg(any_content)::boolean OR p.content = ANY(sqlc.arg(contents)::text[]))
  AND (cardinality(sqlc.arg(langs)::text[]) = 0 OR cardinality(p.langs) = 0 OR p.langs && sqlc.arg(langs)::text[])
ORDER BY p.removed_at IS NOT NULL, (CASE WHEN p.removed_at IS NULL THEN p.name_key END), p.removed_at DESC, p.url, p.pkg
LIMIT sqlc.arg(max_rows);

-- name: GetPackage :one
-- /ext's answer: one package of the given repositories by id, listed or not.
SELECT p.id, p.url, p.pkg, p.name, p.code, p.version, p.langs, p.content, p.apk, p.icon, p.lib, p.sources,
       p.version_at, p.removed_at, f.repo_name
FROM extrepo_packages AS p
JOIN extrepo_feeds AS f ON f.guild_id = p.guild_id AND f.url = p.url
WHERE p.guild_id = sqlc.arg(guild_id) AND p.id = sqlc.arg(id) AND p.url = ANY(sqlc.arg(urls)::text[]);
