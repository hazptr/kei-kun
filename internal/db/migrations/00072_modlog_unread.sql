-- owner: modlog

-- +goose Up

-- Written and never read.
ALTER TABLE message_cache DROP COLUMN edited_at;
ALTER TABLE attachment_copies DROP COLUMN fetched_at;

-- A message cached before 00014 has no name, only the tag, which a delete no longer falls back to.
UPDATE message_cache SET author_name = author_tag WHERE author_name = '';

-- +goose Down

ALTER TABLE attachment_copies ADD COLUMN fetched_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE message_cache ADD COLUMN edited_at TIMESTAMPTZ;
