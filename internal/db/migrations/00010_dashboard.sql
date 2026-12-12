-- owner: dashboard

-- +goose Up

-- Signed-in dashboard sessions (ADR 0006 §4): the row is keyed by the SHA-256 of the cookie's
-- token, never the token itself.
CREATE TABLE dashboard_sessions (
    token_hash   BYTEA       PRIMARY KEY CHECK (octet_length(token_hash) = 32),
    guild_id     BIGINT      NOT NULL,
    user_id      BIGINT      NOT NULL,
    display_name TEXT        NOT NULL,
    avatar       TEXT,                  -- Discord avatar hash
    admin        BOOLEAN     NOT NULL,  -- owner or Administrator at the last check
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    seen_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    checked_at   TIMESTAMPTZ NOT NULL,  -- last access check
    expires_at   TIMESTAMPTZ NOT NULL   -- absolute end
);
CREATE INDEX dashboard_sessions_user ON dashboard_sessions (guild_id, user_id);
CREATE INDEX dashboard_sessions_expires ON dashboard_sessions (expires_at);

-- One row per state-changing dashboard request, sign-in and sign-out, refusals included.
CREATE TABLE dashboard_audit (
    id       BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id BIGINT      NOT NULL,
    user_id  BIGINT      NOT NULL,
    method   TEXT        NOT NULL,
    route    TEXT        NOT NULL,   -- the registered pattern, not the raw path
    section  TEXT,                   -- provider name; NULL for the dashboard's own
    status   INT         NOT NULL,
    summary  TEXT,                   -- webapi.SetAuditSummary, at most 500 runes
    at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX dashboard_audit_at ON dashboard_audit (guild_id, at);

-- +goose Down
DROP TABLE dashboard_audit;
DROP TABLE dashboard_sessions;
