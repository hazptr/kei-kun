-- owner: modlog

-- +goose Up

-- A copy is kept while a message_cache or message_log row lists its file (ADR 0013 §16), so nothing
-- is stored about when it goes: a changed message_log_ttl moves copies and rows alike.
DROP INDEX IF EXISTS attachment_copies_age_idx;
ALTER TABLE attachment_copies DROP COLUMN IF EXISTS protected_until;

-- +goose Down
ALTER TABLE attachment_copies ADD COLUMN protected_until TIMESTAMPTZ;
CREATE INDEX attachment_copies_age_idx ON attachment_copies (protected_until NULLS FIRST, attachment_id)
    WHERE state = 'stored';
