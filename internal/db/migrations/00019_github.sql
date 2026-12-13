-- owner: github

-- +goose Up

-- One row per configured repository (ADR 0011 §5, §11), keyed by its lower-case owner/name: what
-- the check found (GitHub's ID and full_name, the state), the backfill's progress, the incremental
-- poll's since and the ETag of its first page, and the failure backoff.
CREATE TABLE github_repos (
    guild_id        BIGINT      NOT NULL,
    repo            TEXT        NOT NULL,
    repo_id         BIGINT,                 -- GitHub's repository ID; NULL before the first check
    full_name       TEXT        NOT NULL DEFAULT '',  -- as GitHub cases it; names and links use it
    state           TEXT        NOT NULL DEFAULT 'ok'
        CHECK (state IN ('ok', 'private', 'renamed', 'moved', 'not_found', 'issues_disabled')),
    state_since     TIMESTAMPTZ,            -- when state last changed; the 7-day rule reads it
    checked_at      TIMESTAMPTZ,            -- last check (GET /repos/{repo}); NULL: never
    backfill_cursor TEXT,                   -- rel="next" of the backfill; NULL when not running
    backfill_pages  INT         NOT NULL DEFAULT 0,
    backfill_capped BOOLEAN     NOT NULL DEFAULT false,  -- ended with pages left: the cap, or a cursor refused twice
    backfill_restarted BOOLEAN  NOT NULL DEFAULT false,  -- restarted from page 1 after GitHub refused its cursor
    since           TIMESTAMPTZ,            -- the incremental poll's since; NULL: not backfilled
    etag            TEXT        NOT NULL DEFAULT '',  -- of the incremental first page at since
    form_fields     TEXT        NOT NULL DEFAULT '',  -- form_fields as last parsed by an open resync
    resynced_at     TIMESTAMPTZ,            -- last complete open resync
    next_at         TIMESTAMPTZ,            -- the failure backoff's next try; NULL: not failing
    failures        INT         NOT NULL DEFAULT 0,
    last_error      TEXT        NOT NULL DEFAULT '',
    PRIMARY KEY (guild_id, repo)
);

-- Each repository's issues and pull requests: what replies, search, hints and /ext show. The body
-- is never stored, only the answer of one issue-form field.
CREATE TABLE github_items (
    guild_id     BIGINT      NOT NULL,
    repo         TEXT        NOT NULL,
    number       INT         NOT NULL CHECK (number > 0),
    is_pr        BOOLEAN     NOT NULL,
    title        TEXT        NOT NULL,
    form_value   TEXT        NOT NULL DEFAULT '',
    state        TEXT        NOT NULL CHECK (state IN ('open', 'closed')),
    state_reason TEXT        NOT NULL DEFAULT '',
    merged       BOOLEAN     NOT NULL DEFAULT false,
    draft        BOOLEAN     NOT NULL DEFAULT false,
    author       TEXT        NOT NULL DEFAULT '',
    labels       TEXT[]      NOT NULL DEFAULT '{}',
    comments     INT         NOT NULL DEFAULT 0,
    created_at   TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL,
    closed_at    TIMESTAMPTZ,
    title_tsv    tsvector    GENERATED ALWAYS AS (to_tsvector('simple', title)) STORED,
    PRIMARY KEY (guild_id, repo, number),
    FOREIGN KEY (guild_id, repo) REFERENCES github_repos ON DELETE CASCADE
);
CREATE INDEX github_items_state ON github_items (guild_id, repo, state, updated_at DESC);
CREATE INDEX github_items_title ON github_items USING gin (title_tsv);

-- Hints given per thread and extension (§9), deleted with their repository.
CREATE TABLE github_hint_threads (
    guild_id   BIGINT      NOT NULL,
    thread_id  BIGINT      NOT NULL,
    pkg        TEXT        NOT NULL,
    hinted_at  TIMESTAMPTZ NOT NULL,
    message_id BIGINT      NOT NULL,
    repo       TEXT        NOT NULL,
    PRIMARY KEY (guild_id, thread_id, pkg),
    FOREIGN KEY (guild_id, repo) REFERENCES github_repos ON DELETE CASCADE
);
CREATE INDEX github_hint_threads_repo ON github_hint_threads (guild_id, repo);  -- the cascade
CREATE INDEX github_hint_threads_hinted ON github_hint_threads (guild_id, hinted_at);

-- Threads where a hint was dismissed: no more hints there (§9).
CREATE TABLE github_hint_dismissals (
    guild_id     BIGINT      NOT NULL,
    thread_id    BIGINT      NOT NULL,
    dismissed_at TIMESTAMPTZ NOT NULL,
    dismissed_by BIGINT      NOT NULL,
    PRIMARY KEY (guild_id, thread_id)
);
CREATE INDEX github_hint_dismissals_at ON github_hint_dismissals (guild_id, dismissed_at);

-- +goose Down
DROP TABLE github_hint_dismissals;
DROP TABLE github_hint_threads;
DROP TABLE github_items;
DROP TABLE github_repos;
