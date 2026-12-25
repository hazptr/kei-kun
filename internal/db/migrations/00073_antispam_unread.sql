-- owner: antispam

-- +goose Up

-- Written and never read.
ALTER TABLE honeypot_hits DROP COLUMN channel_id, DROP COLUMN message_id;
ALTER TABLE honeypot_notice DROP COLUMN updated_at;

-- +goose Down

ALTER TABLE honeypot_notice ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
-- 0: a hit from without the columns.
ALTER TABLE honeypot_hits
    ADD COLUMN channel_id BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN message_id BIGINT NOT NULL DEFAULT 0;
