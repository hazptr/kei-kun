-- owner: dashboard

-- +goose Up

-- The audit page's list (ADR 0013 §10): newest first by id, and one member's rows. The
-- (guild_id, at) index stays: a date range finds its id bounds through it.
CREATE INDEX dashboard_audit_id_idx ON dashboard_audit (guild_id, id DESC);
CREATE INDEX dashboard_audit_user_idx ON dashboard_audit (guild_id, user_id, id DESC);

-- +goose Down
DROP INDEX dashboard_audit_user_idx;
DROP INDEX dashboard_audit_id_idx;
