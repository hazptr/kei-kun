-- owner: levels

-- +goose Up

-- Written and never read.
ALTER TABLE xp DROP COLUMN last_award_at;
ALTER TABLE level_cards DROP COLUMN updated_at;

-- +goose Down

ALTER TABLE level_cards ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE xp ADD COLUMN last_award_at TIMESTAMPTZ;
