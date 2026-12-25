-- owner: extannounce

-- +goose Up

-- Written and never read.
ALTER TABLE extannounce_posts DROP COLUMN message_id;

-- +goose Down

ALTER TABLE extannounce_posts ADD COLUMN message_id BIGINT;
