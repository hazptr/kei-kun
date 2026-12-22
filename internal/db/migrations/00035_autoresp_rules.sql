-- owner: autoresp

-- +goose Up

-- ADR 0023: responses are text only, and a rule keeps who last changed it. Dropping response_embed
-- drops the check that named it. ignored_role_ids stays: the roles a rule is not for.
ALTER TABLE autoresponses
    DROP COLUMN response_embed,
    ALTER COLUMN response_text SET NOT NULL,
    ALTER COLUMN cooldown_seconds SET DEFAULT 10,
    ADD COLUMN updated_by BIGINT;

-- +goose Down
ALTER TABLE autoresponses
    DROP COLUMN updated_by,
    ALTER COLUMN cooldown_seconds SET DEFAULT 0,
    ALTER COLUMN response_text DROP NOT NULL,
    ADD COLUMN response_embed JSONB,
    ADD CHECK (response_text IS NOT NULL OR response_embed IS NOT NULL);
