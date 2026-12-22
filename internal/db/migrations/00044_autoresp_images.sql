-- owner: autoresp

-- +goose Up

-- ADR 0028 §4: the channels whose images a rule reads too (none: it reads text only), and whether
-- its answers end with the line about the extension the message names.
ALTER TABLE autoresponses
    ADD COLUMN image_channel_ids BIGINT[] NOT NULL DEFAULT '{}',
    ADD COLUMN show_extension BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE autoresponses
    DROP COLUMN show_extension,
    DROP COLUMN image_channel_ids;
