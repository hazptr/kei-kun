-- owner: github

-- +goose Up

-- /issue search across every state (ADR 0011 §7): a repository's items newest updated first
-- whatever their state. github_items_state serves one state.
CREATE INDEX github_items_updated ON github_items (guild_id, repo, updated_at DESC);

-- +goose Down
DROP INDEX github_items_updated;
