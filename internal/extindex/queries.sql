-- name: ListFeeds :many
SELECT url, etag, last_modified, body_hash, state, seeded_at, next_at, failures,
       last_error, last_status, retry_after, repo_name, downgrade_hash, bad_entries
FROM extindex_feeds
WHERE guild_id = $1;

-- name: AddFeeds :exec
-- A new repository has no next_at: it is due at once.
INSERT INTO extindex_feeds (guild_id, url)
SELECT $1, unnest(sqlc.arg(urls)::text[])
ON CONFLICT DO NOTHING;

-- name: DeleteFeedsExcept :many
-- Deleting a feed deletes its packages and change log rows (ON DELETE CASCADE).
DELETE FROM extindex_feeds
WHERE guild_id = $1 AND NOT (url = ANY(sqlc.arg(keep)::text[]))
RETURNING url;

-- name: UpdateFeed :execrows
-- Only while body_hash is still the one read (old_hash): no row updated means the feed moved on.
-- seed sets seeded_at to the database's clock (now(), the transaction's start), as the change
-- log's created_at, so the two compare on one clock (ADR 0017 §5); it never changes after. current
-- moves current_at on the same clock (ADR 0027 §1).
UPDATE extindex_feeds
SET etag = sqlc.arg(etag), last_modified = sqlc.arg(last_modified), body_hash = sqlc.narg(body_hash), state = sqlc.arg(state),
    seeded_at = CASE WHEN sqlc.arg(seed)::boolean THEN coalesce(seeded_at, now()) ELSE seeded_at END,
    current_at = CASE WHEN sqlc.arg(current)::boolean THEN now() ELSE current_at END,
    next_at = sqlc.narg(next_at),
    failures = sqlc.arg(failures), last_error = sqlc.arg(last_error), last_status = sqlc.narg(last_status),
    retry_after = sqlc.arg(retry_after), repo_name = sqlc.arg(repo_name), downgrade_hash = sqlc.narg(downgrade_hash),
    bad_entries = sqlc.arg(bad_entries)
WHERE guild_id = sqlc.arg(guild_id) AND url = sqlc.arg(url) AND body_hash IS NOT DISTINCT FROM sqlc.narg(old_hash)::bytea;

-- name: ListPackages :many
-- Listed packages and tombstones, for the diff.
SELECT pkg, name, code, version, langs, content, apk, icon, lib, sources, top_code, (removed_at IS NOT NULL)::boolean AS removed
FROM extindex_packages
WHERE guild_id = $1 AND url = $2;

-- name: StorePackages :exec
-- Packages stored as listed, given as a JSON array of objects. version_at is the poll time of a
-- changed code or a re-add and stays otherwise; a new row takes the given one (NULL on the seed).
-- top_code only rises; top_at is the database's clock when it does (NULL on the seed), top_since the
-- feed's current_at, read before UpdateFeed moves it. first_at is a new row's
-- alone, by its default.
INSERT INTO extindex_packages AS e (guild_id, url, pkg, name, code, top_code, version, langs, content, apk, icon, lib, sources,
                              version_at, top_at, top_since, name_key, keys, search)
SELECT sqlc.arg(guild_id), sqlc.arg(url), p.pkg, p.name, p.code, p.code, p.version, p.langs, p.content, p.apk, p.icon,
       p.lib, p.sources, sqlc.narg(version_at)::timestamptz,
       CASE WHEN sqlc.narg(version_at)::timestamptz IS NOT NULL THEN now() END,
       (SELECT f.current_at FROM extindex_feeds f WHERE f.guild_id = sqlc.arg(guild_id) AND f.url = sqlc.arg(url)),
       p.name_key, p.keys, p.search
FROM jsonb_to_recordset(sqlc.arg(packages)::jsonb)
    AS p (pkg text, name text, code bigint, version text, langs text[], content text, apk text, icon text,
          lib text, sources jsonb, name_key text, keys text[], search text)
ON CONFLICT (guild_id, url, pkg) DO UPDATE SET
    name = EXCLUDED.name,
    code = EXCLUDED.code,
    top_code = greatest(e.top_code, EXCLUDED.code),
    version = EXCLUDED.version,
    langs = EXCLUDED.langs,
    content = EXCLUDED.content,
    apk = EXCLUDED.apk,
    icon = EXCLUDED.icon,
    lib = EXCLUDED.lib,
    sources = EXCLUDED.sources,
    name_key = EXCLUDED.name_key,
    keys = EXCLUDED.keys,
    search = EXCLUDED.search,
    version_at = CASE
        WHEN e.code <> EXCLUDED.code OR e.removed_at IS NOT NULL
        THEN sqlc.arg(at)::timestamptz
        ELSE e.version_at
    END,
    top_at = CASE WHEN EXCLUDED.code > e.top_code THEN EXCLUDED.top_at ELSE e.top_at END,
    top_since = CASE WHEN EXCLUDED.code > e.top_code THEN EXCLUDED.top_since ELSE e.top_since END,
    removed_at = NULL;

-- name: MarkRemoved :exec
UPDATE extindex_packages
SET removed_at = sqlc.arg(at)::timestamptz
WHERE guild_id = $1 AND url = $2 AND pkg = ANY(sqlc.arg(pkgs)::text[]) AND removed_at IS NULL;

-- name: CountListed :many
SELECT url, count(*) AS packages
FROM extindex_packages
WHERE guild_id = $1 AND removed_at IS NULL
GROUP BY url;

-- name: PurgeTombstones :execrows
DELETE FROM extindex_packages
WHERE guild_id = $1 AND removed_at < sqlc.arg(cutoff)::timestamptz;

-- name: CatalogPage :many
-- A page of the listed packages of every repository, tombstones left out, after (after_url,
-- after_pkg) in primary-key order, with their sources' names, each spelling once: the catalog
-- reads them a page at a time, so it can stop at its bounds (ADR 0011 §8).
SELECT url, pkg, name,
       ARRAY(SELECT DISTINCT s ->> 'name' FROM jsonb_array_elements(sources) AS s
             WHERE s ->> 'name' IS NOT NULL ORDER BY 1)::text[] AS source_names
FROM extindex_packages
WHERE guild_id = $1 AND removed_at IS NULL
  AND (url, pkg) > (sqlc.arg(after_url)::text, sqlc.arg(after_pkg)::text)
ORDER BY url, pkg
LIMIT sqlc.arg(max_rows);

-- name: RemovedPage :many
-- CatalogPage of the packages removed after since that no repository lists.
SELECT p.url, p.pkg, p.name, p.removed_at::timestamptz AS removed_at,
       ARRAY(SELECT DISTINCT s ->> 'name' FROM jsonb_array_elements(p.sources) AS s
             WHERE s ->> 'name' IS NOT NULL ORDER BY 1)::text[] AS source_names
FROM extindex_packages p
WHERE p.guild_id = $1 AND p.removed_at > sqlc.arg(since)::timestamptz
  AND (p.url, p.pkg) > (sqlc.arg(after_url)::text, sqlc.arg(after_pkg)::text)
  AND NOT EXISTS (SELECT 1 FROM extindex_packages l WHERE l.guild_id = p.guild_id AND l.pkg = p.pkg AND l.removed_at IS NULL)
ORDER BY p.url, p.pkg
LIMIT sqlc.arg(max_rows);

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
FROM extindex_packages AS p
JOIN extindex_feeds AS f ON f.guild_id = p.guild_id AND f.url = p.url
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
FROM extindex_packages AS p
JOIN extindex_feeds AS f ON f.guild_id = p.guild_id AND f.url = p.url
WHERE p.guild_id = sqlc.arg(guild_id) AND p.url = ANY(sqlc.arg(urls)::text[]) AND p.keys && sqlc.arg(exact)::text[]
  AND (sqlc.arg(any_content)::boolean OR p.content = ANY(sqlc.arg(contents)::text[]))
  AND (cardinality(sqlc.arg(langs)::text[]) = 0 OR cardinality(p.langs) = 0 OR p.langs && sqlc.arg(langs)::text[])
ORDER BY p.removed_at IS NOT NULL, (CASE WHEN p.removed_at IS NULL THEN p.name_key END), p.removed_at DESC, p.url, p.pkg
LIMIT sqlc.arg(max_rows);

-- name: ClosePackages :many
-- Listed packages of the given repositories passing the display filters (as SearchPackages) with a name, its
-- spaces left out, close to one of texts (trigram similarity of least or more): the closest first. For a typed
-- name that SearchPackages doesn't find, as it is spelled wrong.
SELECT p.id, p.url, p.pkg, p.name, p.version, p.code, p.langs, f.repo_name
FROM extindex_packages AS p
JOIN extindex_feeds AS f ON f.guild_id = p.guild_id AND f.url = p.url
CROSS JOIN LATERAL (
    SELECT max(public.similarity(replace(k.key, ' ', ''), t.text)) AS best
    FROM unnest(p.keys[1:cardinality(p.keys) - 1]) AS k(key), unnest(sqlc.arg(texts)::text[]) AS t(text)
) AS s
WHERE p.guild_id = sqlc.arg(guild_id) AND p.url = ANY(sqlc.arg(urls)::text[]) AND p.removed_at IS NULL
  AND s.best >= sqlc.arg(least)::real
  AND (sqlc.arg(any_content)::boolean OR p.content = ANY(sqlc.arg(contents)::text[]))
  AND (cardinality(sqlc.arg(langs)::text[]) = 0 OR cardinality(p.langs) = 0 OR p.langs && sqlc.arg(langs)::text[])
ORDER BY s.best DESC, p.name_key, p.url, p.pkg
LIMIT sqlc.arg(max_rows);

-- name: GetPackage :one
-- /ext's answer: one package of the given repositories by id, listed or not.
SELECT p.id, p.url, p.pkg, p.name, p.code, p.version, p.langs, p.content, p.apk, p.icon, p.lib, p.sources,
       p.version_at, p.removed_at, f.repo_name
FROM extindex_packages AS p
JOIN extindex_feeds AS f ON f.guild_id = p.guild_id AND f.url = p.url
WHERE p.guild_id = sqlc.arg(guild_id) AND p.id = sqlc.arg(id) AND p.url = ANY(sqlc.arg(urls)::text[]);

-- name: GetFeed :one
-- A repository's stored feed, for Repository's state.
SELECT repo_name, seeded_at FROM extindex_feeds WHERE guild_id = $1 AND url = $2;

-- name: FeedURLs :many
-- Every stored feed's URL: what the reads serve while the settings are invalid.
SELECT url FROM extindex_feeds WHERE guild_id = $1 ORDER BY url;

-- name: InsertChange :exec
-- A change log row, created_at the database's clock (the column's default, now()), since the
-- feed's current_at: read before UpdateFeed moves it.
INSERT INTO extindex_changes (guild_id, url, diff, since)
SELECT f.guild_id, f.url, sqlc.arg(diff), f.current_at
FROM extindex_feeds f
WHERE f.guild_id = sqlc.arg(guild_id) AND f.url = sqlc.arg(url);

-- name: ListChanges :many
-- The change log rows after id, oldest first.
SELECT id, url, created_at, since, diff
FROM extindex_changes
WHERE guild_id = $1 AND id > sqlc.arg(after)::bigint
ORDER BY id
LIMIT sqlc.arg(max_rows);

-- name: ChangesHead :one
-- The change log's head: its highest change ID, or the highest the purge deleted when that is
-- higher (an empty log); 0 before any change.
SELECT greatest(
    coalesce((SELECT max(c.id) FROM extindex_changes c WHERE c.guild_id = sqlc.arg(guild_id)::bigint), 0),
    coalesce((SELECT s.purged_through FROM extindex_state s WHERE s.guild_id = sqlc.arg(guild_id)::bigint), 0)
)::bigint;

-- name: ChangesHeadAt :one
-- The change log's head as it was at a time: the highest ID logged by then, or the highest the
-- purge deleted when that is higher.
SELECT greatest(
    coalesce((SELECT max(c.id) FROM extindex_changes c
              WHERE c.guild_id = sqlc.arg(guild_id)::bigint AND c.created_at <= sqlc.arg(at)::timestamptz), 0),
    coalesce((SELECT s.purged_through FROM extindex_state s WHERE s.guild_id = sqlc.arg(guild_id)::bigint), 0)
)::bigint;

-- name: Listed :many
-- Where the packages pkgs are listed, with their names and versions.
SELECT url, pkg, name, langs, code, version, top_code, top_at, top_since, first_at
FROM extindex_packages
WHERE guild_id = $1 AND pkg = ANY(sqlc.arg(pkgs)::text[]) AND removed_at IS NULL
ORDER BY pkg, url;

-- name: PurgedThrough :one
-- The highest change ID the retention purge deleted; 0 before any.
SELECT coalesce((SELECT purged_through FROM extindex_state WHERE guild_id = $1), 0)::bigint;

-- name: PurgeChanges :execrows
-- Change log rows older than the retention (the database's clock), the highest ID deleted kept
-- in extindex_state.
WITH gone AS (
    DELETE FROM extindex_changes
    WHERE guild_id = sqlc.arg(guild_id) AND created_at < now() - make_interval(secs => sqlc.arg(ttl_seconds)::double precision)
    RETURNING id
)
INSERT INTO extindex_state (guild_id, purged_through)
SELECT sqlc.arg(guild_id), max(id) FROM gone HAVING max(id) IS NOT NULL
ON CONFLICT (guild_id) DO UPDATE SET purged_through = greatest(extindex_state.purged_through, EXCLUDED.purged_through);
