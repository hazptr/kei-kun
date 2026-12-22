-- owner: cases

-- +goose Up

-- expiry: the bot lifting a temporary ban at its end (ADR 0025 §3).
ALTER TABLE cases DROP CONSTRAINT cases_source_check,
    ADD CONSTRAINT cases_source_check CHECK (source IN ('bot', 'audit', 'antispam', 'dashboard', 'expiry'));

-- +goose Down
-- Fails while an expiry case exists: its source has no older meaning.
ALTER TABLE cases DROP CONSTRAINT cases_source_check,
    ADD CONSTRAINT cases_source_check CHECK (source IN ('bot', 'audit', 'antispam', 'dashboard'));
