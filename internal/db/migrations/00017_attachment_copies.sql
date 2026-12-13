-- owner: modlog

-- +goose Up

-- One row per attachment modlog copied or tried to (ADR 0013 §16); the files themselves are
-- content-addressed under MODLOG_ATTACHMENT_DIR, <2 hex>/<64 hex> of their SHA-256.
CREATE TABLE attachment_copies (
    attachment_id   BIGINT      PRIMARY KEY,
    guild_id        BIGINT      NOT NULL,
    message_id      BIGINT      NOT NULL,
    author_id       BIGINT      NOT NULL,
    filename        TEXT        NOT NULL,
    state           TEXT        NOT NULL CHECK (state IN
                        ('stored', 'too_large', 'skipped', 'failed', 'gone', 'removed')),
    sha256          BYTEA       CHECK (octet_length(sha256) = 32),
    size            BIGINT,
    content_type    TEXT,       -- sniffed from the bytes, never Discord's
    -- set when the message gets a message_log row: that row's at + message_log_ttl
    protected_until TIMESTAMPTZ,
    fetched_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((state IN ('stored', 'removed')) = (sha256 IS NOT NULL))
);
CREATE INDEX attachment_copies_message_idx ON attachment_copies (message_id);
CREATE INDEX attachment_copies_sha_idx     ON attachment_copies (sha256) WHERE sha256 IS NOT NULL;
CREATE INDEX attachment_copies_age_idx     ON attachment_copies (protected_until NULLS FIRST, attachment_id)
    WHERE state = 'stored';

-- Files an Admin removed: never stored again, whoever posts them.
CREATE TABLE attachment_removed (
    sha256     BYTEA       PRIMARY KEY CHECK (octet_length(sha256) = 32),
    guild_id   BIGINT      NOT NULL,
    removed_by BIGINT      NOT NULL,
    removed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE attachment_removed;
DROP TABLE attachment_copies;
