-- owner: github

-- +goose Up

-- ADR 0026 §5. The member set the title in the preview: it is filed as it is.
ALTER TABLE github_drafts ADD COLUMN title_kept BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE github_drafts DROP COLUMN title_kept;
