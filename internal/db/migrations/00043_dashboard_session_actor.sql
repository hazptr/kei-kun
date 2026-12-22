-- owner: dashboard

-- +goose Up

-- What else each access check stores of the session's member (ADR 0025 §10): the user name, which
-- Discord's audit log names for an action taken on the dashboard, and when their timeout ends (null
-- without one): while it lasts every change is refused. A session older than this has '' and null
-- until its next check, which every change more than 30 s after the last one makes first.
ALTER TABLE dashboard_sessions
    ADD COLUMN username      TEXT        NOT NULL DEFAULT '',
    ADD COLUMN timeout_until TIMESTAMPTZ;

-- +goose Down
ALTER TABLE dashboard_sessions DROP COLUMN timeout_until, DROP COLUMN username;
