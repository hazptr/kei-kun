-- owner: dashboard

-- +goose Up

-- The session's member (ADR 0018 §8), written by each access check: its roles, its server-wide
-- permissions and whether it owns the server (the owner may hold no Administrator role). Each
-- request checks capabilities on it.
ALTER TABLE dashboard_sessions
    ADD COLUMN role_ids    BIGINT[] NOT NULL DEFAULT '{}',
    ADD COLUMN permissions BIGINT   NOT NULL DEFAULT 0,
    ADD COLUMN owner       BOOLEAN  NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE dashboard_sessions DROP COLUMN role_ids, DROP COLUMN permissions, DROP COLUMN owner;
