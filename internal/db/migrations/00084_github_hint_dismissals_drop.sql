-- owner: github

-- +goose Up

-- Nobody can dismiss a hint any more (ADR 0011 §9).
DROP TABLE github_hint_dismissals;

-- +goose Down

-- The table as 00019 left it, empty.
CREATE TABLE github_hint_dismissals (
    guild_id     BIGINT      NOT NULL,
    thread_id    BIGINT      NOT NULL,
    dismissed_at TIMESTAMPTZ NOT NULL,
    dismissed_by BIGINT      NOT NULL,
    PRIMARY KEY (guild_id, thread_id)
);
CREATE INDEX github_hint_dismissals_at ON github_hint_dismissals (guild_id, dismissed_at);
