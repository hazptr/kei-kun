-- owner: github

-- +goose Up

-- ADR 0026 §5. The issue a member is writing, one per member, dropped 48 hours after the last
-- change. answers are by element key. number and mark are drawn at the first preview; passed is the
-- title whose likely duplicates the member went past.
CREATE TABLE github_drafts (
    guild_id   BIGINT      NOT NULL,
    user_id    BIGINT      NOT NULL,
    id         TEXT        NOT NULL,
    repo_id    BIGINT      NOT NULL,
    file       TEXT        NOT NULL,
    title      TEXT        NOT NULL,
    answers    JSONB       NOT NULL,
    number     BIGINT,
    mark       BYTEA       CHECK (octet_length(mark) = 16),
    passed     TEXT,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (guild_id, user_id),
    UNIQUE (guild_id, id),
    CHECK ((number IS NULL) = (mark IS NULL))
);
CREATE INDEX github_drafts_updated ON github_drafts (guild_id, updated_at);

CREATE SEQUENCE github_filing_numbers;

-- ADR 0026 §9, §11: every issue submitted, kept as the log. title and body are what GitHub gets, the
-- body dropped 30 days after the filing ended. attempt_at and attempts are the last request and how
-- many there were, search_from the oldest time by GitHub's clock an issue of theirs can have, looks
-- the reads since that didn't find it, resent that it was queued again after three. reason is why it
-- waits or failed. told and logged: the member has the outcome, the mod log the issue. tells are the DMs
-- that failed, tell_at when the next one is due.
CREATE TABLE github_filings (
    guild_id     BIGINT      NOT NULL,
    number       BIGINT      NOT NULL,
    draft_id     TEXT        NOT NULL,
    user_id      BIGINT      NOT NULL,
    repo_id      BIGINT      NOT NULL,
    repo         TEXT        NOT NULL,
    file         TEXT        NOT NULL,
    form         TEXT        NOT NULL,
    account_id   BIGINT      NOT NULL,
    title        TEXT        NOT NULL,
    body         TEXT,
    labels       TEXT[]      NOT NULL,
    assignees    TEXT[]      NOT NULL,
    issue_type   TEXT        NOT NULL,
    mark         BYTEA       NOT NULL UNIQUE CHECK (octet_length(mark) = 16),
    repeat_hash  BYTEA       NOT NULL,
    status       TEXT        NOT NULL DEFAULT 'queued'
                             CHECK (status IN ('queued', 'sending', 'unclear', 'filed', 'failed', 'expired')),
    reason       TEXT        NOT NULL DEFAULT '',
    submitted_at TIMESTAMPTZ NOT NULL,
    next_at      TIMESTAMPTZ NOT NULL,
    attempts     INTEGER     NOT NULL DEFAULT 0,
    attempt_at   TIMESTAMPTZ,
    search_from  TIMESTAMPTZ,
    looks        INTEGER     NOT NULL DEFAULT 0,
    resent       BOOLEAN     NOT NULL DEFAULT false,
    issue        INTEGER     CHECK (issue > 0),
    dropped      TEXT[]      NOT NULL DEFAULT '{}',
    finished_at  TIMESTAMPTZ,
    told         TEXT        NOT NULL DEFAULT '' CHECK (told IN ('', 'card', 'dm', 'closed', 'failed')),
    tells        INTEGER     NOT NULL DEFAULT 0,
    tell_at      TIMESTAMPTZ,
    logged       BOOLEAN     NOT NULL DEFAULT false,
    PRIMARY KEY (guild_id, number),
    UNIQUE (guild_id, draft_id),
    UNIQUE (guild_id, repo_id, issue),
    CHECK ((status = 'filed') = (issue IS NOT NULL)),
    CHECK ((status IN ('filed', 'failed', 'expired')) = (finished_at IS NOT NULL)),
    CHECK (status NOT IN ('sending', 'unclear') OR (attempt_at IS NOT NULL AND search_from IS NOT NULL)),
    CHECK (body IS NOT NULL OR finished_at IS NOT NULL)
);
CREATE INDEX github_filings_open ON github_filings (guild_id, status, next_at, number) WHERE finished_at IS NULL;
CREATE INDEX github_filings_user ON github_filings (guild_id, user_id, submitted_at DESC);
CREATE INDEX github_filings_submitted ON github_filings (guild_id, submitted_at DESC);
CREATE INDEX github_filings_finished ON github_filings (guild_id, finished_at DESC) WHERE finished_at IS NOT NULL;
CREATE INDEX github_filings_attempt ON github_filings (guild_id, attempt_at DESC) WHERE attempt_at IS NOT NULL;
CREATE INDEX github_filings_untold ON github_filings (guild_id, number) WHERE finished_at IS NOT NULL AND (told = '' OR NOT logged);
CREATE INDEX github_filings_body ON github_filings (guild_id, finished_at) WHERE body IS NOT NULL;

-- +goose Down
DROP TABLE github_filings, github_drafts;
DROP SEQUENCE github_filing_numbers;
