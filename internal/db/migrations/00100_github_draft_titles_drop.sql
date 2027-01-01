-- owner: github

-- +goose Up

-- No version since has 00099's way to set a title.
ALTER TABLE github_drafts DROP COLUMN title_kept;

-- +goose Down
ALTER TABLE github_drafts ADD COLUMN title_kept BOOLEAN NOT NULL DEFAULT false;
