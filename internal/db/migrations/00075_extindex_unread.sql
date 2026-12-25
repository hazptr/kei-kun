-- owner: extindex

-- +goose Up

-- Written and never read.
ALTER TABLE extindex_feeds DROP COLUMN checked_at, DROP COLUMN changed_at;
ALTER TABLE extindex_packages DROP COLUMN source_ids, DROP COLUMN updated_at;

-- +goose Down

ALTER TABLE extindex_packages
    ADD COLUMN source_ids BIGINT[]    NOT NULL DEFAULT '{}',
    ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE extindex_feeds
    ADD COLUMN checked_at TIMESTAMPTZ,
    ADD COLUMN changed_at TIMESTAMPTZ;
