-- owner: dashboard

-- +goose Up

-- How the request came (ADR 0043 §6): the dashboard's web server or the CLI's socket.
ALTER TABLE dashboard_audit ADD COLUMN via TEXT NOT NULL DEFAULT 'dashboard' CHECK (via IN ('dashboard', 'cli'));

-- +goose Down
ALTER TABLE dashboard_audit DROP COLUMN via;
