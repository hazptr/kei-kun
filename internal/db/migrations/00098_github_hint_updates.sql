-- owner: github

-- +goose Up

-- A row about a status update (ADR 0044 §6), whose pkg is update:<id>, is of no repository.
ALTER TABLE github_hint_threads ALTER COLUMN repo DROP NOT NULL;

-- +goose Down
DELETE FROM github_hint_threads WHERE repo IS NULL;
ALTER TABLE github_hint_threads ALTER COLUMN repo SET NOT NULL;
