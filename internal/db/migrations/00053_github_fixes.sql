-- owner: github

-- +goose Up

-- Where someone waits for an issue (ADR 0027 §2): one row per issue and channel, a thread being its
-- own channel. The messages that named it are in github_asks; a row without any is told nothing.
CREATE TABLE github_mentions (
    guild_id     BIGINT      NOT NULL,
    repo         TEXT        NOT NULL,
    number       INT         NOT NULL,
    channel_id   BIGINT      NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,      -- when the channel began to wait: what was out by then isn't announced
    mentioned_at TIMESTAMPTZ NOT NULL,      -- the last mention
    nonce        TEXT,                      -- the message being sent that has this row; NULL: none
    told_closing TIMESTAMPTZ,               -- the closed_at this channel is done with
    told_at      TIMESTAMPTZ,
    result       TEXT        CHECK (result IN ('sent', 'trial', 'gone', 'locked', 'no_permission', 'failed', 'expired')),
    pinged_id    BIGINT,                    -- whom the message about told_closing pinged for this issue
    PRIMARY KEY (guild_id, repo, number, channel_id),
    FOREIGN KEY (guild_id, repo) REFERENCES github_repos ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE INDEX github_mentions_age ON github_mentions (guild_id, mentioned_at);

-- The newest messages naming a mention's issue: its newest left is replied to, and the newest with an
-- asker says whom to ping. Never the text.
CREATE TABLE github_asks (
    guild_id   BIGINT      NOT NULL,
    repo       TEXT        NOT NULL,
    number     INT         NOT NULL,
    channel_id BIGINT      NOT NULL,
    message_id BIGINT      NOT NULL,
    hint       BOOLEAN     NOT NULL DEFAULT false,  -- the bot's own hint
    asker_id   BIGINT,                              -- NULL: nobody to ping
    asked_at   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (guild_id, repo, number, channel_id, message_id),
    FOREIGN KEY (guild_id, repo, number, channel_id) REFERENCES github_mentions ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE INDEX github_asks_hint ON github_asks (guild_id, message_id) WHERE hint;

-- One row per closing a channel waits for (ADR 0027 §1).
CREATE TABLE github_fixes (
    id           BIGINT      NOT NULL GENERATED ALWAYS AS IDENTITY,  -- the closing, for lists
    guild_id     BIGINT      NOT NULL,
    repo         TEXT        NOT NULL,
    number       INT         NOT NULL,
    closed_at    TIMESTAMPTZ NOT NULL,
    state        TEXT        NOT NULL CHECK (state IN ('waiting', 'published', 'closed')),
    reason       TEXT        NOT NULL DEFAULT ''
        CHECK (reason IN ('', 'out', 'removed', 'by_hand', 'not_planned', 'duplicate', 'no_version', 'withdrawn', 'several')),
    packages     JSONB       NOT NULL DEFAULT '[]'::jsonb,  -- url, pkg, name, version, code, kind
    after_change BIGINT      NOT NULL DEFAULT 0,            -- the last change set checked
    passed       TEXT[]      NOT NULL DEFAULT '{}',         -- extension repositories with a publish after the closing
    published_at TIMESTAMPTZ,                               -- when the change set that decided was logged
    decided_at   TIMESTAMPTZ,
    PRIMARY KEY (guild_id, repo, number),
    FOREIGN KEY (guild_id, repo) REFERENCES github_repos ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE INDEX github_fixes_closed ON github_fixes (guild_id, closed_at, id);

-- +goose Down
DROP TABLE github_fixes;
DROP TABLE github_asks;
DROP TABLE github_mentions;
