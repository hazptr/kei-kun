-- owner: extrepos

-- +goose Up

-- One row per polled extension repository (ADR 0010 §6), keyed by its normalised index URL: the
-- conditional-request validators, the poll schedule and backoff, and what the last body held.
CREATE TABLE extrepo_feeds (
    guild_id       BIGINT      NOT NULL,
    url            TEXT        NOT NULL,
    etag           TEXT        NOT NULL DEFAULT '',
    last_modified  TEXT        NOT NULL DEFAULT '',
    body_hash      BYTEA       CHECK (octet_length(body_hash) = 32),  -- SHA-256 of the last body stored
    state          TEXT        NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'invalid')),
    seeded_at      TIMESTAMPTZ,            -- first valid index stored; NULL: not seeded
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
-- old version.
CREATE TABLE extrepo_packages (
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
    PRIMARY KEY (guild_id, url, pkg),
    FOREIGN KEY (guild_id, url) REFERENCES extrepo_feeds ON DELETE CASCADE
);
CREATE INDEX extrepo_packages_removed ON extrepo_packages (guild_id, removed_at) WHERE removed_at IS NOT NULL;

-- The outbox: one row per changed index, written in the index's transaction and sent from here.
CREATE TABLE extrepo_posts (
    id         BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id   BIGINT      NOT NULL,
    url        TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    diff       JSONB       NOT NULL,
    attempts   INT         NOT NULL DEFAULT 0,
    last_error TEXT        NOT NULL DEFAULT '',
    next_at    TIMESTAMPTZ NOT NULL,
    sent_at    TIMESTAMPTZ,
    message_id BIGINT,
    FOREIGN KEY (guild_id, url) REFERENCES extrepo_feeds ON DELETE CASCADE
);
CREATE INDEX extrepo_posts_unsent ON extrepo_posts (guild_id, id) WHERE sent_at IS NULL;
CREATE INDEX extrepo_posts_feed ON extrepo_posts (guild_id, url);  -- the cascade from extrepo_feeds

-- +goose Down
DROP TABLE extrepo_posts;
DROP TABLE extrepo_packages;
DROP TABLE extrepo_feeds;
