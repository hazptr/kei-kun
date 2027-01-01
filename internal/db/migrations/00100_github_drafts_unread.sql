-- owner: github

-- +goose Up

-- ADR 0026 §5. Nobody goes past possible duplicates or sets a title any more: both stand in the one message before sending.
ALTER TABLE github_drafts DROP COLUMN passed, DROP COLUMN title_kept;

-- +goose Down
ALTER TABLE github_drafts ADD COLUMN passed TEXT, ADD COLUMN title_kept BOOLEAN NOT NULL DEFAULT false;
