-- owner: extrepos

-- +goose Up

-- extrepos is split into extindex and extannounce (ADR 0017), whose tables 00029 and 00030
-- create fresh: no deployment holds data to keep (ADR 0017, as built).
DROP TABLE IF EXISTS extrepo_posts;
DROP TABLE IF EXISTS extrepo_packages;
DROP TABLE IF EXISTS extrepo_feeds;

-- +goose Down
-- The tables as 00012, 00013 and 00022 left them, empty.
CREATE TABLE extrepo_feeds (
    guild_id       BIGINT      NOT NULL,
    url            TEXT        NOT NULL,
    etag           TEXT        NOT NULL DEFAULT '',
    last_modified  TEXT        NOT NULL DEFAULT '',
    body_hash      BYTEA       CHECK (octet_length(body_hash) = 32),
    state          TEXT        NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'invalid')),
    seeded_at      TIMESTAMPTZ,
    checked_at     TIMESTAMPTZ,
    changed_at     TIMESTAMPTZ,
    next_at        TIMESTAMPTZ,
    failures       INT         NOT NULL DEFAULT 0,
    last_error     TEXT        NOT NULL DEFAULT '',
    last_status    INT,
    retry_after    BOOLEAN     NOT NULL DEFAULT false,
    repo_name      TEXT        NOT NULL DEFAULT '',
    downgrade_hash BYTEA       CHECK (octet_length(downgrade_hash) = 32),
    bad_entries    JSONB       NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (guild_id, url)
);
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
    version_at TIMESTAMPTZ,
    removed_at TIMESTAMPTZ,
    name_key   TEXT,
    keys       TEXT[],
    search     TEXT,
    PRIMARY KEY (guild_id, url, pkg),
    FOREIGN KEY (guild_id, url) REFERENCES extrepo_feeds ON DELETE CASCADE
);
CREATE INDEX extrepo_packages_removed ON extrepo_packages (guild_id, removed_at) WHERE removed_at IS NOT NULL;
CREATE INDEX extrepo_packages_keys ON extrepo_packages USING gin (keys);
CREATE INDEX extrepo_packages_search ON extrepo_packages USING gin (search public.gin_trgm_ops) WHERE removed_at IS NULL;
CREATE INDEX extrepo_packages_pkg_prefix ON extrepo_packages (lower(pkg) text_pattern_ops) WHERE removed_at IS NULL;
CREATE INDEX extrepo_packages_unsearched ON extrepo_packages (guild_id) WHERE search IS NULL;
CREATE TABLE extrepo_posts (
    id           BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id     BIGINT      NOT NULL,
    url          TEXT        NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    diff         JSONB       NOT NULL,
    attempts     INT         NOT NULL DEFAULT 0,
    last_error   TEXT        NOT NULL DEFAULT '',
    next_at      TIMESTAMPTZ NOT NULL,
    sent_at      TIMESTAMPTZ,
    message_id   BIGINT,
    wait_channel BIGINT,
    FOREIGN KEY (guild_id, url) REFERENCES extrepo_feeds ON DELETE CASCADE
);
CREATE INDEX extrepo_posts_unsent ON extrepo_posts (guild_id, id) WHERE sent_at IS NULL;
CREATE INDEX extrepo_posts_feed ON extrepo_posts (guild_id, url);
