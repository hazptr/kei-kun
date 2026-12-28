-- owner: autoresp

-- +goose Up

-- ADR 0028 §4: whether a rule reads the images and the log files posted where it answers. A rule keeps reading
-- images only where its channels for them were its channels for text: elsewhere it would read them in more.
ALTER TABLE autoresponses
    ADD COLUMN read_images BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN read_logs BOOLEAN NOT NULL DEFAULT false;
UPDATE autoresponses SET read_images = true
WHERE cardinality(image_channel_ids) > 0
  AND image_channel_ids @> allow_channel_ids AND image_channel_ids <@ allow_channel_ids;
ALTER TABLE autoresponses DROP COLUMN image_channel_ids;

-- +goose Down
ALTER TABLE autoresponses ADD COLUMN image_channel_ids BIGINT[] NOT NULL DEFAULT '{}';
UPDATE autoresponses SET image_channel_ids = allow_channel_ids WHERE read_images;
ALTER TABLE autoresponses
    DROP COLUMN read_logs,
    DROP COLUMN read_images;
