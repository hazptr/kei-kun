-- owner: github

-- +goose Up

-- ADR 0026 §1. The GitHub user account issues are filed as; its token is in secrets. expiry_notice
-- is the last expiry notice posted, in days before the end (21, 7, 1), 0 for none.
CREATE TABLE github_filing_account (
    guild_id      BIGINT      PRIMARY KEY,
    account_id    BIGINT      NOT NULL CHECK (account_id > 0),
    login         TEXT        NOT NULL,
    avatar        TEXT        NOT NULL DEFAULT '',
    expires_at    TIMESTAMPTZ,
    state         TEXT        NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'rejected', 'unreadable')),
    connected_by  BIGINT      NOT NULL,
    connected_at  TIMESTAMPTZ NOT NULL,
    checked_at    TIMESTAMPTZ NOT NULL,
    expiry_notice INTEGER     NOT NULL DEFAULT 0
);

-- The repositories issues can be filed to, chosen with the account. state is ok or why the target
-- is unavailable. forms_* are the last read of its issue forms: forms_etag is the listing's
-- validator, forms_source where it is from: repo, or owner for the owner's .github repository.
CREATE TABLE github_filing_targets (
    guild_id      BIGINT      NOT NULL REFERENCES github_filing_account (guild_id) ON DELETE CASCADE,
    repo_id       BIGINT      NOT NULL CHECK (repo_id > 0),
    name          TEXT        NOT NULL,
    role          TEXT        NOT NULL,
    state         TEXT        NOT NULL DEFAULT 'ok',
    position      INTEGER     NOT NULL,
    forms_source  TEXT        NOT NULL DEFAULT '',
    forms_etag    TEXT        NOT NULL DEFAULT '',
    forms_read_at TIMESTAMPTZ,
    PRIMARY KEY (guild_id, repo_id)
);

-- Issue forms as text, the last copy read. size is the file's on GitHub: a file over the limit is
-- kept without its body.
CREATE TABLE github_forms (
    guild_id BIGINT  NOT NULL,
    repo_id  BIGINT  NOT NULL,
    file     TEXT    NOT NULL,
    sha      TEXT    NOT NULL,
    size     INTEGER NOT NULL,
    body     TEXT    NOT NULL,
    PRIMARY KEY (guild_id, repo_id, file),
    FOREIGN KEY (guild_id, repo_id) REFERENCES github_filing_targets (guild_id, repo_id) ON DELETE CASCADE
);

-- The last replaced or disconnected token's revocation. While state is running the token is still
-- in secrets, so a restart carries on. accepted_at is when GitHub took the request to revoke it;
-- unreadable is a token that no longer opened, so GitHub couldn't be asked.
CREATE TABLE github_filing_revocation (
    guild_id    BIGINT      PRIMARY KEY,
    login       TEXT        NOT NULL,
    state       TEXT        NOT NULL CHECK (state IN ('running', 'revoked', 'not_revoked', 'unreadable')),
    started_at  TIMESTAMPTZ NOT NULL,
    accepted_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    CHECK ((state = 'running') = (finished_at IS NULL))
);

-- +goose Down
DROP TABLE github_filing_revocation, github_forms, github_filing_targets, github_filing_account;
