-- owner: autoresp

-- +goose Up

-- ADR 0023: responses are text only, exemptions are the scope autoresp.exempt, and a rule keeps
-- who last changed it. Dropping response_embed drops the check that named it.
ALTER TABLE autoresponses
    DROP COLUMN response_embed,
    DROP COLUMN ignored_role_ids,
    ALTER COLUMN response_text SET NOT NULL,
    ALTER COLUMN cooldown_seconds SET DEFAULT 10,
    ADD COLUMN updated_by BIGINT;

-- +goose Down
ALTER TABLE autoresponses
    DROP COLUMN updated_by,
    ALTER COLUMN cooldown_seconds SET DEFAULT 0,
    ALTER COLUMN response_text DROP NOT NULL,
    ADD COLUMN ignored_role_ids BIGINT[] NOT NULL DEFAULT '{}',
    ADD COLUMN response_embed JSONB,
    ADD CHECK (response_text IS NOT NULL OR response_embed IS NOT NULL);
