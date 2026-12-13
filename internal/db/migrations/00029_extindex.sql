-- owner: extindex

-- +goose Up

-- Trigram indexes need pg_trgm; ensured here so migrations merge in any order. No Down drops it:
-- another owner's index may use it.
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

-- The extension index (ADR 0017): one row per polled repository, keyed by its normalised index
-- URL: the conditional-request validators, the poll schedule and backoff, and what the last body
-- held (ADR 0010 §6). seeded_at is written from the database's clock, as the change log's
-- created_at is: a change older than its feed's seed belongs to an earlier feed of the URL.
CREATE TABLE extindex_feeds (
    guild_id       BIGINT      NOT NULL,
    url            TEXT        NOT NULL,
    etag           TEXT        NOT NULL DEFAULT '',
    last_modified  TEXT        NOT NULL DEFAULT '',
    body_hash      BYTEA       CHECK (octet_length(body_hash) = 32),  -- SHA-256 of the last body stored
    state          TEXT        NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'invalid')),
    seeded_at      TIMESTAMPTZ,            -- first valid index stored (now()); NULL: not seeded
    checked_at     TIMESTAMPTZ,            -- last fetch that reached the server
    changed_at     TIMESTAMPTZ,            -- last body applied
    next_at        TIMESTAMPTZ,            -- next fetch; NULL: due now
    failures       INT         NOT NULL DEFAULT 0,
    last_error     TEXT        NOT NULL DEFAULT '',
    last_status    INT,                    -- HTTP status of the last failure, when it had one
    retry_after    BOOLEAN     NOT NULL DEFAULT false,  -- the last failure's Retry-After set next_at
    repo_name      TEXT        NOT NULL DEFAULT '',
    downgrade_hash BYTEA       CHECK (octet_length(downgrade_hash) = 32),  -- a body held for one poll
    bad_entries    JSONB       NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (guild_id, url)
);

-- Each repository's packages: listed ones, and tombstones (removed_at set) so a re-add shows its
-- old version. The search columns (/ext, ADR 0010's lookup amendment) are the names as extmatch
-- normalises them:
--   name_key  the shown name (the name, else the pkg), normalised: the sort key
--   keys      the forms a free-text answer matches exactly: the name and its "App: Name" part,
--             normalised, each also with its words joined, then the pkg lower-cased (always last)
--   search    the words autocomplete matches by prefix: " <name words> | <pkg's last segment and
--             source words>"
CREATE TABLE extindex_packages (
    id         BIGINT      GENERATED ALWAYS AS IDENTITY UNIQUE,
    guild_id   BIGINT      NOT NULL,
    url        TEXT        NOT NULL,
    pkg        TEXT        NOT NULL,
    name       TEXT        NOT NULL,
    code       BIGINT      NOT NULL,
    version    TEXT        NOT NULL,
    langs      TEXT[]      NOT NULL,
    content    TEXT        NOT NULL,
    apk        TEXT        NOT NULL,
    icon       TEXT,
    lib        TEXT,
    sources    JSONB       NOT NULL,
    source_ids BIGINT[]    NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    version_at TIMESTAMPTZ,            -- when the bot saw this code published; NULL from the seed
    removed_at TIMESTAMPTZ,            -- NULL while listed
    name_key   TEXT        NOT NULL,   -- /ext's search columns (internal/extindex/internal/search)
    keys       TEXT[]      NOT NULL,
    search     TEXT        NOT NULL,
    PRIMARY KEY (guild_id, url, pkg),
    FOREIGN KEY (guild_id, url) REFERENCES extindex_feeds ON DELETE CASCADE
);
CREATE INDEX extindex_packages_removed ON extindex_packages (guild_id, removed_at) WHERE removed_at IS NOT NULL;
-- A free-text answer's exact match, tombstones included.
CREATE INDEX extindex_packages_keys ON extindex_packages USING gin (keys);
-- Autocomplete's word of 3 letters or more; shorter ones scan the listed rows.
CREATE INDEX extindex_packages_search ON extindex_packages USING gin (search public.gin_trgm_ops) WHERE removed_at IS NULL;
-- Autocomplete's pkg prefix (lower(pkg) LIKE 'eu.kanade.%').
CREATE INDEX extindex_packages_pkg_prefix ON extindex_packages (lower(pkg) text_pattern_ops) WHERE removed_at IS NULL;

-- The change log (ADR 0017 §5): one row per changed index, written in the index's transaction
-- by the poll job, its only writer, so IDs commit in order. Consumers pull the rows after their
-- own cursor. Rows go with their feed, and after 7 days.
CREATE TABLE extindex_changes (
    id         BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id   BIGINT      NOT NULL,
    url        TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    diff       JSONB       NOT NULL,
    FOREIGN KEY (guild_id, url) REFERENCES extindex_feeds ON DELETE CASCADE
);
CREATE INDEX extindex_changes_guild ON extindex_changes (guild_id, id);
CREATE INDEX extindex_changes_feed ON extindex_changes (guild_id, url);  -- the cascade

-- The highest change ID the retention purge deleted, per guild: a cursor below it missed rows.
CREATE TABLE extindex_state (
    guild_id       BIGINT PRIMARY KEY,
    purged_through BIGINT NOT NULL
);

-- +goose Down
DROP TABLE extindex_state;
DROP TABLE extindex_changes;
DROP TABLE extindex_packages;
DROP TABLE extindex_feeds;
